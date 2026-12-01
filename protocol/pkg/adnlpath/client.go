package adnlpath

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tosnetwork/ai/protocol/internal/jsonstrict"
	"github.com/tosnetwork/ai/protocol/internal/osguard"
	"github.com/tosnetwork/ai/protocol/pkg/agentsocket"
)

type frame struct {
	keys       map[string]json.RawMessage
	Version    int             `json:"version"`
	ID         uint32          `json:"id,omitempty"`
	Op         string          `json:"op,omitempty"`
	Params     json.RawMessage `json:"params,omitempty"`
	OK         *bool           `json:"ok,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
	Event      string          `json:"event,omitempty"`
	IncomingID uint32          `json:"incoming_id,omitempty"`
	Channel    string          `json:"channel,omitempty"`
	Transport  string          `json:"transport,omitempty"`
	Local      string          `json:"local_adnl_key,omitempty"`
	Peer       string          `json:"peer_adnl_key,omitempty"`
	Body       string          `json:"body,omitempty"`
}

type Client struct {
	conn      net.Conn
	write     sync.Mutex
	mu        sync.Mutex
	next      uint32
	pending   map[uint32]chan frame
	incoming  chan Incoming
	live      map[uint32]Incoming
	answering map[uint32]bool
	done      chan struct{}
	once      sync.Once
	closeErr  error
}

// Open never starts a sidecar or falls back to a network control listener.
func Open(ctx context.Context, path string) (*Client, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, ErrInvalid
	}
	parent, err := os.Lstat(filepath.Dir(path))
	if err != nil || !parent.IsDir() || parent.Mode()&os.ModeSymlink != 0 || parent.Mode().Perm()&0077 != 0 || !osguard.CurrentUserOwns(parent) {
		return nil, ErrInvalid
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm()&0077 != 0 || !osguard.CurrentUserOwns(info) {
		return nil, ErrInvalid
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, ErrUnavailable
	}
	// Recheck the endpoint after the bounded connect; deployment uses a private
	// directory owned by this custody account, not a service-discovery pathname.
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, after) {
		return nil, errors.Join(ErrInvalid, conn.Close())
	}
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, errors.Join(ErrInvalid, conn.Close())
	}
	uid, err := agentsocket.PeerUID(unix)
	if err != nil || uint64(uid) != uint64(os.Geteuid()) {
		return nil, errors.Join(ErrInvalid, conn.Close())
	}
	return newClient(conn), nil
}

// The in-memory constructor stays private: production must use Open and its
// endpoint ownership and kernel-peer checks.
func newClient(conn net.Conn) *Client {
	c := &Client{conn: conn, pending: map[uint32]chan frame{}, live: map[uint32]Incoming{}, answering: map[uint32]bool{}, incoming: make(chan Incoming, MaxIncoming), done: make(chan struct{})}
	go c.readLoop()
	return c
}
func (c *Client) Close() error {
	c.once.Do(func() { close(c.done); c.closeErr = c.conn.Close() })
	return c.closeErr
}
func readFrame(r io.Reader) (frame, error) {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return frame{}, ErrUnavailable
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 || n > MaxFrame {
		return frame{}, ErrInvalid
	}
	raw := make([]byte, int(n))
	if _, err := io.ReadFull(r, raw); err != nil {
		return frame{}, ErrUnavailable
	}
	var f frame
	if jsonstrict.Decode(raw, &f) != nil || f.Version != 1 {
		return frame{}, ErrInvalid
	}
	if jsonstrict.Decode(raw, &f.keys) != nil {
		return frame{}, ErrInvalid
	}
	return f, nil
}
func exactFields(fields map[string]json.RawMessage, names ...string) bool {
	if len(fields) != len(names) {
		return false
	}
	for _, name := range names {
		if _, ok := fields[name]; !ok {
			return false
		}
	}
	return true
}
func (c *Client) readLoop() {
	defer c.Close()
	for {
		f, err := readFrame(c.conn)
		if err != nil {
			return
		}
		if f.Event != "" {
			if !exactFields(f.keys, "version", "event", "incoming_id", "channel", "transport", "local_adnl_key", "peer_adnl_key", "body") {
				return
			}
			if f.Event != "incoming" || f.ID != 0 || f.OK != nil || f.Op != "" || f.Error != "" || len(f.Result) != 0 || len(f.Params) != 0 {
				return
			}
			in, err := decodeIncoming(f)
			if err != nil {
				return
			}
			c.mu.Lock()
			_, exists := c.live[in.ID]
			perPeer := 0
			for _, pending := range c.live {
				if pending.Binding.Peer == in.Binding.Peer {
					perPeer++
				}
			}
			if exists || len(c.live) >= MaxIncoming || perPeer >= 4 {
				c.mu.Unlock()
				return
			}
			c.live[in.ID] = in
			c.mu.Unlock()
			select {
			case c.incoming <- in:
			default:
				return
			}
			continue
		}
		if f.ID == 0 || f.OK == nil || f.Op != "" || len(f.Params) != 0 || f.IncomingID != 0 || f.Channel != "" || f.Transport != "" || f.Local != "" || f.Peer != "" || f.Body != "" {
			return
		}
		if *f.OK && (!exactFields(f.keys, "version", "id", "ok", "result") || len(f.Result) == 0 || f.Result[0] != '{') || !*f.OK && !exactFields(f.keys, "version", "id", "ok", "error") {
			return
		}
		if *f.OK && (len(f.Result) == 0 || f.Error != "") || !*f.OK && (len(f.Result) != 0 || !knownError(f.Error)) {
			return
		}
		c.mu.Lock()
		ch, ok := c.pending[f.ID]
		delete(c.pending, f.ID)
		c.mu.Unlock()
		if !ok {
			return
		}
		ch <- f
	}
}
func knownError(s string) bool {
	return s == "invalid" || s == "capacity" || s == "timeout" || s == "unavailable" || s == "closed"
}
func decodeHex(s string, into []byte) error {
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != len(into) || hex.EncodeToString(raw) != s {
		return ErrInvalid
	}
	copy(into, raw)
	return nil
}
func decodeBody(s string, limit int) ([]byte, error) {
	if len(s) > base64.StdEncoding.EncodedLen(limit) {
		return nil, ErrInvalid
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || len(raw) > limit || base64.StdEncoding.EncodeToString(raw) != s {
		return nil, ErrInvalid
	}
	return raw, nil
}
func decodeIncoming(f frame) (Incoming, error) {
	in := Incoming{ID: f.IncomingID, Transport: f.Transport}
	limit := MaxQuery
	if in.Transport == "rldp2" {
		limit = MaxEnvelope + len(DeliverDomain)
	} else if in.Transport != "adnl" {
		return in, ErrInvalid
	}
	if in.ID == 0 || len(f.keys["body"]) == 0 || f.keys["body"][0] != '"' || decodeHex(f.Channel, in.Channel[:]) != nil || decodeHex(f.Local, in.Binding.Local[:]) != nil || decodeHex(f.Peer, in.Binding.Peer[:]) != nil || in.Channel == (Channel{}) || in.Binding.Local == (Key{}) || in.Binding.Peer == (Key{}) {
		return in, ErrInvalid
	}
	var err error
	in.Body, err = decodeBody(f.Body, limit)
	return in, err
}
func (c *Client) call(ctx context.Context, op string, params any, into any) error {
	limit := 5 * time.Second
	if op == "send" {
		limit = 13 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return ErrInvalid
	}
	c.mu.Lock()
	if len(c.pending) >= MaxPending || c.next == math.MaxUint32 {
		c.mu.Unlock()
		return ErrCapacity
	}
	c.next++
	id := c.next
	ch := make(chan frame, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	b, err := json.Marshal(frame{Version: 1, ID: id, Op: op, Params: raw})
	if err != nil || len(b) > MaxFrame {
		return errors.Join(ErrInvalid, c.Close())
	}
	packet := binary.BigEndian.AppendUint32(nil, uint32(len(b)))
	packet = append(packet, b...)
	written := make(chan error, 1)
	go func() {
		c.write.Lock()
		defer c.write.Unlock()
		_, e := io.Copy(c.conn, bytes.NewReader(packet))
		written <- e
	}()
	select {
	case err = <-written:
		if err != nil {
			return errors.Join(ErrUnavailable, c.Close())
		}
	case <-ctx.Done():
		return errors.Join(ctx.Err(), c.Close())
	case <-c.done:
		// The reader may have queued the correlated reply before EOF, even
		// before the writer goroutine reported its successful completion.
	}
	var answer frame
	select {
	case answer = <-ch:
	case <-ctx.Done():
		// The bounded sidecar reply remains registered until it arrives, so a
		// late timeout cannot be mistaken for another operation or request ID.
		return ctx.Err()
	case <-c.done:
		// readLoop delivers a validated reply before it closes done. Preserve
		// that reply when both cases are ready; never wait for one after EOF.
		select {
		case answer = <-ch:
		default:
			return ErrUnavailable
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !*answer.OK {
		switch answer.Error {
		case "invalid":
			return ErrInvalid
		case "closed":
			return ErrClosed
		case "timeout":
			return ErrTimeout
		case "capacity":
			return ErrCapacity
		}
		return ErrUnavailable
	}
	if jsonstrict.Decode(answer.Result, into) != nil {
		return errors.Join(ErrInvalid, c.Close())
	}
	return nil
}

func (c *Client) Info(ctx context.Context) (Info, error) {
	var result struct {
		Key    string `json:"adnl_key"`
		ID     string `json:"adnl_id"`
		Port   uint16 `json:"port"`
		Policy string `json:"address_policy"`
		Egress *bool  `json:"ipv4_egress"`
	}
	var out Info
	err := c.call(ctx, "info", struct{}{}, &result)
	if err != nil {
		return out, err
	}
	if result.Egress == nil || decodeHex(result.Key, out.Local[:]) != nil || decodeHex(result.ID, out.ShortID[:]) != nil || out.Local == (Key{}) || result.Port == 0 || (result.Policy != "public" && result.Policy != "test") {
		return out, ErrInvalid
	}
	out.IPv4Egress = *result.Egress
	out.Port, out.AddressPolicy = result.Port, result.Policy
	return out, nil
}
func (c *Client) Dial(ctx context.Context, a Address) (Channel, error) {
	var result struct {
		Channel string `json:"channel"`
		Local   string `json:"local_adnl_key"`
	}
	var out Channel
	if a.Port == 0 || a.Peer == (Key{}) {
		return out, ErrInvalid
	}
	err := c.call(ctx, "dial", struct {
		Peer string `json:"peer_adnl_key"`
		IP   string `json:"ipv4"`
		Port uint16 `json:"port"`
	}{hex.EncodeToString(a.Peer[:]), hex.EncodeToString(a.IPv4[:]), a.Port}, &result)
	var local Key
	if err == nil && (decodeHex(result.Channel, out[:]) != nil || decodeHex(result.Local, local[:]) != nil || out == (Channel{}) || local == (Key{})) {
		err = ErrInvalid
	}
	return out, err
}
func milliseconds(d time.Duration, maximum time.Duration) (uint32, error) {
	if d < time.Millisecond || d > maximum {
		return 0, ErrInvalid
	}
	return uint32(d / time.Millisecond), nil
}
func (c *Client) binding(ctx context.Context, op string, ch Channel, d time.Duration) (Binding, error) {
	var result struct {
		Local string `json:"local_adnl_key"`
		Peer  string `json:"peer_adnl_key"`
	}
	var out Binding
	ms, err := milliseconds(d, 5*time.Second)
	if err != nil {
		return out, err
	}
	err = c.call(ctx, op, struct {
		Channel string `json:"channel"`
		Timeout uint32 `json:"timeout_ms"`
	}{hex.EncodeToString(ch[:]), ms}, &result)
	if err == nil && (decodeHex(result.Local, out.Local[:]) != nil || decodeHex(result.Peer, out.Peer[:]) != nil || out.Local == (Key{}) || out.Peer == (Key{})) {
		err = ErrInvalid
	}
	return out, err
}
func (c *Client) Ping(ctx context.Context, ch Channel, d time.Duration) (Binding, error) {
	return c.binding(ctx, "ping", ch, d)
}
func (c *Client) Reset(ctx context.Context, ch Channel, d time.Duration) (Binding, error) {
	return c.binding(ctx, "reset", ch, d)
}
func (c *Client) exchange(ctx context.Context, op string, ch Channel, raw []byte, d time.Duration, maxAnswer int) (Message, error) {
	limit, answer, timeout := MaxQuery, MaxQuery, 5*time.Second
	if op == "send" {
		limit, answer, timeout = MaxEnvelope+len(DeliverDomain), MaxAnswer, 13*time.Second
	}
	var out Message
	if len(raw) == 0 || len(raw) > limit || maxAnswer < 1 || maxAnswer > answer {
		return out, ErrInvalid
	}
	ms, err := milliseconds(d, timeout)
	if err != nil {
		return out, err
	}
	var result struct {
		Local string  `json:"local_adnl_key"`
		Peer  string  `json:"peer_adnl_key"`
		Body  *string `json:"body"`
	}
	err = c.call(ctx, op, struct {
		Channel   string `json:"channel"`
		Body      string `json:"body"`
		Timeout   uint32 `json:"timeout_ms"`
		MaxAnswer int    `json:"max_answer"`
	}{hex.EncodeToString(ch[:]), base64.StdEncoding.EncodeToString(raw), ms, maxAnswer}, &result)
	if err != nil {
		return out, err
	}
	if result.Body == nil || decodeHex(result.Local, out.Binding.Local[:]) != nil || decodeHex(result.Peer, out.Binding.Peer[:]) != nil || out.Binding.Local == (Key{}) || out.Binding.Peer == (Key{}) {
		return out, ErrInvalid
	}
	out.Body, err = decodeBody(*result.Body, maxAnswer)
	return out, err
}
func (c *Client) Query(ctx context.Context, ch Channel, b []byte, d time.Duration, max int) (Message, error) {
	return c.exchange(ctx, "query", ch, b, d, max)
}
func (c *Client) Send(ctx context.Context, ch Channel, b []byte, d time.Duration, max int) (Message, error) {
	return c.exchange(ctx, "send", ch, b, d, max)
}
func (c *Client) CloseChannel(ctx context.Context, ch Channel) error {
	return c.call(ctx, "close", struct {
		Channel string `json:"channel"`
	}{hex.EncodeToString(ch[:])}, &struct{}{})
}
func (c *Client) Receive(ctx context.Context) (Incoming, error) {
	select {
	case in := <-c.incoming:
		return in, nil
	case <-ctx.Done():
		return Incoming{}, ctx.Err()
	case <-c.done:
		return Incoming{}, ErrUnavailable
	}
}
func (c *Client) finish(ctx context.Context, op string, id uint32, body []byte) error {
	c.mu.Lock()
	in, ok := c.live[id]
	if !ok {
		c.mu.Unlock()
		if op == "discard" {
			return nil
		}
		return ErrClosed
	}
	limit := MaxQuery
	if in.Transport == "rldp2" {
		limit = MaxAnswer
	}
	if len(body) > limit {
		c.mu.Unlock()
		return ErrInvalid
	}
	if c.answering[id] {
		c.mu.Unlock()
		return ErrCapacity
	}
	c.answering[id] = true
	c.mu.Unlock()
	var err error
	if op == "discard" {
		err = c.call(ctx, op, struct {
			ID uint32 `json:"incoming_id"`
		}{id}, &struct{}{})
	} else {
		err = c.call(ctx, op, struct {
			ID   uint32 `json:"incoming_id"`
			Body string `json:"body"`
		}{id, base64.StdEncoding.EncodeToString(body)}, &struct{}{})
	}
	c.mu.Lock()
	delete(c.answering, id)
	if !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrCapacity) {
		delete(c.live, id)
	}
	c.mu.Unlock()
	return err
}
func (c *Client) Answer(ctx context.Context, id uint32, body []byte) error {
	return c.finish(ctx, "answer", id, body)
}
func (c *Client) Discard(ctx context.Context, id uint32) error {
	return c.finish(ctx, "discard", id, nil)
}

var _ Driver = (*Client)(nil)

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
	"net"
	"strings"
	"testing"
	"time"
)

func framed(raw string) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(raw))), []byte(raw)...)
}
func TestFrameRefusesNonCanonicalAndUnboundedInput(t *testing.T) {
	for _, raw := range []string{`{"version":1,"version":1}`, `{"version":1,"unknown":0}`, `{"version":2}`, `{"version":1} {}`} {
		if _, err := readFrame(bytes.NewReader(framed(raw))); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, n := range []uint32{0, MaxFrame + 1} {
		if _, err := readFrame(bytes.NewReader(binary.BigEndian.AppendUint32(nil, n))); !errors.Is(err, ErrInvalid) {
			t.Fatal("bad frame bound", n, err)
		}
	}
	if _, err := readFrame(bytes.NewReader(framed(`{"version":1}`))); err != nil {
		t.Fatal(err)
	}
}
func TestCanonicalBinaryAndTimeoutBounds(t *testing.T) {
	raw := []byte{1, 2, 3, 4}
	text := base64.StdEncoding.EncodeToString(raw)
	if b, err := decodeBody(text, 4); err != nil || !bytes.Equal(b, raw) {
		t.Fatal("valid body")
	}
	for _, s := range []string{text + "\n", "AQID\n", text[:len(text)-1], "AR=="} {
		if _, err := decodeBody(s, 4); err == nil {
			t.Fatal("noncanonical base64")
		}
	}
	if _, err := decodeBody(text, 3); err == nil {
		t.Fatal("body bound")
	}
	var id Key
	if err := decodeHex(hex.EncodeToString(bytes.Repeat([]byte{0xab}, 32)), id[:]); err != nil {
		t.Fatal(err)
	}
	if err := decodeHex("AB"+hex.EncodeToString(bytes.Repeat([]byte{0xab}, 31)), id[:]); err == nil {
		t.Fatal("uppercase hex")
	}
	for _, d := range []time.Duration{0, time.Microsecond, 5*time.Second + time.Millisecond} {
		if _, err := milliseconds(d, 5*time.Second); err == nil {
			t.Fatal("timeout bound")
		}
	}
}
func TestStrictIncomingFields(t *testing.T) {
	local := hex.EncodeToString(bytes.Repeat([]byte{1}, 32))
	peer := hex.EncodeToString(bytes.Repeat([]byte{2}, 32))
	ch := hex.EncodeToString(bytes.Repeat([]byte{3}, 16))
	raw := `{"version":1,"event":"incoming","incoming_id":1,"channel":"` + ch + `","transport":"adnl","local_adnl_key":"` + local + `","peer_adnl_key":"` + peer + `","body":""}`
	f, err := readFrame(bytes.NewReader(framed(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = decodeIncoming(f); err != nil {
		t.Fatal(err)
	}
	f.Body = base64.StdEncoding.EncodeToString(make([]byte, MaxQuery+1))
	if _, err = decodeIncoming(f); err == nil {
		t.Fatal("incoming body bound")
	}
	f.Body = ""
	f.keys["body"] = json.RawMessage("null")
	if _, err = decodeIncoming(f); err == nil {
		t.Fatal("null body")
	}
	f.keys["body"] = json.RawMessage(`""`)
	f.Transport = "other"
	if _, err = decodeIncoming(f); err == nil {
		t.Fatal("unknown transport")
	}
}
func TestClientCorrelatesRepliesAndRejectsMissingFields(t *testing.T) {
	validBody := infoJSON()
	for _, body := range []string{validBody, strings.Replace(validBody, `"ipv4_egress":true`, `"ipv4_egress":null`, 1), strings.Replace(validBody, `"port":19000`, `"port":0`, 1), strings.Replace(validBody, `"address_policy":"public"`, `"address_policy":"unknown"`, 1), `{"adnl_id":"` + hex.EncodeToString(bytes.Repeat([]byte{1}, 32)) + `","ipv4_egress":true}`} {
		t.Run(body, func(t *testing.T) {
			a, b := net.Pipe()
			c := newClient(a)
			t.Cleanup(func() {
				if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
					t.Error(err)
				}
			})
			done := make(chan error, 1)
			go func() {
				defer b.Close()
				request, err := readFrame(b)
				if err != nil {
					done <- err
					return
				}
				reply := `{"version":1,"id":` + jsonNumber(request.ID) + `,"ok":true,"result":` + body + `}`
				_, err = io.Copy(b, bytes.NewReader(framed(reply)))
				done <- err
			}()
			info, err := c.Info(t.Context())
			valid := body == validBody
			if valid && (err != nil || !info.IPv4Egress) || !valid && err == nil {
				t.Fatal("field presence", err)
			}
			if valid && (info.Local[0] != 1 || info.ShortID[0] != 2 || info.Port != 19000 || info.AddressPolicy != "public") {
				t.Fatal("short ID used as the public key or capability lost")
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func infoJSON() string {
	return `{"adnl_key":"` + hex.EncodeToString(bytes.Repeat([]byte{1}, 32)) + `","adnl_id":"` + hex.EncodeToString(bytes.Repeat([]byte{2}, 32)) + `","port":19000,"ipv4_egress":true,"address_policy":"public"}`
}
func jsonNumber(n uint32) string {
	raw, err := json.Marshal(n)
	if err != nil {
		return "invalid"
	}
	return string(raw)
}
func TestPendingAndAnswerBounds(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := newClient(a)
	defer c.Close()
	c.mu.Lock()
	for i := uint32(1); i <= MaxPending; i++ {
		c.pending[i] = make(chan frame, 1)
	}
	c.mu.Unlock()
	if _, err := c.Info(context.Background()); !errors.Is(err, ErrCapacity) {
		t.Fatal("pending bound", err)
	}
	c.mu.Lock()
	c.live[1] = Incoming{Transport: "rldp2"}
	c.mu.Unlock()
	if err := c.Answer(t.Context(), 1, make([]byte, MaxAnswer+1)); !errors.Is(err, ErrInvalid) {
		t.Fatal("receipt bound", err)
	}
}

// Keep the writer's completion notification behind the reader's EOF. This
// reproduces a reply followed by disconnect without relying on goroutine timing.
type heldWriteConn struct {
	net.Conn
	release <-chan struct{}
}

func (c heldWriteConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	<-c.release
	return n, err
}

func TestReplyBeforeDisconnectIsPreserved(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
		want  error
	}{
		{"success", `"ok":true,"result":` + infoJSON(), nil},
		{"capacity", `"ok":false,"error":"capacity"`, ErrCapacity},
		{"refused", `"ok":false,"error":"invalid"`, ErrInvalid},
		{"closed", `"ok":false,"error":"closed"`, ErrClosed},
		{"timeout", `"ok":false,"error":"timeout"`, ErrTimeout},
		{"unavailable", `"ok":false,"error":"unavailable"`, ErrUnavailable},
		{"invalid_result", `"ok":true,"result":{"port":19000}`, ErrInvalid},
		{"invalid_frame", `"ok":true,"result":{},"unexpected":1`, ErrUnavailable},
		{"no_reply", "", ErrUnavailable},
		{"partial_reply", "partial", ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := net.Pipe()
			release := make(chan struct{})
			c := newClient(heldWriteConn{Conn: a, release: release})
			t.Cleanup(func() {
				close(release)
				if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
					t.Error(err)
				}
				if err := b.Close(); err != nil {
					t.Error(err)
				}
			})
			server := make(chan error, 1)
			go func() {
				defer b.Close()
				f, err := readFrame(b)
				if err != nil {
					server <- err
					return
				}
				if tc.reply != "" {
					raw := framed(`{"version":1,"id":` + jsonNumber(f.ID) + `,` + tc.reply + `}`)
					if tc.reply == "partial" {
						raw = raw[:len(raw)-1]
					}
					_, err = io.Copy(b, bytes.NewReader(raw))
				}
				server <- err
			}()
			info, err := c.Info(t.Context())
			if !errors.Is(err, tc.want) {
				t.Fatalf("reply followed by EOF: got %v, want %v", err, tc.want)
			}
			if tc.want == nil && (info.Local[0] != 1 || info.ShortID[0] != 2 || !info.IPv4Egress || info.Port != 19000) {
				t.Fatal("lost the correlated response fields")
			}
			if err := <-server; err != nil {
				t.Fatal(err)
			}
			select {
			case <-c.done:
			default:
				t.Fatal("fixture did not disconnect before returning")
			}
			if _, err := c.Info(t.Context()); !errors.Is(err, ErrUnavailable) {
				t.Fatal("a disconnected client accepted a new call", err)
			}
		})
	}
}

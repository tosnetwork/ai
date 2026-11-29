package signerapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/localwire"
	"github.com/tosnetwork/ai/messenger/internal/osguard"
)

// MaxConcurrentRequests bounds the connections one server signs for at once.
const MaxConcurrentRequests = 16

// Server answers the Client's one-request connections with signatures of the
// Endpoint key it holds. It signs the exact raw message only when that message
// is a preimage of one of the Endpoint key's purposes, that is, starts with a
// domain in EndpointSigningDomains and carries a payload after it: it is not a
// general signing oracle. It performs no key exchange, never returns key
// bytes, and serves only the local users it is told to admit.
type Server struct {
	key ed25519.PrivateKey
	// Authorize admits one connection before its request is read.
	authorize func(net.Conn) error
	timeout   time.Duration
}

// NewServer copies the key. authorize must not be nil: a signer that serves
// whoever can reach its socket is a boundary nobody chose.
func NewServer(key ed25519.PrivateKey, authorize func(net.Conn) error, timeout time.Duration) (*Server, error) {
	if len(key) != ed25519.PrivateKeySize || authorize == nil {
		return nil, errors.New("endpoint signer needs a 64-byte key and a peer authorization")
	}
	if !bytes.Equal(ed25519.NewKeyFromSeed(key.Seed()), key) {
		return nil, errors.New("endpoint signer key has an inconsistent public half")
	}
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	if timeout < time.Second || timeout > time.Minute {
		return nil, errors.New("endpoint signer timeout is outside its bound")
	}
	return &Server{key: append(ed25519.PrivateKey(nil), key...), authorize: authorize, timeout: timeout}, nil
}

// Public returns the Endpoint public key the server signs for.
func (s *Server) Public() ed25519.PublicKey {
	return append(ed25519.PublicKey(nil), s.key.Public().(ed25519.PublicKey)...)
}

// Close clears the server's copy of the key.
func (s *Server) Close() { clear(s.key) }

// Serve accepts until ctx ends or the listener fails, then closes it.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	if s == nil || listener == nil {
		return errors.New("no endpoint signer server")
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	slots := make(chan struct{}, MaxConcurrentRequests)
	var group sync.WaitGroup
	defer group.Wait()
	for {
		connection, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = connection.Close()
			continue
		}
		group.Add(1)
		go func() {
			defer group.Done()
			defer func() { <-slots }()
			s.handle(connection)
		}()
	}
}

func (s *Server) handle(connection net.Conn) {
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(s.timeout)); err != nil {
		return
	}
	if err := s.authorize(connection); err != nil {
		// An unadmitted peer learns nothing, not even the refusal's reason.
		return
	}
	raw, err := localwire.ReadFrame(bufio.NewReader(connection), MaxFrameBytes)
	if err != nil {
		return
	}
	answer := s.answer(raw)
	encoded, err := json.Marshal(answer)
	if err != nil {
		return
	}
	_ = localwire.WriteFrame(connection, encoded, MaxFrameBytes)
}

func (s *Server) answer(raw []byte) response {
	value, err := decodeRequest(raw)
	if err != nil {
		return response{Schema: ResponseSchema, Detail: err.Error()}
	}
	return response{Schema: ResponseSchema, OK: true, Signature: ed25519.Sign(s.key, value.Message)}
}

func decodeRequest(raw []byte) (request, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var value request
	if err := decoder.Decode(&value); err != nil {
		return request{}, errors.New("malformed signing request")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return request{}, errors.New("signing request has trailing JSON")
	}
	if value.Schema != RequestSchema {
		return request{}, errors.New("unsupported signing request schema")
	}
	if len(value.Message) == 0 || len(value.Message) > MaxFrameBytes/2 {
		return request{}, errors.New("signing message is empty or exceeds its bound")
	}
	if !allowedEndpointMessage(value.Message) {
		return request{}, errors.New("signing message is not an Endpoint signing preimage")
	}
	return value, nil
}

// AllowUIDs admits a connection only from one of the given local users. It
// needs peer credentials, which only Linux provides here.
func AllowUIDs(uids ...uint32) (func(net.Conn) error, error) {
	if !localwire.PeerCheckAvailable {
		return nil, errors.New("peer credentials are unavailable on this platform")
	}
	if len(uids) == 0 {
		return nil, errors.New("name at least one admitted user")
	}
	allowed := make(map[uint32]struct{}, len(uids))
	for _, uid := range uids {
		allowed[uid] = struct{}{}
	}
	return func(connection net.Conn) error {
		uid, err := localwire.PeerUID(connection)
		if err != nil {
			return err
		}
		if _, ok := allowed[uid]; !ok {
			return errors.New("peer is not an admitted user")
		}
		return nil
	}, nil
}

// Listen creates the signer socket in an existing directory the operator
// prepared: owned by this user, not a symlink and not writable by others. The
// socket is mode 0660, so the directory's group decides who may connect at
// all, and the server's authorization decides whom it answers. A stale socket
// is replaced; a live one is refused.
func Listen(path string) (net.Listener, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("invalid signer socket path")
	}
	info, err := os.Lstat(filepath.Dir(path))
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("signer socket directory must exist, not be a symlink and not be writable by others")
	}
	if !osguard.CurrentUserOwns(info) {
		return nil, errors.New("signer socket directory must belong to the signer's user")
	}
	if existing, err := os.Lstat(path); err == nil {
		if existing.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("signer socket path is not a socket")
		}
		if connection, err := net.Dial("unix", path); err == nil {
			_ = connection.Close()
			return nil, errors.New("another signer is already serving this socket")
		}
		if err := os.Remove(path); err != nil {
			return nil, errors.New("remove stale signer socket")
		}
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, errors.New("listen on signer socket")
	}
	if err := os.Chmod(path, 0o660); err != nil {
		_ = listener.Close()
		return nil, errors.New("protect signer socket")
	}
	return listener, nil
}

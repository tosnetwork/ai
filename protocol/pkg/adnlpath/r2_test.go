package adnlpath

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func rpcFixture(t *testing.T, result func(frame) string) *Client {
	t.Helper()
	a, b := net.Pipe()
	c := newClient(a)
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})
	go func() {
		defer b.Close()
		f, err := readFrame(b)
		if err != nil {
			return
		}
		raw := `{"version":1,"id":` + jsonNumber(f.ID) + `,` + result(f) + `}`
		if _, err = io.Copy(b, bytes.NewReader(framed(raw))); err != nil {
			return
		}
		<-release
	}()
	return c
}

func TestR2ErrorsArePreservedWithoutReflectedText(t *testing.T) {
	for code, want := range map[string]error{"invalid": ErrInvalid, "capacity": ErrCapacity, "closed": ErrClosed, "timeout": ErrTimeout, "unavailable": ErrUnavailable} {
		t.Run(code, func(t *testing.T) {
			c := rpcFixture(t, func(frame) string { return `"ok":false,"error":"` + code + `"` })
			if _, err := c.Info(t.Context()); !errors.Is(err, want) {
				t.Fatal("wrong fixed error", err, want)
			}
		})
	}
	c := rpcFixture(t, func(frame) string { return `"ok":false,"error":"untrusted-body"` })
	_, err := c.Info(t.Context())
	if err == nil || strings.Contains(err.Error(), "untrusted-body") {
		t.Fatal("untrusted error was accepted or reflected", err)
	}
}

func TestR2EmptyQueriesAreRefusedBeforeIPC(t *testing.T) {
	c := rpcFixture(t, func(frame) string { return `"ok":false,"error":"unavailable"` })
	for _, op := range []string{"query", "send"} {
		if _, err := c.exchange(t.Context(), op, Channel{1}, nil, time.Second, 1); !errors.Is(err, ErrInvalid) {
			t.Fatal("empty body was emitted", op, err)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.next != 0 {
		t.Fatal("empty request reached IPC")
	}
}

func TestR2OversizedAnswerKeepsTheIncomingQueryLive(t *testing.T) {
	c := rpcFixture(t, func(f frame) string {
		if f.Op != "answer" || !bytes.Contains(f.Params, []byte(`"incoming_id":7`)) {
			return `"ok":false,"error":"invalid"`
		}
		return `"ok":true,"result":{}`
	})
	c.live[7] = Incoming{Transport: "rldp2"}
	if err := c.Answer(t.Context(), 7, make([]byte, MaxAnswer+1)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	c.mu.Lock()
	_, live := c.live[7]
	next := c.next
	c.mu.Unlock()
	if !live || next != 0 {
		t.Fatal("oversize answer consumed the query or emitted a request")
	}
	if err := c.Answer(t.Context(), 7, []byte{1}); err != nil {
		t.Fatal("valid retry after size refusal", err)
	}
	if err := c.Answer(t.Context(), 7, []byte{1}); !errors.Is(err, ErrClosed) {
		t.Fatal("answered query reused", err)
	}
	if err := c.Discard(t.Context(), 7); err != nil {
		t.Fatal("discard not idempotent", err)
	}
}

func TestR2RejectedAnswerCanBeCorrected(t *testing.T) {
	c := rpcFixture(t, func(frame) string { return `"ok":false,"error":"invalid"` })
	c.live[9] = Incoming{Transport: "adnl"}
	if err := c.Answer(t.Context(), 9, []byte{1}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	c.mu.Lock()
	_, live := c.live[9]
	busy := c.answering[9]
	c.mu.Unlock()
	if !live || busy {
		t.Fatal("positive refusal consumed incoming query")
	}
}

func TestR2DialUsesPublicKeyFieldAndRepliesUseAuthenticatedKeys(t *testing.T) {
	key := Key{2}
	ip := sha256.Sum256([]byte("synthetic-native-address"))
	chHex := hex.EncodeToString(bytes.Repeat([]byte{3}, 16))
	local := hex.EncodeToString(bytes.Repeat([]byte{1}, 32))
	peer := hex.EncodeToString(key[:])
	c := rpcFixture(t, func(f frame) string {
		if f.Op != "dial" || !bytes.Contains(f.Params, []byte(`"peer_adnl_key":"`+peer+`"`)) || bytes.Contains(f.Params, []byte("peer_adnl_id")) {
			return `"ok":false,"error":"invalid"`
		}
		return `"ok":true,"result":{"channel":"` + chHex + `","local_adnl_key":"` + local + `"}`
	})
	ch, err := c.Dial(t.Context(), Address{Peer: key, IPv4: [4]byte{ip[0], ip[1], ip[2], ip[3]}, Port: 19000})
	if err != nil || ch[0] != 3 {
		t.Fatal("public-key dial failed", err)
	}
	c = rpcFixture(t, func(f frame) string {
		if f.Op != "query" {
			return `"ok":false,"error":"invalid"`
		}
		return `"ok":true,"result":{"local_adnl_key":"` + local + `","peer_adnl_key":"` + peer + `","body":"` + base64.StdEncoding.EncodeToString([]byte{7, 8}) + `"}`
	})
	reply, err := c.Query(t.Context(), ch, []byte{1}, time.Second, 8)
	if err != nil || reply.Binding.Local[0] != 1 || reply.Binding.Peer != key || !bytes.Equal(reply.Body, []byte{7, 8}) {
		t.Fatal("authenticated public-key reply lost", reply, err)
	}
}

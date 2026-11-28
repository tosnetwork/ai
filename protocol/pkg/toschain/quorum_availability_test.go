package toschain

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
)

func TestQuorumStaleFallbackNeedsOnlyTransportFailures(t *testing.T) {
	nodes := []*rpcNode{{}, {}, {}}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"refused", syscall.ECONNREFUSED},
		{"timeout", os.ErrDeadlineExceeded},
		{"context-deadline", context.DeadlineExceeded},
		{"uncommon-dial-errno", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EADDRNOTAVAIL}},
		{"eof", io.EOF},
		{"truncated-response", io.ErrUnexpectedEOF},
		{"reset-mid-response", &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := quorumRead(t.Context(), nodes, 2, func(context.Context, *rpcNode) (string, error) {
				return "", tc.err
			})
			if !errors.Is(err, nativecore.ErrFinalizedReadUnavailable) {
				t.Fatalf("network failure classified as integrity: %v", err)
			}
		})
	}
	for _, mixed := range []error{nil, errors.New("malformed finalized response")} {
		_, _, err := quorumRead(t.Context(), nodes, 2, func(_ context.Context, node *rpcNode) (string, error) {
			if node == nodes[0] {
				return "observed finalized state", mixed
			}
			return "", syscall.ECONNREFUSED
		})
		if err == nil || errors.Is(err, nativecore.ErrFinalizedReadUnavailable) {
			t.Fatalf("mixed response wrongly classified as an outage: %v", err)
		}
	}
}

func TestQuorumTamperedResponseIsIntegrityFailure(t *testing.T) {
	nodes := []*rpcNode{{}, {}, {}}
	// This error represents a decoded response that failed proof validation.
	tampered := errors.New("finalized response did not match its verified block hash")
	_, _, err := quorumRead(t.Context(), nodes, 2, func(context.Context, *rpcNode) (string, error) {
		return "", tampered
	})
	if err == nil || !strings.Contains(err.Error(), tampered.Error()) || errors.Is(err, nativecore.ErrFinalizedReadUnavailable) {
		t.Fatalf("tampered response must remain an integrity failure: %v", err)
	}
}

func TestGenesisDistinguishesTruncatedTransportFromMalformedBody(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		name := "malformed-complete-body"
		if truncated {
			name = "truncated-transport"
		}
		t.Run(name, func(t *testing.T) {
			urls := make([]string, 3)
			for i := range urls {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if truncated {
						w.Header().Set("Content-Length", "100")
					}
					_, _ = io.WriteString(w, `{"jsonrpc":`)
				}))
				t.Cleanup(server.Close)
				urls[i] = server.URL
			}
			adapter, err := New(Config{Network: "tos:global-id:3", Endpoints: urls, Quorum: 2})
			if err != nil {
				t.Fatal(err)
			}
			err = adapter.CheckNetworkGenesis(t.Context(), "", "")
			if err == nil || errors.Is(err, nativecore.ErrFinalizedReadUnavailable) != truncated {
				t.Fatalf("wrong failure class for the endpoint response: %v", err)
			}
		})
	}
}

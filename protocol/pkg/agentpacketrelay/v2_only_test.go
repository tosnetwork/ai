package agentpacketrelay

import (
	"bytes"
	"encoding/hex"
	"github.com/tosnetwork/ai/protocol/internal/jsonstrict"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A13: every removed endpoint is absent, not an anonymous view of V2 data
// and not a credentialed alias. A live V2 description is the positive control.
func TestA13EveryRetiredRelayEndpointIsNotFound(t *testing.T) {
	for _, base := range []string{"", "/relay"} {
		t.Run("base="+base, func(t *testing.T) {
			f := newV2HTTP(t)
			if base != "" {
				s, err := NewV2Server(V2ServerConfig{Store: f.s.store, URL: v2TestURL + base, Verifier: f.s.verifier, Now: f.clock.Now})
				if err != nil {
					t.Fatal(err)
				}
				f.s = s
			}
			e := f.r.seal(t, testPacket(1), unixNow(f.clock.Now())+3600)
			mail := base + "/v1/mailboxes/" + f.r.agentID + "/envelopes"
			envelope := mail + "/" + hex.EncodeToString(e.id[:])
			cases := []struct {
				name, method, path string
				body               []byte
			}{
				{"description", http.MethodGet, base + "/v1/relay", nil},
				{"list", http.MethodGet, mail, nil},
				{"download", http.MethodGet, envelope, nil},
				{"deposit", http.MethodPut, envelope, e.envelope},
				{"acknowledgement", http.MethodPost, envelope + "/ack", e.secret[:]},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					for _, auth := range []bool{false, true} {
						req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader(tc.body))
						req.Header.Set("Content-Type", ContentTypeEnvelope)
						if auth {
							req.Header.Set("TOS-Relay-Credential", "untrusted")
							req.Header.Set("TOS-Relay-Proof", "untrusted")
						}
						w := httptest.NewRecorder()
						f.s.ServeHTTP(v2DeadlineWriter{w}, req)
						if w.Code != http.StatusNotFound {
							t.Fatalf("removed %s returned %d", tc.name, w.Code)
						}
						var answer v2HTTPError
						if err := jsonstrict.Decode(w.Body.Bytes(), &answer); err != nil || answer.Schema != SchemaV2Error || answer.Code != CodeNotFound {
							t.Fatal("not a fixed V2 not-found response", err)
						}
						if strings.Contains(w.Body.String(), f.r.agentID) || strings.Contains(w.Body.String(), hex.EncodeToString(e.id[:])) {
							t.Fatal("not-found disclosed mailbox metadata")
						}
					}
				})
			}
			w := httptest.NewRecorder()
			f.s.ServeHTTP(v2DeadlineWriter{w}, httptest.NewRequest(http.MethodGet, base+"/v2/relay", nil))
			if w.Code != http.StatusOK {
				t.Fatal("V2 positive control is not served", w.Code)
			}
			_, err := io.Copy(io.Discard, w.Result().Body)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

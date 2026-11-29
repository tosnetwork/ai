package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/toschain"
)

type transportRegistrySource func(context.Context, string, string) (*nativev1.NativeStateV1, bool, error)

func (f transportRegistrySource) ResolveState(ctx context.Context, agent, expected string) (*nativev1.NativeStateV1, bool, error) {
	return f(ctx, agent, expected)
}

func TestBuyerTransportChecksEndpointGenesisBeforeReadingState(t *testing.T) {
	root, file := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	endpoints := make([]string, 3)
	for i := range endpoints {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var call struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
				t.Error(err)
				return
			}
			if call.Method != "getMasterchainInfo" {
				t.Error(call.Method)
			}
			if err := json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": call.ID,
				"result": map[string]any{
					"@type": "blocks.masterchainInfo",
					"init": map[string]string{
						"root_hash": base64.StdEncoding.EncodeToString(root),
						"file_hash": base64.StdEncoding.EncodeToString(file),
					},
				},
			}); err != nil {
				t.Error(err)
			}
		}))
		t.Cleanup(server.Close)
		endpoints[i] = server.URL
	}

	chain, err := toschain.New(toschain.Config{Network: "tos:global-id:3", Endpoints: endpoints, Quorum: 2})
	if err != nil {
		t.Fatal(err)
	}
	network := &nativev1.NetworkDomain{NetworkId: "tos:global-id:3", GenesisRootHash: "sha256:" + strings.Repeat("3", 64),
		GenesisFileHash: "sha256:" + hex.EncodeToString(file)}
	calls := 0
	source := transportRegistrySource(func(context.Context, string, string) (*nativev1.NativeStateV1, bool, error) {
		calls++
		return &nativev1.NativeStateV1{}, true, nil
	})
	reader := transportRegistry{source, chain, network}
	if _, found, err := reader.ResolveState(t.Context(), "agent", ""); err == nil || found || calls != 0 {
		t.Fatalf("wrong endpoint genesis reached the state reader: found=%v calls=%d err=%v", found, calls, err)
	}
	network.GenesisRootHash = "sha256:" + hex.EncodeToString(root)
	if _, found, err := reader.ResolveState(t.Context(), "agent", ""); err != nil || !found || calls != 1 {
		t.Fatalf("correct endpoint genesis did not reach the state reader: found=%v calls=%d err=%v", found, calls, err)
	}
}

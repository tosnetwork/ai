package toschain

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/chain"
	"github.com/tosnetwork/tosutils-go/tvm/cell"
)

func TestNodeRPCConsumersRequireUsedFields(t *testing.T) {
	hashBytes := bytes.Repeat([]byte{1}, 32)
	hash := base64.StdEncoding.EncodeToString(hashBytes)
	pinned := "sha256:" + hex.EncodeToString(hashBytes)
	block := map[string]any{"@type": "tos.blockIdExt", "seqno": 42, "workchain": -1,
		"shard": masterchainShard, "root_hash": hash, "file_hash": hash}
	ctx := t.Context()
	for _, tc := range []struct {
		method, required string
		result           map[string]any
		read             func(*Adapter, *ServiceActorSession) error
	}{
		{"getMasterchainInfo", "init", map[string]any{"@type": "blocks.masterchainInfo", "init": block},
			func(a *Adapter, _ *ServiceActorSession) error { return a.CheckNetworkGenesis(ctx, pinned, pinned) }},
		{"getConsensusBlock", "consensus_block", map[string]any{"@type": "ext.blocks.consensusBlock", "consensus_block": 42,
			"timestamp": 1800000000, "last_block_utime": 1800000000},
			func(a *Adapter, _ *ServiceActorSession) error { _, _, err := a.consensus(ctx); return err }},
		{"getAddressInformation", "@type", map[string]any{"@type": "raw.fullAccountState", "block_id": block,
			"balance": "0", "state": "uninitialized"},
			func(_ *Adapter, s *ServiceActorSession) error { _, err := s.Account(ctx, testActor); return err }},
		{"getConfigParam", "config", map[string]any{"@type": "configInfo", "block_id": block,
			"config": map[string]any{"@type": "tvm.cell", "bytes": bocText(cell.BeginCell().MustStoreSlice(hashBytes, 256).EndCell())}},
			func(a *Adapter, _ *ServiceActorSession) error {
				_, err := dnsRootAt(ctx, a.nodes, a.quorum, consensusObservation{seqno: 42, observedAt: time.Unix(1800000000, 0)})
				return err
			}},
		{"getBlockHeader", "gen_utime", map[string]any{"@type": "blocks.header", "id": block, "gen_utime": 1800000000},
			func(_ *Adapter, s *ServiceActorSession) error { _, err := s.TokenHistoricalView(ctx, 42); return err }},
		{"runGetMethod", "exit_code", map[string]any{"@type": "smc.runResult", "block_id": block,
			"exit_code": 0, "stack": []any{[]any{"num", "7"}}},
			func(a *Adapter, _ *ServiceActorSession) error {
				_, err := runDNSGetter(ctx, a.nodes, a.quorum, testActor, 42, "seqno", nil)
				return err
			}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			for _, missing := range []bool{false, true} {
				result := map[string]any{"new_field": true}
				for k, v := range tc.result {
					result[k] = v
				}
				if missing {
					delete(result, tc.required)
				}
				node := rpcFieldTestNode(t, tc.method, result)
				adapter := &Adapter{nodes: []*rpcNode{node}, quorum: 1, readinessAge: time.Minute, now: func() time.Time { return time.Unix(1800000000, 0) }}
				session := &ServiceActorSession{reader: &ServiceActorReader{chain: adapter}, nodes: adapter.nodes, seqno: 42}
				if err := tc.read(adapter, session); (err != nil) != missing {
					t.Fatalf("missing %s=%v: %v", tc.required, missing, err)
				}
			}
		})
	}
}

func TestNodeRPCHistoryRequiresTransactionID(t *testing.T) {
	history := linearHistory(t, 1)
	for _, missing := range []bool{false, true} {
		node := historyServer(t, history, func(page []map[string]any) {
			page[0]["new_field"] = true
			if missing {
				delete(page[0], "transaction_id")
			}
		})
		if _, err := historyEntriesAt(t.Context(), node, testActor, headID(history[0]), 1); (err != nil) != missing {
			t.Fatalf("missing transaction id=%v: %v", missing, err)
		}
	}
}

func rpcFieldTestNode(t *testing.T, method string, result any) *rpcNode {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil || call.Method != method {
			t.Errorf("unexpected call for %s: %+v, %v", method, call, err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": call.ID, "node_metadata": true, "result": result})
	}))
	t.Cleanup(server.Close)
	client, err := chain.NewClient(server.URL, time.Second, 16<<10)
	if err != nil {
		t.Fatal(err)
	}
	return &rpcNode{client: client}
}

func TestNodeRPCAccountHistoryRequiresLastTransactionFields(t *testing.T) {
	hash := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	block := map[string]any{"@type": "tos.blockIdExt", "workchain": -1, "seqno": 42, "root_hash": hash, "file_hash": hash}
	for _, missing := range []string{"", "lt", "hash"} {
		last := map[string]any{"@type": "internal.transactionId", "lt": "0", "hash": hash}
		delete(last, missing)
		node := rpcFieldTestNode(t, "getAddressInformation", map[string]any{"@type": "raw.fullAccountState",
			"last_transaction_id": last, "block_id": block})
		if _, _, _, err := finalizedActorLastTransaction(t.Context(), node, testActor, 42); (err != nil) != (missing != "") {
			t.Fatalf("missing %q: %v", missing, err)
		}
	}
}

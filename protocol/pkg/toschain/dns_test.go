package toschain

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/chain"
	"strings"
	"testing"

	"github.com/tosnetwork/tosutils-go/address"
	"github.com/tosnetwork/tosutils-go/tvm/cell"
)

func dnsStackCell(t *testing.T, kind string, value *cell.Cell) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal([]any{kind, map[string]string{"bytes": base64.StdEncoding.EncodeToString(value.ToBOC())}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func dnsStackNum(t *testing.T, value string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal([]any{"num", value})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDNSRecordParsersAreExact(t *testing.T) {
	addr := address.MustParseRawAddr("0:" + strings.Repeat("11", 32))
	next := cell.BeginCell().MustStoreUInt(0xba93, 16).MustStoreAddr(addr).EndCell()
	if got, err := parseNextResolver(next); err != nil || got != addr.StringRaw() {
		t.Fatalf("next resolver = %q, %v", got, err)
	}
	smc := cell.BeginCell().MustStoreUInt(0x9fd3, 16).MustStoreAddr(addr).MustStoreUInt(0, 8).EndCell()
	if got, err := parseSMCRecord(smc); err != nil || got != addr.StringRaw() {
		t.Fatalf("SMC record = %q, %v", got, err)
	}

	for _, malformed := range []*cell.Cell{
		cell.BeginCell().MustStoreUInt(0xba92, 16).MustStoreAddr(addr).EndCell(),
		cell.BeginCell().MustStoreUInt(0xba93, 16).MustStoreAddr(addr).MustStoreUInt(1, 1).EndCell(),
	} {
		if _, err := parseNextResolver(malformed); err == nil {
			t.Fatal("accepted malformed next-resolver record")
		}
	}
	for _, malformed := range []*cell.Cell{
		cell.BeginCell().MustStoreUInt(0x9fd2, 16).MustStoreAddr(addr).MustStoreUInt(0, 8).EndCell(),
		cell.BeginCell().MustStoreUInt(0x9fd3, 16).MustStoreAddr(addr).MustStoreUInt(2, 8).EndCell(),
		cell.BeginCell().MustStoreUInt(0x9fd3, 16).MustStoreAddr(addr).MustStoreUInt(1, 8).EndCell(),
	} {
		if _, err := parseSMCRecord(malformed); err == nil {
			t.Fatal("accepted malformed SMC record")
		}
	}
}

func TestDNSStackParsingRejectsAmbiguity(t *testing.T) {
	value := cell.BeginCell().MustStoreUInt(7, 3).EndCell()
	stack := []json.RawMessage{dnsStackCell(t, "slice", value), json.RawMessage(`["null"]`)}
	parsed, nilValue, err := stackCell(stack, 0)
	if err != nil || nilValue || string(parsed.Hash()) != string(value.Hash()) {
		t.Fatalf("cell = %v, nil=%v, err=%v", parsed, nilValue, err)
	}
	if parsed, nilValue, err = stackCell(stack, 1); err != nil || !nilValue || parsed != nil {
		t.Fatalf("null = %v, nil=%v, err=%v", parsed, nilValue, err)
	}
	for _, raw := range []json.RawMessage{
		json.RawMessage(`["null",{}]`),
		json.RawMessage(`["unsupported"]`),
		json.RawMessage(`["cell",{"bytes":"not-base64"}]`),
		json.RawMessage(`["cell",{"bytes":"te6ccgEBAQEAAgAAAA=="},"extra"]`),
	} {
		if _, _, err := stackCell([]json.RawMessage{raw}, 0); err == nil {
			t.Fatalf("accepted ambiguous stack entry %s", raw)
		}
	}
}

func TestDNSHTTPStackIsTopFirst(t *testing.T) {
	value := cell.BeginCell().MustStoreUInt(0xba93, 16).EndCell()
	// FunC dnsresolve returns (consumed_bits, value), while runGetMethod JSON is
	// [value, consumed_bits]. Keep this fixture transport-shaped so an accidental
	// copy of the bottom-first toslib indices fails loudly.
	stack := []json.RawMessage{dnsStackCell(t, "cell", value), dnsStackNum(t, "32")}
	gotCell, nilValue, err := stackCell(stack, 0)
	if err != nil || nilValue || string(gotCell.Hash()) != string(value.Hash()) {
		t.Fatalf("top cell = %v, nil=%v, err=%v", gotCell, nilValue, err)
	}
	gotBits, err := stackInt(stack, 1)
	if err != nil || gotBits.Uint64() != 32 {
		t.Fatalf("bottom consumed bits = %v, %v", gotBits, err)
	}
	// The same rule fixes get_nft_data and get_auction_info indices.
	identity := []json.RawMessage{
		dnsStackCell(t, "cell", value), dnsStackCell(t, "slice", value),
		dnsStackCell(t, "slice", value), dnsStackNum(t, "99"), dnsStackNum(t, "-1"),
	}
	if index, err := stackInt(identity, 3); err != nil || index.Uint64() != 99 {
		t.Fatalf("top-first NFT index = %v, %v", index, err)
	}
	auction := []json.RawMessage{dnsStackNum(t, "123"), dnsStackNum(t, "7"), dnsStackCell(t, "slice", value)}
	if end, err := stackInt(auction, 0); err != nil || end.Uint64() != 123 {
		t.Fatalf("top-first auction end = %v, %v", end, err)
	}
}

func TestDNSCheckpointBindsFullBlockIdentity(t *testing.T) {
	id := blockID{Type: "tos.blockIdExt", Workchain: -1, Shard: "-9223372036854775808", Seqno: 42,
		RootHash: base64.StdEncoding.EncodeToString(make([]byte, 32)), FileHash: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	checkpoint, err := checkpointFromBlock(id, 1_700_000_000)
	if err != nil || !sameDNSBlock(checkpoint, id) {
		t.Fatalf("checkpoint = %#v, %v", checkpoint, err)
	}
	reorg := id
	reorg.FileHash = base64.StdEncoding.EncodeToString(append([]byte{1}, make([]byte, 31)...))
	if sameDNSBlock(checkpoint, reorg) {
		t.Fatal("same-height reorg accepted as the original checkpoint")
	}
	bad := id
	bad.Workchain = 0
	if _, err := checkpointFromBlock(bad, 1); err == nil {
		t.Fatal("non-masterchain DNS checkpoint accepted")
	}
}

func TestDNSQuorumRejectsMinorityValue(t *testing.T) {
	nodes := []*rpcNode{{}, {}, {}}
	values := map[*rpcNode]string{nodes[0]: "honest", nodes[1]: "honest", nodes[2]: "minority"}
	value, agreed, err := quorumRead(t.Context(), nodes, 2, func(_ context.Context, node *rpcNode) (string, error) {
		return values[node], nil
	})
	if err != nil || value != "honest" || len(agreed) != 2 {
		t.Fatalf("quorum = %q across %d nodes, %v", value, len(agreed), err)
	}
}

func TestSecondLevelLabel(t *testing.T) {
	for name, want := range map[string]string{"alice.tos": "alice", "translate.alice.tos": "alice"} {
		if got := secondLevelLabel(name); got != want {
			t.Fatalf("label(%q) = %q", name, got)
		}
	}
}

func TestDNSComponentBoundaryMatchesTONContracts(t *testing.T) {
	// Root consumes "tos" (3 bytes) and leaves the separator for Collection;
	// consuming the separator (4 bytes) is also a valid resolver boundary.
	query := []byte("tos\x00alice\x00")
	for _, consumed := range []int{3, 4, len(query)} {
		if !dnsComponentBoundary(consumed, query) {
			t.Fatalf("valid boundary %d rejected", consumed)
		}
	}
	if dnsComponentBoundary(2, query) {
		t.Fatal("inside-component boundary accepted")
	}
}

func TestDNSConfigCheckpointMatchesFirstGetter(t *testing.T) {
	for _, tc := range []struct {
		name, field, want string
	}{
		{"matching block", "", "DNS record not found"},
		{"root hash mismatch", "root_hash", "DNS getter checkpoint changed"},
		{"file hash mismatch", "file_hash", "DNS getter checkpoint changed"},
		{"config at another seqno", "seqno", "ConfigParam 4 read is not checkpoint-finalized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			hash := base64.StdEncoding.EncodeToString(make([]byte, 32))
			fork := base64.StdEncoding.EncodeToString(append([]byte{1}, make([]byte, 31)...))
			value := base64.StdEncoding.EncodeToString(cell.BeginCell().MustStoreSlice(make([]byte, 32), 256).EndCell().ToBOC())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var call struct {
					ID     uint64 `json:"id"`
					Method string `json:"method"`
					Params struct {
						Param     int    `json:"param"`
						Seqno     uint64 `json:"seqno"`
						WithProof bool   `json:"with_proof"`
					} `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
					t.Error(err)
					return
				}
				block := map[string]any{"@type": "tos.blockIdExt", "workchain": -1, "shard": masterchainShard,
					"seqno": 42, "root_hash": hash, "file_hash": hash}
				var result any
				switch call.Method {
				case "getConsensusBlock":
					result = map[string]any{"@type": "ext.blocks.consensusBlock", "consensus_block": 42,
						"timestamp": now.Unix(), "last_block_utime": now.Unix()}
				case "getConfigParam":
					if call.Params.Param != 4 || call.Params.Seqno != 42 || !call.Params.WithProof {
						t.Errorf("ConfigParam 4 request did not ask for the finalized block: %+v", call.Params)
					}
					if tc.field == "seqno" {
						block["seqno"] = 41
					}
					result = map[string]any{"@type": "configInfo", "block_id": block,
						"config": map[string]any{"@type": "tvm.cell", "bytes": value}}
				case "runGetMethod":
					if tc.field == "root_hash" || tc.field == "file_hash" {
						block[tc.field] = fork
					}
					result = map[string]any{"@type": "smc.runResult", "exit_code": 0, "block_id": block,
						"stack": []any{[]any{"null"}, []any{"num", "32"}}}
				default:
					t.Errorf("unexpected method %q", call.Method)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": call.ID, "result": result})
			}))
			defer server.Close()
			client, err := chain.NewClient(server.URL, time.Second, 16<<10)
			if err != nil {
				t.Fatal(err)
			}
			resolver := DNSResolver{chain: &Adapter{nodes: []*rpcNode{{client: client}}, quorum: 1, readinessAge: time.Minute}}
			_, err = resolver.ResolveDNSAtFinalizedCheckpoint(t.Context(), "example.tos", strings.Repeat("0", 64))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q: %v", tc.want, err)
			}
		})
	}
}

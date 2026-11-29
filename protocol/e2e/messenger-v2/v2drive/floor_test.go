package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

func replayRecord(t *testing.T, mark uint64) []byte {
	t.Helper()
	payload, err := json.Marshal(struct {
		Version string `json:"version"`
		Mark    uint64 `json:"high_water_mark"`
	}{"tos.service.relay-replay.v2", mark})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(append([]byte("tos.service.relay-record.v2\x00"), payload...))
	raw, err := json.Marshal(struct {
		Payload json.RawMessage `json:"payload"`
		SHA256  string          `json:"sha256"`
	}{payload, hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestReplayFloorDecodesOnlyACheckedRecord(t *testing.T) {
	raw := replayRecord(t, 1_800_000_140)
	if f, err := replayFloor(raw); err != nil || f != 1_800_000_140 {
		t.Fatal(f, err)
	}
	bad := append([]byte(nil), raw...)
	bad[len(bad)-3] ^= 1
	if _, err := replayFloor(bad); err == nil {
		t.Fatal("accepted a record with a broken checksum")
	}
	if _, err := replayFloor(replayRecord(t, 0)); err == nil {
		t.Fatal("accepted a zero mark")
	}
}

func TestFloorCheckRefusesAtFloorAndAdmitsAfter(t *testing.T) {
	agent, delegation, seed := writeOwnerFiles(t, "floor-owner")
	clock := time.Unix(1_800_000_000, 0)
	floor := uint64(clock.Unix()) + 5
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := agenttransport.DecodeProofHeader(r.Header.Get("TOS-Relay-Proof"))
		if err != nil {
			w.WriteHeader(400)
			return
		}
		if p.IssuedAt <= floor {
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"schema":"x","code":"proof_floor"}`))
			return
		}
		w.WriteHeader(200)
	}))
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	var events []probeEvent
	o, err := loadOwner(agent, delegation, seed, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cfg := probeConfig{check: "floor", relays: []*url.URL{base}, agent: agent, timeout: 5 * time.Second, owner: o, floor: floor,
		pool: server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
		now:  func() time.Time { return clock }, sleep: func(d time.Duration) { clock = clock.Add(d) },
		emit: func(e probeEvent) error { events = append(events, e); return nil }}
	if err := runProbe(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Status != 503 || events[0].Code != "proof_floor" || events[0].IssuedAt > floor ||
		events[1].Status != 200 || events[1].IssuedAt <= floor || events[1].Floor != floor {
		t.Fatalf("%+v", events)
	}
	cfg.floor = uint64(clock.Unix()) - 1
	if err := runProbe(context.Background(), cfg); err == nil {
		t.Fatal("ran against a floor that has already passed")
	}
}

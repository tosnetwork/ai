package buyerinit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestExistingBuyerAdoptsOnlyTransportWithoutARegistrationJournal(t *testing.T) {
	w := newWorld(t)
	in := w.input(t)
	if _, err := Apply(t.Context(), in, w.env(true)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(in.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	before, err := DecodeAgentConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	before.TokenAssets = []TokenAssetConfig{{Master: "asset-a", Decimals: 6, MaxPerCallAtomic: "11", MaxWindowAtomic: "22"}, {Master: "asset-b", Decimals: 6, MaxPerCallAtomic: "33", MaxWindowAtomic: "44"}}
	if err = writeAgentConfig(in.ConfigPath, before); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(journalPath(in.StateDir), journalPath(in.StateDir)+".retained"); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(in.StateDir, "financial-journal")
	if err = os.WriteFile(marker, []byte("existing financial record"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, sends, activations := len(w.created), w.sends, w.activations
	in.Relays = []string{"https://relay-c.example", "https://relay-d.example"}
	in.RelayDirectories = []string{"https://directory-a.example", "https://directory-b.example"}
	in.TransportDelegationFile = filepath.Join(filepath.Dir(in.ConfigPath), "transport.delegation")
	in.TransportSeedFile = filepath.Join(filepath.Dir(in.ConfigPath), "transport.seed")
	in.RelayCAFile = filepath.Join(filepath.Dir(in.ConfigPath), "new-ca.pem")
	planned, err := Plan(t.Context(), in, w.env(false))
	if err != nil || planned.Complete {
		t.Fatal("transport plan", planned, err)
	}
	current, err := os.ReadFile(in.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	expectedRaw, err := json.MarshalIndent(before, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(current, append(expectedRaw, '\n')) {
		t.Fatal("plan changed config")
	}
	for range 2 {
		r, err := Apply(t.Context(), in, w.env(true))
		if err != nil || !r.Complete || r.AgentID != before.BuyerAgentID {
			t.Fatal("adoption", r, err)
		}
	}
	afterRaw, err := os.ReadFile(in.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	after, err := DecodeAgentConfig(afterRaw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after.Relays, in.Relays) || !reflect.DeepEqual(after.RelayDirectories, in.RelayDirectories) || after.TransportSeedFile != in.TransportSeedFile || after.TransportDelegationFile != in.TransportDelegationFile || after.RelayCAFile != in.RelayCAFile {
		t.Fatal("transport flags lost")
	}
	after.Relays, after.RelayDirectories, after.RelayCAFile = before.Relays, before.RelayDirectories, before.RelayCAFile
	after.TransportDelegationFile, after.TransportSeedFile = before.TransportDelegationFile, before.TransportSeedFile
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("non-transport configuration changed\ngot %+v\nwant %+v", after, before)
	}
	if len(w.created) != created || w.sends != sends || w.activations != activations {
		t.Fatal("transport adoption created or sent")
	}
	if _, err = os.Stat(journalPath(in.StateDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("adoption fabricated a registration journal", err)
	}
	if retained, err := os.ReadFile(marker); err != nil || string(retained) != "existing financial record" {
		t.Fatal("financial journal changed", err)
	}
}

func TestExistingBuyerAdoptionRefusesMissingOrChangedAuthority(t *testing.T) {
	for _, kind := range []string{"absent", "revoked", "controller", "wallet", "budget", "state", "network", "unavailable"} {
		t.Run(kind, func(t *testing.T) {
			w := newWorld(t)
			in := w.input(t)
			result, err := Apply(context.Background(), in, w.env(true))
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(in.ConfigPath)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "absent":
				delete(w.agents, result.AgentID)
			case "revoked":
				a := w.agents[result.AgentID]
				a.state.Tombstoned = true
				w.agents[result.AgentID] = a
			case "controller":
				in.Controller = "another"
			case "wallet":
				in.Wallet = "another"
			case "budget":
				in.Budget.MaxCalls++
			case "state":
				in.StateDir += "-other"
			case "network":
				in.NetworkLabel = "different"
			case "unavailable":
				w.genesisErr = errors.New("endpoint unavailable")
			}
			sends, created := w.sends, len(w.created)
			if _, err = Apply(t.Context(), in, w.env(true)); err == nil {
				t.Fatal("adopted invalid authority")
			}
			after, err := os.ReadFile(in.ConfigPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) || w.sends != sends || len(w.created) != created {
				t.Fatal("refused adoption changed config or sent")
			}
		})
	}
}

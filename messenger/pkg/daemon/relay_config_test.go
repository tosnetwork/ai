package daemon

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func relayConfig(t *testing.T) Config {
	t.Helper()
	config := testConfig(t)
	publicationFixture(t, &config, time.Unix(1_900_000_000, 0))
	root := filepath.Dir(config.StateDir)
	config.Transport = TransportAgentPacketRelay
	config.Discovery = DiscoveryConfig{Mode: DiscoveryContactFiles, ContactDir: filepath.Join(root, "contacts")}
	config.RelayCarriage = &RelayCarriageConfig{
		CardPath:          filepath.Join(root, "chat-card.json"),
		EvidenceExportDir: filepath.Join(root, "export"),
	}
	config.RelayCarriage.Carrier = CarrierBuiltin
	config.RelayCarriage.Builtin = &BuiltinCarrierConfig{StateDir: filepath.Join(root, "chat-lane"),
		Relays:                  []string{"https://relay-one.example", "https://relay-two.example"},
		Directories:             []string{"https://directory-one.example", "https://directory-two.example"},
		TransportDelegationPath: filepath.Join(root, "chat-delegation.bin"),
		TransportKeyPath:        filepath.Join(root, "chat-transport.seed"),
		Signer: BuiltinSignerConfig{Binary: "/usr/local/bin/tosctl", SHA256: strings.Repeat("a", 64),
			ConfigPath: "/etc/tosctl.json", VaultURL: "http://127.0.0.1:8200", Controller: "chat",
			KeyID: "mldsa44:" + strings.Repeat("b", 64)}}
	config.MLDSA44Verifier = &MLDSA44VerifierConfig{Binary: "/usr/local/bin/tosctl", SHA256: strings.Repeat("a", 64)}
	return config
}

func TestRelayCarriageConfigurationIsCheckedAsAWhole(t *testing.T) {
	if err := relayConfig(t).Validate(); err != nil {
		t.Fatalf("valid relay configuration: %v", err)
	}
	cases := map[string]func(*Config){
		"relay without carriage": func(c *Config) { c.RelayCarriage = nil },
		// The builtin lane verifies every carried packet's ML-DSA-44 sender
		// signature; without the helper it could not open.
		"carriage without verifier": func(c *Config) { c.MLDSA44Verifier = nil },
		"carriage without relay":    func(c *Config) { c.Transport = TransportNone },
		"relay with network peers":  func(c *Config) { c.Discovery = DiscoveryConfig{Mode: DiscoveryNone} },
		"relay without prekeys":     func(c *Config) { c.Publication = PublicationConfig{Mode: PublicationNone} },
		"relative contact dir":      func(c *Config) { c.Discovery.ContactDir = "contacts" },
		"contact dir with DHT":      func(c *Config) { c.Discovery.DHTGlobalConfigPath = "/etc/global.json" },
		"relative card":             func(c *Config) { c.RelayCarriage.CardPath = "card.json" },
		"export is contact dir":     func(c *Config) { c.RelayCarriage.EvidenceExportDir = c.Discovery.ContactDir },
		"export inside contacts":    func(c *Config) { c.RelayCarriage.EvidenceExportDir = filepath.Join(c.Discovery.ContactDir, "x") },
		"short re-deposit":          func(c *Config) { c.RelayCarriage.RedepositIntervalSeconds = 599 },
		"long re-deposit":           func(c *Config) { c.RelayCarriage.RedepositIntervalSeconds = 20*3600 + 1 },
		// Its nanosecond product wraps to about 11.6 minutes, which must not
		// pass as an interval.
		"wrapping re-deposit": func(c *Config) { c.RelayCarriage.RedepositIntervalSeconds = 18_446_744_073 + 700 },
		"relative MLS driver": func(c *Config) { c.RelayCarriage.MLSDriverPath = "tos-openmls-driver" },
		"MLS driver in state": func(c *Config) { c.RelayCarriage.MLSDriverPath = filepath.Join(c.StateDir, "driver") },
		"MLS timeout alone":   func(c *Config) { c.RelayCarriage.MLSDriverTimeoutSeconds = 5 },
		"long MLS timeout": func(c *Config) {
			c.RelayCarriage.MLSDriverPath, c.RelayCarriage.MLSDriverTimeoutSeconds = "/usr/bin/tos-openmls-driver", 61
		},
		"own relay TTL above 24 h": func(c *Config) { c.RelayCarriage.OwnRelayMaxTTLSeconds = 86_401 },
		"dns contacts": func(c *Config) {
			c.ContactDNS = &ContactDNSConfig{BaseURL: "https://dns.example", BearerTokenFile: "/run/token"}
		},
	}
	for name, mutate := range cases {
		config := relayConfig(t)
		mutate(&config)
		if err := config.Validate(); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	tests := relayConfig(t)
	tests.RelayCarriage.RedepositIntervalSeconds = 600
	if err := tests.Validate(); err != nil || tests.RelayCarriage.RedepositInterval() != MinRelayRedepositInterval {
		t.Fatalf("shortest test re-deposit interval: %v", err)
	}
	if relayConfig(t).RelayCarriage.RedepositInterval() != 20*time.Hour {
		t.Fatal("default re-deposit interval is not 20 h")
	}
	rooms := relayConfig(t)
	rooms.RelayCarriage.MLSDriverPath = "/usr/bin/tos-openmls-driver"
	if err := rooms.Validate(); err != nil || rooms.RelayCarriage.MLSDriverTimeout() != 10*time.Second {
		t.Fatalf("private rooms over the relay: %v", err)
	}
	if rooms.RoomClockSkew() != time.Duration(rooms.Admission.MaxClockSkewSeconds)*time.Second || rooms.RoomClockSkew() <= 0 {
		t.Fatalf("room clock skew: %v", rooms.RoomClockSkew())
	}
	if rooms.RelayCarriage.OwnRelayMaxTTL() != 86_400 {
		t.Fatalf("default own relay TTL: %d", rooms.RelayCarriage.OwnRelayMaxTTL())
	}
	rooms.RelayCarriage.OwnRelayMaxTTLSeconds = 3_600
	if err := rooms.Validate(); err != nil || rooms.RelayCarriage.OwnRelayMaxTTL() != 3_600 {
		t.Fatalf("a 1 h own relay TTL: %v", err)
	}
	contactFiles := testConfig(t)
	contactFiles.Discovery = DiscoveryConfig{Mode: DiscoveryContactFiles, ContactDir: "/x/contacts"}
	if err := contactFiles.Validate(); err == nil || !strings.Contains(err.Error(), "together") {
		t.Fatalf("contact-files without relay transport: %v", err)
	}
}

func builtinRelayConfig(t *testing.T) Config { t.Helper(); return relayConfig(t) }

// carrier builtin runs the chat lane in process: it takes no carrier sockets,
// needs its own section, and rejects an absent or unknown carrier.
func TestBuiltinCarrierConfigurationIsCheckedAsAWhole(t *testing.T) {
	if err := builtinRelayConfig(t).Validate(); err != nil {
		t.Fatalf("valid builtin configuration: %v", err)
	}
	cases := map[string]func(*Config){
		"builtin without section": func(c *Config) { c.RelayCarriage.Builtin = nil },
		"section without builtin": func(c *Config) { c.RelayCarriage.Carrier = "" },
		"unknown carrier":         func(c *Config) { c.RelayCarriage.Carrier = "openfox" },
		"one relay":               func(c *Config) { c.RelayCarriage.Builtin.Relays = c.RelayCarriage.Builtin.Relays[:1] },
		"one directory":           func(c *Config) { c.RelayCarriage.Builtin.Directories = c.RelayCarriage.Builtin.Directories[:1] },
		"five directories": func(c *Config) {
			c.RelayCarriage.Builtin.Directories = []string{"https://d1.example", "https://d2.example", "https://d3.example",
				"https://d4.example", "https://d5.example"}
		},
		"repeated directory":     func(c *Config) { c.RelayCarriage.Builtin.Directories[1] = c.RelayCarriage.Builtin.Directories[0] },
		"repeated relay":         func(c *Config) { c.RelayCarriage.Builtin.Relays[1] = c.RelayCarriage.Builtin.Relays[0] },
		"plain HTTP relay":       func(c *Config) { c.RelayCarriage.Builtin.Relays[0] = "http://relay-one.example" },
		"lane inside state dir":  func(c *Config) { c.RelayCarriage.Builtin.StateDir = filepath.Join(c.StateDir, "lane") },
		"relative delegation":    func(c *Config) { c.RelayCarriage.Builtin.TransportDelegationPath = "delegation.bin" },
		"no controller":          func(c *Config) { c.RelayCarriage.Builtin.Signer.Controller = "" },
		"bad key id":             func(c *Config) { c.RelayCarriage.Builtin.Signer.KeyID = "ed25519:00" },
		"hint TTL above a day":   func(c *Config) { c.RelayCarriage.Builtin.HintTTLSeconds = 86_401 },
		"carry budget too small": func(c *Config) { c.RelayCarriage.Builtin.CarryBudgetBytes = 1 << 20 },
		"carry budget too large": func(c *Config) { c.RelayCarriage.Builtin.CarryBudgetBytes = 5 << 30 },
	}
	for name, mutate := range cases {
		config := builtinRelayConfig(t)
		mutate(&config)
		if err := config.Validate(); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	single := builtinRelayConfig(t)
	single.RelayCarriage.Builtin.Relays = single.RelayCarriage.Builtin.Relays[:1]
	single.RelayCarriage.Builtin.TestSingleRelay = true
	if err := single.Validate(); err != nil {
		t.Fatalf("an explicit single-relay test lane: %v", err)
	}
}

func TestBuiltinConfigRefusesRemovedNetworkMode(t *testing.T) {
	config := builtinRelayConfig(t)
	raw, e := json.Marshal(config)
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]any
	if e = json.Unmarshal(raw, &fields); e != nil {
		t.Fatal(e)
	}
	relay := fields["relay_carriage"].(map[string]any)
	relay["builtin"].(map[string]any)["network_mode"] = "test-network-legacy-epoch-zero"
	raw, e = json.Marshal(fields)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = DecodeConfig(raw); e == nil || !strings.Contains(e.Error(), "network_mode") {
		t.Fatal("removed mode accepted or refused for another reason", e)
	}
}

func TestExternalCarrierConfigurationIsRefused(t *testing.T) {
	for _, field := range []string{"carry_socket_path", "listen_socket_path", "timeout_seconds"} {
		t.Run(field, func(t *testing.T) {
			config := relayConfig(t)
			raw, e := json.Marshal(config)
			if e != nil {
				t.Fatal(e)
			}
			var fields map[string]any
			if e = json.Unmarshal(raw, &fields); e != nil {
				t.Fatal(e)
			}
			relay := fields["relay_carriage"].(map[string]any)
			if field == "timeout_seconds" {
				relay[field] = 30
			} else {
				relay[field] = "/run/removed.sock"
			}
			raw, e = json.Marshal(fields)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = DecodeConfig(raw); e == nil || !strings.Contains(e.Error(), field) {
				t.Fatal("removed field was not refused by name", e)
			}
		})
	}
	config := relayConfig(t)
	config.RelayCarriage.Carrier = ""
	if e := config.Validate(); e == nil {
		t.Fatal("external mode accepted")
	}
}

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/nativewallet"
)

func TestTransportKeygenWritesOnlyPrivateSeedAndPublicOutput(t *testing.T) {
	var previous []byte
	for i := 0; i < 2; i++ {
		path := filepath.Join(privateMaterialDir(t), "transport.seed")
		var out bytes.Buffer
		if err := transportKeygenCommand([]string{"--seed-out", path}, &out); err != nil {
			t.Fatal(err)
		}
		seed, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		defer clear(seed)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 || len(seed) != 32 {
			t.Fatal(st, err)
		}
		key := ed25519.NewKeyFromSeed(seed)
		defer clear(key)
		if out.String() != hex.EncodeToString(key.Public().(ed25519.PublicKey))+"\n" {
			t.Fatal("output is not solely the public key")
		}
		if i > 0 && bytes.Equal(previous, seed) {
			t.Fatal("keygen reused entropy")
		}
		previous = bytes.Clone(seed)
		defer clear(previous)
	}
}

type syncTransportFile struct {
	*os.File
	steps *[]string
	fail  string
}

func (f syncTransportFile) Sync() error {
	*f.steps = append(*f.steps, "file-sync")
	if f.fail == "file" {
		return errors.New("file sync failed")
	}
	return f.File.Sync()
}
func (f syncTransportFile) Close() error { *f.steps = append(*f.steps, "close"); return f.File.Close() }

type afterSyncOutput struct {
	bytes.Buffer
	steps *[]string
	t     *testing.T
}

func (w *afterSyncOutput) Write(p []byte) (int, error) {
	w.t.Helper()
	if !reflect.DeepEqual(*w.steps, []string{"file-sync", "close", "directory-sync"}) {
		w.t.Fatal("public output before durable seed", *w.steps)
	}
	return w.Buffer.Write(p)
}
func TestTransportMaterialSyncsBeforePrintingAndRefusesSyncFailures(t *testing.T) {
	for _, fail := range []string{"", "file", "directory"} {
		t.Run(fail, func(t *testing.T) {
			path := filepath.Join(privateMaterialDir(t), "seed")
			steps := []string{}
			ops := materialIO()
			create := ops.create
			ops.create = func(parent *transportMaterialParent, p string, flags int, mode os.FileMode) (transportMaterialFile, error) {
				if mode != 0o600 {
					t.Fatal("creation mode", mode)
				}
				f, err := create(parent, p, flags, mode)
				if err != nil {
					return nil, err
				}
				return syncTransportFile{f.(*os.File), &steps, fail}, nil
			}
			ops.syncDirectory = func(parent *transportMaterialParent) error {
				steps = append(steps, "directory-sync")
				if fail == "directory" {
					return errors.New("directory sync failed")
				}
				return materialIO().syncDirectory(parent)
			}
			out := &afterSyncOutput{steps: &steps, t: t}
			err := transportKeygenWith([]string{"--seed-out", path}, out, io.Discard, bytes.NewReader(bytes.Repeat([]byte{9}, 32)), ops)
			if fail == "" {
				if err != nil || out.Len() != 65 {
					t.Fatal(err, out.Len())
				}
			} else if err == nil || out.Len() != 0 {
				t.Fatal("sync failure advertised a key", err)
			}
		})
	}
}
func TestTransportMaterialExclusiveCreateClosesTheRace(t *testing.T) {
	path := filepath.Join(privateMaterialDir(t), "seed")
	ops := materialIO()
	create := ops.create
	ops.create = func(parent *transportMaterialParent, p string, flags int, mode os.FileMode) (transportMaterialFile, error) {
		if err := parent.root.WriteFile(p, []byte("racing file"), 0o600); err != nil {
			t.Fatal(err)
		}
		return create(parent, p, flags, mode)
	}
	var out bytes.Buffer
	if err := transportKeygenWith([]string{"--seed-out", path}, &out, io.Discard, bytes.NewReader(make([]byte, 32)), ops); !errors.Is(err, os.ErrExist) || out.Len() != 0 {
		t.Fatal("race was not refused", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "racing file" {
		t.Fatal("racing file changed", err)
	}
}
func TestTransportMaterialRefusesExistingSymlinkAndUntrustedParent(t *testing.T) {
	for _, kind := range []string{"existing", "symlink", "dangling", "public-parent", "ancestor-symlink", "relative"} {
		t.Run(kind, func(t *testing.T) {
			dir := privateMaterialDir(t)
			path := filepath.Join(dir, "seed")
			target := filepath.Join(dir, "target")
			switch kind {
			case "existing":
				if err := os.WriteFile(path, []byte("retained"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.WriteFile(target, []byte("retained"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			case "dangling":
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			case "public-parent":
				if err := os.Chmod(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			case "ancestor-symlink":
				link := filepath.Join(privateMaterialDir(t), "link")
				if err := os.Symlink(dir, link); err != nil {
					t.Fatal(err)
				}
				path = filepath.Join(link, "seed")
			case "relative":
				path = "relative-seed"
			}
			var out bytes.Buffer
			if err := transportKeygenCommand([]string{"--seed-out", path}, &out); err == nil || out.Len() != 0 {
				t.Fatal("unsafe output accepted")
			}
			if kind == "existing" {
				raw, err := os.ReadFile(path)
				if err != nil || string(raw) != "retained" {
					t.Fatal("existing seed changed", err)
				}
			}
			if kind == "symlink" {
				raw, err := os.ReadFile(target)
				if err != nil || string(raw) != "retained" {
					t.Fatal("symlink target changed", err)
				}
			}
			if kind == "dangling" {
				if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("symlink target created", err)
				}
			}
		})
	}
}
func TestTransportKeygenRefusesEntropyFailure(t *testing.T) {
	path := filepath.Join(privateMaterialDir(t), "seed")
	var out bytes.Buffer
	if err := transportKeygenWith([]string{"--seed-out", path}, &out, io.Discard, strings.NewReader("short"), materialIO()); err == nil || out.Len() != 0 {
		t.Fatal("short entropy accepted")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("entropy failure created a seed", err)
	}
}
func TestTransportPublicModeAndRawDelegationOutput(t *testing.T) {
	dir := privateMaterialDir(t)
	configPath := filepath.Join(dir, "config.json")
	config := commandTransportConfig()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(configPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	seed := bytes.Repeat([]byte{7}, 32)
	key := ed25519.NewKeyFromSeed(seed)
	defer clear(key)
	public := hex.EncodeToString(key.Public().(ed25519.PublicKey))
	d := agenttransport.Delegation{AuthorizationEpoch: 1, Purposes: agenttransport.Relay | agenttransport.Hints, NotBefore: 1800000000, NotAfter: 1802592000, MaxCredentialSeconds: 21600}
	d.AgentDigest[0] = 1
	d.PolicyHash[0] = 2
	copy(d.TransportKey[:], key.Public().(ed25519.PublicKey))
	wire, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(dir, "delegation")
	args := []string{"--transport-config", configPath, "--journal", filepath.Join(dir, "journal"), "--authorization-epoch", "1", "--agent", d.AgentID(), "--transport-public-key", public, "--purposes", "relay,hints", "--lifetime-seconds", "2592000", "--delegation-out", outputPath}
	calls := 0
	finalized := false
	issue := func(_ context.Context, _ transportConfig, _ string, r nativewallet.TransportRequest, _ transportIssueOptions, _ func(context.Context, nativewallet.Review) error) (nativewallet.TransportResult, error) {
		calls++
		if r.KeyName != "" || r.TransportPublicKey != public || r.Purposes != 3 || r.Lifetime != 2592000 {
			t.Fatal("wrong public request", r)
		}
		finalized = true
		return nativewallet.TransportResult{Delegation: wire}, nil
	}
	var out, review bytes.Buffer
	if err = transportCommandWith(t.Context(), args, strings.NewReader(""), &out, &review, issue); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(outputPath)
	if err != nil || !bytes.Equal(saved, wire) || len(saved) != 167 || !finalized {
		t.Fatal("raw output", err)
	}
	st, err := os.Stat(outputPath)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal(st, err)
	}
	var result struct {
		Delegation string `json:"delegation_base64"`
	}
	if err = json.Unmarshal(out.Bytes(), &result); err != nil || result.Delegation != base64.StdEncoding.EncodeToString(wire) {
		t.Fatal(err, out.String())
	}
	out.Reset()
	if err = transportCommandWith(t.Context(), args, strings.NewReader(""), &out, &review, issue); err == nil || calls != 1 || out.Len() != 0 {
		t.Fatal("existing output reached issuance", err, calls)
	}
	if err = os.Remove(outputPath); err != nil {
		t.Fatal(err)
	}
	refused := func(context.Context, transportConfig, string, nativewallet.TransportRequest, transportIssueOptions, func(context.Context, nativewallet.Review) error) (nativewallet.TransportResult, error) {
		return nativewallet.TransportResult{Delegation: wire}, errors.New("not finalized")
	}
	if err = transportCommandWith(t.Context(), args, strings.NewReader(""), &out, &review, refused); err == nil || out.Len() != 0 {
		t.Fatal("refusal exported")
	}
	if _, err = os.Lstat(outputPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("refusal wrote a delegation")
	}
	for _, extra := range [][]string{{"--key-name", "label"}, {"--vault-helper", "/unused"}, {"--transport-public-key", "bad"}} {
		if err = transportCommandWith(t.Context(), append(append([]string{}, args...), extra...), strings.NewReader(""), &out, &review, issue); err == nil || calls != 1 {
			t.Fatal("mixed or invalid key mode reached issuer", err)
		}
	}
	none := []string{"--transport-config", configPath, "--authorization-epoch", "1"}
	if err = transportCommandWith(t.Context(), none, strings.NewReader(""), &out, &review, issue); err == nil || !strings.Contains(err.Error(), "exactly one") {
		t.Fatal("neither mode accepted", err)
	}
}
func TestTransportPurposeNamesAndMasks(t *testing.T) {
	for input, want := range map[string]agenttransport.Purpose{"relay,hints": 3, "direct": 4, "relay,hints,direct": 7, "3": 3} {
		if got, err := parseTransportPurposes(input); err != nil || got != want {
			t.Fatal(input, got, err)
		}
	}
	for _, input := range []string{"", "0", "8", "relay,relay", "relay,unknown", "relay,", "Relay", "relay, hints"} {
		if _, err := parseTransportPurposes(input); err == nil {
			t.Fatal("bad purpose", input)
		}
	}
}

var _ io.Writer = (*afterSyncOutput)(nil)

func privateMaterialDir(t *testing.T) string {
	t.Helper()
	path := t.TempDir()
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTransportMaterialKeepsExactModeWithRestrictiveCreation(t *testing.T) {
	path := filepath.Join(privateMaterialDir(t), "seed")
	ops := materialIO()
	ops.create = func(parent *transportMaterialParent, p string, flags int, _ os.FileMode) (transportMaterialFile, error) {
		return parent.root.OpenFile(p, flags, 0o400)
	}
	var out bytes.Buffer
	if err := transportKeygenWith([]string{"--seed-out", path}, &out, io.Discard, bytes.NewReader(make([]byte, 32)), ops); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("mode not exact", st, err)
	}
}

func TestTransportPublicActionHashConfirmationDoesNotReadStdin(t *testing.T) {
	dir := privateMaterialDir(t)
	raw, err := json.Marshal(commandTransportConfig())
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "config.json")
	if err = os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--transport-config", config, "--journal", filepath.Join(dir, "journal"), "--authorization-epoch", "1", "--transport-public-key", strings.Repeat("12", 32)}
	var out, review bytes.Buffer
	confirmed := 0
	issue := func(ctx context.Context, _ transportConfig, _ string, _ nativewallet.TransportRequest, _ transportIssueOptions, confirm func(context.Context, nativewallet.Review) error) (nativewallet.TransportResult, error) {
		if err := confirm(ctx, nativewallet.Review{ActionHash: "sha256:" + strings.Repeat("ab", 32)}); err != nil {
			return nativewallet.TransportResult{}, err
		}
		confirmed++
		return nativewallet.TransportResult{}, errors.New("confirmed test boundary")
	}
	// The first invocation prints the review, but EOF cannot authorize signing.
	if err = transportCommandWith(t.Context(), args, strings.NewReader(""), &out, &review, issue); err == nil || confirmed != 0 {
		t.Fatal("review pass authorized", err)
	}
	if !strings.Contains(review.String(), "sha256:"+strings.Repeat("ab", 32)) {
		t.Fatal("missing review")
	}
	for _, hash := range []string{"", "sha256:" + strings.Repeat("cd", 32)} {
		if err = transportCommandWith(t.Context(), append(append([]string{}, args...), "--action-hash", hash), forbiddenTransportInput{t}, &out, &review, issue); err == nil || confirmed != 0 {
			t.Fatal("wrong hash authorized", err)
		}
	}
	if err = transportCommandWith(t.Context(), append(args, "--action-hash", "sha256:"+strings.Repeat("ab", 32)), forbiddenTransportInput{t}, &out, &review, issue); (err == nil || err.Error() != "confirmed test boundary") || confirmed != 1 {
		t.Fatal("reviewed hash refused", err)
	}
}

type forbiddenTransportInput struct{ t *testing.T }

func (r forbiddenTransportInput) Read([]byte) (int, error) {
	r.t.Fatal("explicit confirmation read stdin")
	return 0, io.EOF
}

func TestTransportMaterialPinsCreationAndSyncToTheSameDirectory(t *testing.T) {
	for _, replacement := range []string{"directory", "symlink"} {
		t.Run(replacement, func(t *testing.T) {
			base := privateMaterialDir(t)
			parent := filepath.Join(base, "parent")
			retired := filepath.Join(base, "retired")
			other := filepath.Join(base, "other")
			for _, dir := range []string{parent, other} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(parent, "seed")
			ops := materialIO()
			open := ops.openParent
			synced := false
			ops.openParent = func(path string) (*transportMaterialParent, error) {
				pin, err := open(path)
				if err != nil {
					return nil, err
				}
				pin.directory = transportSyncRecorder{pin.directory, &synced}
				if err = os.Rename(parent, retired); err != nil {
					t.Fatal(err)
				}
				if replacement == "symlink" {
					err = os.Symlink(other, parent)
				} else {
					err = os.Mkdir(parent, 0700)
				}
				if err != nil {
					t.Fatal(err)
				}
				return pin, nil
			}
			var out bytes.Buffer
			if err := transportKeygenWith([]string{"--seed-out", path}, &out, io.Discard, bytes.NewReader(bytes.Repeat([]byte{11}, 32)), ops); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(retired, "seed"))
			if err != nil || !bytes.Equal(raw, bytes.Repeat([]byte{11}, 32)) || out.Len() != 65 || !synced {
				t.Fatal("seed or sync escaped pinned parent", err, synced)
			}
			for _, dir := range []string{parent, other} {
				if _, err = os.Lstat(filepath.Join(dir, "seed")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("replacement directory received a seed", dir, err)
				}
			}
		})
	}
}

type transportSyncRecorder struct {
	transportDirectoryFile
	synced *bool
}

func (r transportSyncRecorder) Sync() error { *r.synced = true; return r.transportDirectoryFile.Sync() }

func TestTransportKeygenHelpListsSeedOutputOnlyOnStderr(t *testing.T) {
	for _, option := range []string{"-h", "--help"} {
		var out, usage bytes.Buffer
		err := transportKeygenWith([]string{option}, &out, &usage, strings.NewReader(""), materialIO())
		if !errors.Is(err, flag.ErrHelp) || out.Len() != 0 || !strings.Contains(usage.String(), "-seed-out") || !strings.Contains(usage.String(), "Usage of transport-keygen") {
			t.Fatal("help lost the flag or used the public-key stream", err, out.String(), usage.String())
		}
	}
}

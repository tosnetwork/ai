package agentpacketrelay

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var retiredRelayNames = map[string]bool{"Store": true, "Client": true, "Server": true, "ServerConfig": true, "ClientConfig": true, "NewServer": true, "NewClient": true, "NewMemoryStore": true, "OpenDiskStore": true, "RelayDescription": true, "DepositOutcome": true, "DepositResult": true, "DepositStored": true, "DepositDuplicate": true, "DepositRetryable": true}

func v2OnlySource(path string, raw []byte) bool {
	f, e := parser.ParseFile(token.NewFileSet(), path, raw, 0)
	if e != nil {
		return false
	}
	old := filepath.ToSlash(path)
	if strings.Contains(old, "/pkg/carrierapi/") {
		return false
	}
	own := strings.Contains(old, "/pkg/agentpacketrelay/")
	if own {
		switch filepath.Base(path) {
		case "server.go", "store.go", "disk.go", "memory.go", "client.go":
			return false
		}
	}
	aliases := map[string]bool{}
	for _, i := range f.Imports {
		p, e := strconv.Unquote(i.Path.Value)
		if e != nil {
			return false
		}
		if p == "github.com/tosnetwork/ai/messenger/pkg/carrierapi" {
			return false
		}
		if p == "github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay" {
			name := "agentpacketrelay"
			if i.Name != nil {
				name = i.Name.Name
			}
			if name == "." || name == "_" {
				return false
			}
			aliases[name] = true
		}
	}
	allowed := true
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.TypeSpec:
			if own && retiredRelayNames[x.Name.Name] {
				allowed = false
			}
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok && aliases[id.Name] && retiredRelayNames[x.Sel.Name] {
				allowed = false
			}
		}
		return true
	})
	return allowed
}

func TestV2OnlySourceInventory(t *testing.T) {
	root := filepath.Clean(filepath.Join("..", "..", ".."))
	for _, old := range []string{"messenger/pkg/carrierapi", "protocol/cmd/tos-service-packet-relay", "protocol/deploy/packet-relay"} {
		if _, e := os.Stat(filepath.Join(root, old)); !os.IsNotExist(e) {
			t.Fatal("retired surface exists", old, e)
		}
	}
	checked := 0
	for _, tree := range []string{"protocol", "messenger", "provider", "gateway", "execution"} {
		e := filepath.WalkDir(filepath.Join(root, tree), func(path string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				switch d.Name() {
				case "target", "vendor", "node_modules":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") {
				return nil
			}
			raw, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			checked++
			if !v2OnlySource(path, raw) {
				t.Error("retired dependency", path)
			}
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
	}
	if checked < 200 {
		t.Fatal("inventory was vacuous", checked)
	}
}
func TestV2OnlyGuardRejectsRetiredDeclarationsAndAliases(t *testing.T) {
	for _, tc := range []struct {
		path, body string
		allowed    bool
	}{
		{"/pkg/agentpacketrelay/v2_store.go", "package agentpacketrelay;type V2Store struct{}", true},
		{"/pkg/agentpacketrelay/server.go", "package agentpacketrelay", false},
		{"/pkg/agentpacketrelay/api.go", "package agentpacketrelay;type Store struct{}", false},
		{"/pkg/carrierapi/api.go", "package carrierapi", false},
		{"/provider/tool.go", `package p;import x "github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay";var _=x.NewClient`, false},
		{"/provider/tool.go", `package p;import x "github.com/tosnetwork/ai/messenger/pkg/carrierapi";var _=x.NewClient`, false},
		{"/provider/tool.go", `package p;import x "github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay";var _=x.NewV2Client`, true},
	} {
		if v2OnlySource(tc.path, []byte(tc.body)) != tc.allowed {
			t.Fatal("guard missed its control", tc.path, tc.body)
		}
	}
}

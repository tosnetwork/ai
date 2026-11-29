// Command v2probe is an evidence-only interface probe. Catalog mode touches no
// socket; call mode uses the production runtime client and never owner authority.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/localapi"
	"github.com/tosnetwork/ai/messenger/pkg/mcpmessenger"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
)

type catalog struct {
	Schema   string               `json:"request_schema"`
	Registry string               `json:"registry_code_hash"`
	Tools    []string             `json:"mcp_tools"`
	Runtime  []localapi.Operation `json:"runtime_operations"`
	Owner    []localapi.Operation `json:"owner_operations"`
}

func interfaces() catalog {
	return catalog{localapi.RequestSchema, nativecore.RegistryV2CodeHash,
		[]string{mcpmessenger.ToolResolve, mcpmessenger.ToolSend, mcpmessenger.ToolReceive, mcpmessenger.ToolConversations, mcpmessenger.ToolStatus},
		[]localapi.Operation{localapi.OpResolveContact, localapi.OpEnsureDirectConversation, localapi.OpSendDirect, localapi.OpMessageStatus, localapi.OpListConversations, localapi.OpPending, localapi.OpClaim, localapi.OpComplete, localapi.OpCompose, localapi.OpListRooms, localapi.OpRoomGaps},
		[]localapi.Operation{localapi.OpGrantAction, localapi.OpDenyAction, localapi.OpRemoveContact, localapi.OpCreateRoom, localapi.OpAddRoomMember, localapi.OpJoinRoom, localapi.OpRemoveRoomMember}}
}
func request(raw []byte) (localapi.Request, error) {
	if len(raw) > localapi.MaxFrameBytes {
		return localapi.Request{}, errors.New("request too large")
	}
	r, err := localapi.DecodeRequest(raw)
	if err != nil {
		return r, err
	}
	if !localapi.Permits(localapi.PrincipalRuntime, r.Op) || localapi.Deciding(r.Op) {
		return r, errors.New("runtime probe refuses owner operation")
	}
	return r, nil
}
func run(args []string, in io.Reader, out io.Writer) error {
	f := flag.NewFlagSet("v2probe", flag.ContinueOnError)
	socket := f.String("socket", "", "runtime socket; omitted in catalog mode")
	call := f.Bool("call", false, "make one explicit runtime call from a request on stdin")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if !*call {
		if *socket != "" {
			return errors.New("catalog mode takes no socket")
		}
		return json.NewEncoder(out).Encode(interfaces())
	}
	if !filepath.IsAbs(*socket) {
		return errors.New("absolute runtime socket required")
	}
	raw, err := io.ReadAll(io.LimitReader(in, int64(localapi.MaxFrameBytes)+1))
	if err != nil {
		return err
	}
	r, err := request(raw)
	if err != nil {
		return err
	}
	client, err := localapi.NewClient(*socket, 30*time.Second)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := mcpmessenger.CheckRuntimeSocket(ctx, client); err != nil {
		return err
	}
	response, err := client.Call(ctx, r)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(response)
}
func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "V2 interface probe refused:", err)
		os.Exit(1)
	}
}

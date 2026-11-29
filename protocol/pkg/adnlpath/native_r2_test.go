package adnlpath

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// Literal wire templates follow adnl/TRANSPORT.md and the native emitter at
// f159e718c898 (info, dial, op_done and incoming_resolved). Only deterministic
// keys, a synthetic address and handles replace the documented placeholders.
// Neither requests nor replies are generated with this package's JSON codec.
func TestNativeR2Transcript(t *testing.T) {
	local, short, peer, channel := strings.Repeat("01", 32), strings.Repeat("03", 32), strings.Repeat("02", 32), strings.Repeat("04", 16)
	address := sha256.Sum256([]byte("native-r2-transcript-address"))
	binding := `"local_adnl_key":"` + local + `","peer_adnl_key":"` + peer + `"`
	steps := []struct{ request, result string }{
		{`{"version":1,"id":1,"op":"info","params":{}}`, `{"adnl_key":"` + local + `","adnl_id":"` + short + `","port":19000,"ipv4_egress":true,"address_policy":"public"}`},
		{`{"version":1,"id":2,"op":"dial","params":{"peer_adnl_key":"` + peer + `","ipv4":"` + hex.EncodeToString(address[:4]) + `","port":19000}}`, `{"channel":"` + channel + `","local_adnl_key":"` + local + `"}`},
		{`{"version":1,"id":3,"op":"query","params":{"channel":"` + channel + `","body":"AQ==","timeout_ms":5000,"max_answer":8192}}`, `{` + binding + `,"body":"AQI="}`},
		{`{"version":1,"id":4,"op":"ping","params":{"channel":"` + channel + `","timeout_ms":5000}}`, `{` + binding + `}`},
		{`{"version":1,"id":5,"op":"reset","params":{"channel":"` + channel + `","timeout_ms":5000}}`, `{` + binding + `}`},
		{`{"version":1,"id":6,"op":"send","params":{"channel":"` + channel + `","body":"Ag==","timeout_ms":13000,"max_answer":256}}`, `{` + binding + `,"body":"Aw=="}`},
		{`{"version":1,"id":7,"op":"answer","params":{"incoming_id":91,"body":"AQ=="}}`, `{}`},
		{`{"version":1,"id":8,"op":"discard","params":{"incoming_id":92}}`, `{}`},
		{`{"version":1,"id":9,"op":"close","params":{"channel":"` + channel + `"}}`, `{}`},
	}
	a, b := net.Pipe()
	c := newClient(a)
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})
	done := make(chan error, 1)
	go func() {
		defer b.Close()
		err := func() error {
			for i, step := range steps {
				var prefix [4]byte
				if _, err := io.ReadFull(b, prefix[:]); err != nil {
					return err
				}
				if binary.BigEndian.Uint32(prefix[:]) != uint32(len(step.request)) {
					return fmt.Errorf("native request %d length differs", i+1)
				}
				raw := make([]byte, len(step.request))
				if _, err := io.ReadFull(b, raw); err != nil {
					return err
				}
				if !bytes.Equal(raw, []byte(step.request)) {
					return fmt.Errorf("native request %d bytes differ", i+1)
				}
				response := fmt.Sprintf(`{"version":1,"id":%d,"ok":true,"result":%s}`, i+1, step.result)
				if _, err := io.Copy(b, bytes.NewReader(framed(response))); err != nil {
					return err
				}
				if i == 5 {
					for j, transport := range []string{"adnl", "rldp2"} {
						event := fmt.Sprintf(`{"version":1,"event":"incoming","incoming_id":%d,"channel":"%s","transport":"%s",%s,"body":"AQ=="}`, 91+j, channel, transport, binding)
						if _, err := io.Copy(b, bytes.NewReader(framed(event))); err != nil {
							return err
						}
					}
				}
			}
			return nil
		}()
		done <- err
		if err == nil {
			<-release
		}
	}()
	info, err := c.Info(t.Context())
	if err != nil || !bytes.Equal(info.Local[:], bytes.Repeat([]byte{1}, 32)) || info.ShortID[0] != 3 || info.Port != 19000 || !info.IPv4Egress || info.AddressPolicy != "public" {
		t.Fatal("native info differs", info, err)
	}
	var key Key
	for i := range key {
		key[i] = 2
	}
	ch, err := c.Dial(t.Context(), Address{Peer: key, IPv4: [4]byte{address[0], address[1], address[2], address[3]}, Port: info.Port})
	if err != nil || ch[0] != 4 {
		t.Fatal("native dial differs", err)
	}
	want := Binding{Local: info.Local, Peer: key}
	reply, err := c.Query(t.Context(), ch, []byte{1}, 5*time.Second, 8192)
	if err != nil || reply.Binding != want || !bytes.Equal(reply.Body, []byte{1, 2}) {
		t.Fatal("native query differs", reply, err)
	}
	if binding, err := c.Ping(t.Context(), ch, 5*time.Second); err != nil || binding != want {
		t.Fatal("native ping differs", binding, err)
	}
	if binding, err := c.Reset(t.Context(), ch, 5*time.Second); err != nil || binding != want {
		t.Fatal("native reset differs", binding, err)
	}
	reply, err = c.Send(t.Context(), ch, []byte{2}, 13*time.Second, 256)
	if err != nil || reply.Binding != want || !bytes.Equal(reply.Body, []byte{3}) {
		t.Fatal("native send differs", reply, err)
	}
	for j, transport := range []string{"adnl", "rldp2"} {
		in, err := c.Receive(t.Context())
		if err != nil || in.ID != uint32(91+j) || in.Channel != ch || in.Transport != transport || in.Binding != want || !bytes.Equal(in.Body, []byte{1}) {
			t.Fatal("native incoming differs", in, err)
		}
	}
	if err := c.Answer(t.Context(), 91, []byte{1}); err != nil {
		t.Fatal(err)
	}
	if err := c.Discard(t.Context(), 92); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseChannel(t.Context(), ch); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

package adnlpath

import (
	"bytes"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenRequiresPrivateCustodySocket(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "transport.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	})
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		f, err := readFrame(conn)
		if err != nil {
			done <- err
			return
		}
		raw := `{"version":1,"id":` + jsonNumber(f.ID) + `,"ok":true,"result":{"adnl_id":"` + hex.EncodeToString(bytes.Repeat([]byte{1}, 32)) + `","ipv4_egress":true}}`
		_, err = io.Copy(conn, bytes.NewReader(framed(raw)))
		done <- err
	}()
	c, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Info(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	if c, err = Open(t.Context(), path); err == nil {
		if closeErr := c.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("shared socket accepted")
	}
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	if c, err = Open(t.Context(), path); err == nil {
		if closeErr := c.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("shared parent accepted")
	}
	if err = os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "alias.sock")
	if err = os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if c, err = Open(t.Context(), link); err == nil {
		if closeErr := c.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("symlink accepted")
	}
}

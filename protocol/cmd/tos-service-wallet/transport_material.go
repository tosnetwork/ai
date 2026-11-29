package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/tosnetwork/ai/protocol/internal/osguard"
)

type transportMaterialFile interface {
	io.Writer
	Chmod(os.FileMode) error
	Sync() error
	Close() error
}
type transportMaterialIO struct {
	create        func(string, int, os.FileMode) (transportMaterialFile, error)
	syncDirectory func(string) error
}

func materialIO() transportMaterialIO {
	return transportMaterialIO{create: func(path string, flags int, mode os.FileMode) (transportMaterialFile, error) {
		return os.OpenFile(path, flags, mode)
	}, syncDirectory: func(path string) (resultErr error) {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, f.Close()) }()
		return f.Sync()
	}}
}
func transportOutputDestination(path string) error {
	if !osguard.OwnerPrivateStorageSupported() || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("transport output requires an absolute clean path on a private-storage host")
	}
	parent := filepath.Dir(path)
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 || !osguard.CurrentUserOwns(info) {
		return errors.New("transport output parent must be an existing owner-private directory")
	}
	for ancestor := filepath.Dir(parent); ; ancestor = filepath.Dir(ancestor) {
		st, err := os.Lstat(ancestor)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm()&0o022 != 0 && st.Mode()&os.ModeSticky == 0 {
			return errors.New("transport output has an untrusted ancestor")
		}
		if ancestor == filepath.Dir(ancestor) {
			break
		}
	}
	if _, err = os.Lstat(path); err == nil {
		return errors.New("transport output already exists; never overwrite it")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
func writeTransportMaterial(path string, raw []byte, ops transportMaterialIO) (resultErr error) {
	if err := transportOutputDestination(path); err != nil {
		return err
	}
	f, err := ops.create(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	// A failed write leaves a private, never-overwritten diagnostic file.
	closed := false
	defer func() {
		if !closed {
			resultErr = errors.Join(resultErr, f.Close())
		}
	}()
	if err = f.Chmod(0o600); err != nil {
		return err
	}
	n, err := f.Write(raw)
	if err != nil {
		return err
	}
	if n != len(raw) {
		return io.ErrShortWrite
	}
	if err = f.Sync(); err != nil {
		return err
	}
	err = f.Close()
	closed = true
	if err != nil {
		return err
	}
	return ops.syncDirectory(filepath.Dir(path))
}
func transportKeygenCommand(args []string, out io.Writer) error {
	return transportKeygenWith(args, out, rand.Reader, materialIO())
}
func transportKeygenWith(args []string, out io.Writer, random io.Reader, ops transportMaterialIO) error {
	set := flag.NewFlagSet("transport-keygen", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	path := set.String("seed-out", "", "new absolute owner-private seed file")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 {
		return errors.New("transport-keygen takes no positional arguments")
	}
	if err := transportOutputDestination(*path); err != nil {
		return err
	}
	seed := make([]byte, ed25519.SeedSize)
	defer clear(seed)
	if _, err := io.ReadFull(random, seed); err != nil {
		return errors.New("transport entropy unavailable")
	}
	key := ed25519.NewKeyFromSeed(seed)
	defer clear(key)
	public := key.Public().(ed25519.PublicKey)
	if err := writeTransportMaterial(*path, seed, ops); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, hex.EncodeToString(public))
	return err
}
func transportPublicKey(value string) ([32]byte, error) {
	var key [32]byte
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != len(key) || value != hex.EncodeToString(raw) || bytes.Equal(raw, make([]byte, len(key))) {
		return key, errors.New("transport public key must be 64 lowercase hex digits of a nonzero key")
	}
	copy(key[:], raw)
	return key, nil
}

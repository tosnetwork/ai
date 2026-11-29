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
	"strings"

	"github.com/tosnetwork/ai/protocol/internal/osguard"
)

type transportMaterialFile interface {
	io.Writer
	Chmod(os.FileMode) error
	Sync() error
	Close() error
}
type transportDirectoryFile interface {
	Sync() error
	Close() error
}

// Both handles name the validated directory even if its pathname is replaced.
type transportMaterialParent struct {
	root      *os.Root
	directory transportDirectoryFile
}

func (p *transportMaterialParent) Close() error {
	return errors.Join(p.directory.Close(), p.root.Close())
}

type transportMaterialIO struct {
	openParent    func(string) (*transportMaterialParent, error)
	create        func(*transportMaterialParent, string, int, os.FileMode) (transportMaterialFile, error)
	syncDirectory func(*transportMaterialParent) error
}

func materialIO() transportMaterialIO {
	return transportMaterialIO{
		openParent: openTransportParent,
		create: func(parent *transportMaterialParent, name string, flags int, mode os.FileMode) (transportMaterialFile, error) {
			return parent.root.OpenFile(name, flags, mode)
		},
		syncDirectory: func(parent *transportMaterialParent) error { return parent.directory.Sync() },
	}
}
func trustedTransportAncestor(info os.FileInfo) bool {
	return info != nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 &&
		osguard.TrustedExecutableOwner(info) &&
		(info.Mode().Perm()&0o022 == 0 || info.Mode()&os.ModeSticky != 0)
}
func openTransportParent(path string) (result *transportMaterialParent, resultErr error) {
	if !osguard.OwnerPrivateStorageSupported() || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("transport output requires an absolute clean path on a private-storage host")
	}
	root, err := os.OpenRoot(string(filepath.Separator))
	if err != nil {
		return nil, err
	}
	defer func() {
		if result == nil {
			resultErr = errors.Join(resultErr, root.Close())
		}
	}()
	info, err := root.Stat(".")
	if err != nil || !trustedTransportAncestor(info) {
		return nil, errors.New("transport output has an untrusted root")
	}
	parent := filepath.Dir(path)
	for _, component := range strings.Split(strings.TrimPrefix(parent, string(filepath.Separator)), string(filepath.Separator)) {
		if component == "" {
			continue
		}
		before, err := root.Lstat(component)
		if err != nil || !trustedTransportAncestor(before) {
			return nil, errors.New("transport output has an untrusted ancestor")
		}
		child, err := root.OpenRoot(component)
		if err != nil {
			return nil, err
		}
		opened, statErr := child.Stat(".")
		if statErr != nil || !os.SameFile(before, opened) || !trustedTransportAncestor(opened) {
			return nil, errors.Join(errors.New("transport output ancestor changed while opening"), child.Close())
		}
		if err = root.Close(); err != nil {
			return nil, errors.Join(err, child.Close())
		}
		root = child
	}
	info, err = root.Stat(".")
	if err != nil || info.Mode().Perm()&0o077 != 0 || !osguard.CurrentUserOwns(info) {
		return nil, errors.New("transport output parent must be an existing owner-private directory")
	}
	directory, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	return &transportMaterialParent{root: root, directory: directory}, nil
}
func transportOutputDestination(path string) (resultErr error) {
	parent, err := openTransportParent(path)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, parent.Close()) }()
	if _, err = parent.root.Lstat(filepath.Base(path)); err == nil {
		return errors.New("transport output already exists; never overwrite it")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
func writeTransportMaterial(path string, raw []byte, ops transportMaterialIO) (resultErr error) {
	parent, err := ops.openParent(path)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, parent.Close()) }()
	f, err := ops.create(parent, filepath.Base(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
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
	return ops.syncDirectory(parent)
}
func transportKeygenCommand(args []string, out io.Writer) error {
	return transportKeygenWith(args, out, os.Stderr, rand.Reader, materialIO())
}
func transportKeygenWith(args []string, out, usage io.Writer, random io.Reader, ops transportMaterialIO) error {
	set := flag.NewFlagSet("transport-keygen", flag.ContinueOnError)
	set.SetOutput(usage)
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

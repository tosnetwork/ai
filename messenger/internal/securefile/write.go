package securefile

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/tosnetwork/ai/messenger/internal/osguard"
)

// CheckNew reports whether path can receive a new private file: it is
// absolute and clean, does not exist, and its parent is an existing,
// non-symlink directory owned by this user and closed to group and others.
func CheckNew(path string) error {
	_, err := checkNew(path)
	return err
}

func checkNew(path string) (os.FileInfo, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Base(path) == string(filepath.Separator) {
		return nil, errors.New("output path must be absolute and clean")
	}
	parent, err := os.Lstat(filepath.Dir(path))
	if err != nil || parent.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("output parent must be an existing directory owned by this user with no group or other access")
	}
	if err := privateParent(parent); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		return nil, errors.New("output already exists; it is never overwritten")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("inspect output path")
	}
	return parent, nil
}

func privateParent(info os.FileInfo) error {
	if info == nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 || !osguard.CurrentUserOwns(info) {
		return errors.New("output parent must be an existing directory owned by this user with no group or other access")
	}
	return nil
}

// sameParent checks that the directory opened for writing is the one that
// was inspected: a parent swapped between the check and the open is refused
// instead of receiving the file.
func sameParent(inspected, opened os.FileInfo) error {
	if err := privateParent(opened); err != nil {
		return err
	}
	if !os.SameFile(inspected, opened) {
		return errors.New("output parent changed while it was opened")
	}
	return nil
}

// WriteNew creates path with mode 0600 and writes raw to it durably. It never
// replaces an existing file, and a write that fails removes what it created.
func WriteNew(path string, raw []byte) (resultErr error) {
	if len(raw) == 0 {
		return errors.New("refusing to write an empty file")
	}
	inspected, err := checkNew(path)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return errors.New("open output parent")
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	opened, err := root.Stat(".")
	if err != nil {
		return errors.New("inspect opened output parent")
	}
	if err := sameParent(inspected, opened); err != nil {
		return err
	}
	name := filepath.Base(path)
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("create output (it must not exist)")
	}
	fail := func(err error) error {
		_ = file.Close()
		return errors.Join(err, root.Remove(name))
	}
	if err := file.Chmod(0o600); err != nil {
		return fail(errors.New("protect output"))
	}
	n, err := file.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fail(errors.New("write output"))
	}
	if err := file.Sync(); err != nil {
		return fail(errors.New("sync output"))
	}
	if err := file.Close(); err != nil {
		return errors.Join(errors.New("close output"), root.Remove(name))
	}
	directory, err := root.Open(".")
	if err != nil {
		return errors.New("open output parent for sync")
	}
	defer directory.Close()
	return directory.Sync()
}

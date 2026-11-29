package securefile

import (
	"os"
	"path/filepath"
	"testing"
)

func privateDir(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	return directory
}

func TestWriteNewCreatesAPrivateFileOnce(t *testing.T) {
	path := filepath.Join(privateDir(t), "out")
	if err := WriteNew(path, []byte("value")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info, err)
	}
	if err := WriteNew(path, []byte("other")); err == nil {
		t.Fatal("an existing file was replaced")
	}
	if raw, _ := os.ReadFile(path); string(raw) != "value" {
		t.Fatal("the existing file changed")
	}
}

func TestWriteNewRefusesUnsafeParents(t *testing.T) {
	shared := t.TempDir()
	if err := os.Chmod(shared, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := WriteNew(filepath.Join(shared, "out"), []byte("v")); err == nil {
		t.Fatal("a group-readable parent was accepted")
	}
	target := privateDir(t)
	link := filepath.Join(privateDir(t), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteNew(filepath.Join(link, "out"), []byte("v")); err == nil {
		t.Fatal("a symlinked parent was accepted")
	}
	if err := WriteNew("relative/out", []byte("v")); err == nil {
		t.Fatal("a relative path was accepted")
	}
}

// A parent replaced between the inspection and the open is refused: the
// opened directory must be the inspected one.
func TestSwappedParentIsRefused(t *testing.T) {
	first, second := privateDir(t), privateDir(t)
	inspected, err := os.Lstat(first)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := os.Stat(second)
	if err != nil {
		t.Fatal(err)
	}
	if err := sameParent(inspected, opened); err == nil {
		t.Fatal("a swapped parent was accepted")
	}
	if err := sameParent(inspected, inspected); err != nil {
		t.Fatalf("the inspected parent itself was refused: %v", err)
	}
	if err := os.Chmod(first, 0o755); err != nil {
		t.Fatal(err)
	}
	widened, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := sameParent(inspected, widened); err == nil {
		t.Fatal("a parent opened to others after inspection was accepted")
	}
}

package safepath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileKeepsModeAndLinks(t *testing.T) {
	dir := t.TempDir()
	// a new file, in a directory that does not exist yet
	p := filepath.Join(dir, "sub", "new.md")
	if err := WriteFile(p, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("new file: %v %v", info, err)
	}
	// an existing file keeps its permissions
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(p, []byte("two")); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
		t.Errorf("mode not kept: %v", info.Mode())
	}
	// a link is written through and stays a link
	link := filepath.Join(dir, "link.md")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(link, []byte("three")); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Lstat(link); info.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced by a file")
	}
	if data, _ := os.ReadFile(p); string(data) != "three" {
		t.Errorf("the target holds %q", data)
	}
	// nothing is left behind
	if left, _ := filepath.Glob(filepath.Join(dir, "sub", ".*.gtix-*")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

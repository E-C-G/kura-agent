//go:build !windows

package secdir

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSecureRefusesLink(t *testing.T) {
	dir := t.TempDir()
	if err := Secure(filepath.Join(dir, "edit"), ""); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "edit")); fi.Mode().Perm() != 0o700 {
		t.Errorf("droits %v", fi.Mode())
	}
	os.Symlink(t.TempDir(), filepath.Join(dir, "lien"))
	if err := Secure(filepath.Join(dir, "lien"), ""); !errors.Is(err, ErrNotDir) {
		t.Fatalf("lien : %v", err)
	}
}

//go:build !windows

package prepare

import (
	"os"
	"path/filepath"
	"testing"
)

// Le dossier des tests de restauration : créé en 0700, jamais un lien.
func TestEnsurePrivateDirRefusesLink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "verify")
	if err := EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("droits %v", fi.Mode().Perm())
	}
	link := filepath.Join(root, "lien")
	os.Symlink(t.TempDir(), link)
	if err := EnsurePrivateDir(link); err == nil {
		t.Fatal("lien accepté")
	}
}

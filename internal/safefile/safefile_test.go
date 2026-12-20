//go:build unix

package safefile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileNeverFollowsLinks(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	victim := filepath.Join(outside, "victime")
	os.WriteFile(victim, []byte("intact"), 0o644)
	// Lien à la place du fichier final et d'un temporaire au nom fixe d'autrefois.
	os.Symlink(victim, filepath.Join(dir, "config.known.yaml"))
	os.Symlink(victim, filepath.Join(dir, "config.known.yaml.tmp"))
	if err := WriteFile(filepath.Join(dir, "config.known.yaml"), []byte("nouveau"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "intact" {
		t.Fatalf("cible du lien écrite : %q", got)
	}
	fi, err := os.Lstat(filepath.Join(dir, "config.known.yaml"))
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o644 {
		t.Fatalf("%v %v", fi, err)
	}
	// Dossier remplacé par un lien vers l'extérieur : refusé.
	sub := filepath.Join(dir, "edit")
	os.Symlink(outside, sub)
	if err := WriteFile(filepath.Join(sub, "victime"), []byte("x"), 0o644); !errors.Is(err, ErrLink) {
		t.Fatalf("dossier lien : %v", err)
	}
	if err := WriteFile(filepath.Join(dir, "a", "b", "c.json"), []byte("x"), 0o600); err != nil {
		t.Fatalf("dossiers créés : %v", err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "intact" {
		t.Fatalf("%q", got)
	}
}

func TestOpenAppendRefusesLinks(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	victim := filepath.Join(outside, "victime")
	os.WriteFile(victim, []byte("intact"), 0o644)
	log := filepath.Join(dir, "config-changes.log")
	os.Symlink(victim, log)
	if err := AppendFile(log, []byte("ligne\n"), 0o644); err == nil {
		t.Fatal("lien suivi")
	}
	os.Remove(log)
	// Lien physique : refusé (plusieurs liens).
	inside := filepath.Join(dir, "autre")
	os.WriteFile(inside, []byte("intact"), 0o644)
	if err := os.Link(inside, log); err == nil {
		if err := AppendFile(log, []byte("ligne\n"), 0o644); !errors.Is(err, ErrNotOwned) {
			t.Fatalf("lien physique : %v", err)
		}
		os.Remove(log)
	}
	for range 2 {
		if err := AppendFile(log, []byte("ligne\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := os.ReadFile(log); string(got) != "ligne\nligne\n" {
		t.Fatalf("%q", got)
	}
	if got, _ := os.ReadFile(victim); string(got) != "intact" {
		t.Fatalf("%q", got)
	}
}

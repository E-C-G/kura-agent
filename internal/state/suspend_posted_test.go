package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSuspensionPosted(t *testing.T) {
	f := filepath.Join(t.TempDir(), "suspend.json")
	now := time.Now().Truncate(time.Second)
	s := Suspension{Until: now.Add(time.Hour), By: "admin", At: now}
	if err := WriteSuspension(f, s); err != nil {
		t.Fatal(err)
	}
	got, _ := ReadSuspension(f)
	if !Posted(f, got) {
		t.Fatal("suspension posée par la commande non reconnue")
	}
	// Écrit à côté du journal : pas posée par Kura.
	if err := os.WriteFile(f, []byte(`{"until":"`+now.Add(48*time.Hour).Format(time.RFC3339)+`","at":"`+now.Format(time.RFC3339)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _ = ReadSuspension(f)
	if Posted(f, got) {
		t.Fatal("suspend.json écrit à la main pris pour une suspension de Kura")
	}
	if Posted(filepath.Join(t.TempDir(), "suspend.json"), &s) {
		t.Fatal("sans journal : posée")
	}
}

//go:build windows

package vss

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/E-C-G/kura-agent/internal/awscli"
	"github.com/E-C-G/kura-agent/internal/awsinstall"
	"github.com/E-C-G/kura-agent/internal/fakes3"
	"github.com/E-C-G/kura-agent/pkg/config"
)

const filesNotToSnapshot = `SYSTEM\CurrentControlSet\Control\BackupRestore\FilesNotToSnapshot`

// TestVSSReal prend un vrai cliché (compte administrateur, KURA_TEST_VSS=1) : un
// fichier tenu ouvert en exclusif se relit dans le cliché avec son contenu d'avant,
// la CLI AWS synchronise depuis le chemin \\?\GLOBALROOT\… du cliché (question 1 de
// la fiche), et le cliché n'existe plus après sa libération. Il relève aussi le sort
// d'un fichier de FilesNotToSnapshot dans un cliché sans writers (question 6).
func TestVSSReal(t *testing.T) {
	if os.Getenv("KURA_TEST_VSS") != "1" {
		t.Skip("KURA_TEST_VSS=1 pour un vrai cliché (administrateur)")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "GESTION"), 0o755); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "GESTION", "base.db")
	if err := os.WriteFile(locked, []byte("avant le cliché"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lisez-moi.txt"), []byte("ordinaire"), 0o644); err != nil {
		t.Fatal(err)
	}
	excluded := filepath.Join(dir, "boite.ost")
	if err := os.WriteFile(excluded, []byte("ost"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fichier tenu ouvert sans partage, comme une base de gestion.
	name, _ := windows.UTF16PtrFromString(locked)
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if _, err := os.ReadFile(locked); err == nil {
		t.Fatal("le fichier devrait être illisible en direct")
	}

	// Fichier de FilesNotToSnapshot.
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, filesNotToSnapshot, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.SetStringsValue("KuraTestVSS", []string{excluded}); err != nil {
		t.Fatal(err)
	}
	defer func() { k.DeleteValue("KuraTestVSS"); k.Close() }()

	vol, err := VolumeOf(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("source %s : volume %s (%s)", dir, vol.Mount, vol.FileSystem)
	if st, err := ShadowStorage(vol.Mount); err != nil {
		t.Logf("espace des clichés illisible : %v", err)
	} else {
		t.Logf("espace des clichés : %+v", st)
	}
	if ws, err := Writers(time.Minute); err != nil {
		t.Logf("writers illisibles : %v", err)
	} else {
		for _, w := range ws {
			t.Logf("writer %q : %s %s", w.Name, w.State, w.Failure)
		}
	}

	t0 := time.Now()
	set, err := System().Create(context.Background(), []string{vol.Mount}, 2*time.Minute)
	if err != nil {
		t.Fatalf("création du cliché : %v", err)
	}
	t.Logf("cliché pris en %s", time.Since(t0).Round(time.Millisecond))
	released := false
	defer func() {
		if !released {
			set.Release()
		}
	}()
	snap, ok := set.Snapshot(vol.Mount)
	if !ok {
		t.Fatal("cliché du volume absent du jeu")
	}
	m, ok := MapSource(dir, snap)
	if !ok {
		t.Fatalf("source %s hors du cliché %+v", dir, snap)
	}
	t.Logf("lecture : %s", m.Read)

	// Le logiciel écrit après le cliché : le cliché garde le contenu d'avant.
	windows.SetFilePointer(h, 0, nil, windows.FILE_BEGIN)
	var n uint32
	if err := windows.WriteFile(h, []byte("après le cliché"), &n, nil); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(m.Read, "GESTION", "base.db"))
	if err != nil {
		t.Fatalf("lecture dans le cliché : %v", err)
	}
	if string(got) != "avant le cliché" {
		t.Errorf("contenu dans le cliché = %q", got)
	}
	if _, err := os.Stat(filepath.Join(m.Read, "boite.ost")); err == nil {
		t.Logf("QUESTION 6 : fichier de FilesNotToSnapshot PRÉSENT dans le cliché sans writers")
	} else {
		t.Logf("QUESTION 6 : fichier de FilesNotToSnapshot ABSENT du cliché sans writers (%v)", err)
	}
	if entries, err := os.ReadDir(m.Read); err != nil {
		t.Errorf("parcours du cliché : %v", err)
	} else {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Logf("racine du cliché de la source : %v", names)
	}

	// Question 1 : la CLI AWS lit-elle le chemin \\?\GLOBALROOT\… ?
	aws, err := awsinstall.Find()
	if err != nil {
		t.Fatalf("CLI AWS introuvable : %v", err)
	}
	s3 := fakes3.New("kura-ci")
	defer s3.Close()
	cmd := exec.Command(aws, "s3", "sync", m.Read, "s3://kura-ci/DATA", "--endpoint-url", s3.URL,
		"--no-progress", "--no-follow-symlinks", "--exclude", "boite.ost")
	cmd.Env = append(os.Environ(), awscli.Env(config.Profile{})...)
	cmd.Env = append(cmd.Env, "AWS_ACCESS_KEY_ID=AKIDTEST", "AWS_SECRET_ACCESS_KEY=secret",
		"AWS_DEFAULT_REGION=us-east-1", "AWS_EC2_METADATA_DISABLED=true")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	t.Logf("QUESTION 1 : aws s3 sync %s (err %v) :\n%s", m.Read, err, out.String())
	t.Logf("requêtes : %v ; clés : %v", s3.Requests(), s3.Keys())
	if b, ok := s3.Object("DATA/GESTION/base.db"); !ok || string(b) != "avant le cliché" {
		t.Errorf("QUESTION 1 : DATA/GESTION/base.db absent ou faux dans le bucket (%q, %v)", b, ok)
	}
	if strings.Contains(out.String(), "GLOBALROOT") {
		t.Logf("la sortie de aws cite le chemin du cliché : correspondance nécessaire")
	}

	if err := set.Release(); err != nil {
		t.Errorf("libération : %v", err)
	}
	released = true
	if _, err := os.Stat(m.Read); err == nil {
		t.Errorf("le cliché existe encore après sa libération")
	}
}

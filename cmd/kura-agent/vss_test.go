package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/platform"
	"github.com/E-C-G/kura-agent/internal/vss"
	"github.com/E-C-G/kura-agent/pkg/config"
)

const gib = 1 << 30

func vssConfig(enabled bool) *config.Config {
	off := false
	return &config.Config{
		VSS: &config.VSS{Enabled: enabled},
		Jobs: []config.Job{
			{ID: "data", Source: `E:\Data`},
			{ID: "compta", Source: `E:\Compta`},
			{ID: "usb", Source: `F:\Export`},
			{ID: "nas", Source: `\\nas\partage`},
			{ID: "direct", Source: `C:\Direct`, VSS: &off},
		},
	}
}

func fakeVSSDeps(max int64) vssDeps {
	return vssDeps{
		volumeOf: func(p string) (vss.Volume, error) {
			switch {
			case strings.HasPrefix(p, `E:`):
				return vss.Volume{Mount: `E:\`, FileSystem: "NTFS"}, nil
			case strings.HasPrefix(p, `F:`):
				return vss.Volume{Mount: `F:\`, FileSystem: "exFAT"}, nil
			case strings.HasPrefix(p, `\\`):
				return vss.Volume{Mount: p, Remote: true}, nil
			}
			return vss.Volume{Mount: `C:\`, FileSystem: "NTFS"}, nil
		},
		storage: func(string) (vss.Storage, error) { return vss.Storage{Configured: true, Max: max, Used: gib}, nil },
		usage:   func(string) (uint64, uint64, error) { return 100 * gib, 1000 * gib, nil },
	}
}

func TestStorageWarning(t *testing.T) {
	if w := storageWarning(`E:\`, vss.Storage{Configured: true, Max: 30 * gib}, 1000*gib); !strings.Contains(w, "sous 5 %") ||
		!strings.Contains(w, "/for=E: /on=E:") {
		t.Errorf("3 %% : %q", w)
	}
	for _, st := range []vss.Storage{
		{Configured: true, Max: 50 * gib}, // 5 % pile
		{Configured: true, Max: -1},       // sans limite
		{},                                // pas encore créé
	} {
		if w := storageWarning(`E:\`, st, 1000*gib); w != "" {
			t.Errorf("%+v : %q", st, w)
		}
	}
}

func TestCheckVSSVolumes(t *testing.T) {
	var out strings.Builder
	printf := func(f string, a ...any) { fmt.Fprintf(&out, f, a...) }
	checkVSSVolumes(vssConfig(true), fakeVSSDeps(30*gib), printf)
	got := out.String()
	for _, want := range []string{
		`ATTENTION vss (jobs data, compta) : volume E:\ : espace maximal des clichés`,
		`INFO   vss : F:\ (système de fichiers exFAT, jobs usb) : pas de cliché possible, lecture directe`,
		`INFO   vss : \\nas\partage (partage réseau, jobs nas)`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("attendu %q dans :\n%s", want, got)
		}
	}
	if strings.Contains(got, `C:\`) {
		t.Errorf("le job vss: false ne compte pas :\n%s", got)
	}
	if strings.Count(got, "ATTENTION") != 1 {
		t.Errorf("E: signalé une fois pour data et compta :\n%s", got)
	}

	out.Reset()
	checkVSSVolumes(vssConfig(false), fakeVSSDeps(30*gib), printf)
	if out.Len() != 0 {
		t.Errorf("vss.enabled faux : rien à signaler :\n%s", out.String())
	}
}

type testSnaps struct {
	err      error
	volumes  []string
	released bool
}

func (s *testSnaps) Create(_ context.Context, volumes []string, _ time.Duration) (vss.Set, error) {
	s.volumes = volumes
	return s, s.err
}
func (s *testSnaps) Snapshot(v string) (vss.Snapshot, bool) {
	return vss.Snapshot{Volume: v, Device: `\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy7`}, true
}
func (s *testSnaps) Release() error { s.released = true; return nil }

func TestVSSTest(t *testing.T) {
	writers := func(time.Duration) ([]vss.Writer, error) {
		return []vss.Writer{{Name: "SqlServerWriter", State: "stable"}, {Name: "Registry Writer", State: "échec au gel", Failure: "code 0x800423F4"}}, nil
	}
	snaps := &testSnaps{}
	var out strings.Builder
	code := vssTest(context.Background(), vssConfig(true), fakeVSSDeps(100*gib), snaps, writers, &out)
	if code != 0 || !snaps.released || len(snaps.volumes) != 1 {
		t.Fatalf("code %d, libéré %v, volumes %v :\n%s", code, snaps.released, snaps.volumes, out.String())
	}
	for _, want := range []string{"OK     jeu de clichés pris", `E:\ → \\?\GLOBALROOT`, "OK     jeu de clichés libéré",
		"Registry Writer", "échec au gel · code 0x800423F4", "10.0 % du volume"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("attendu %q :\n%s", want, out.String())
		}
	}

	out.Reset()
	if code := vssTest(context.Background(), vssConfig(true), fakeVSSDeps(30*gib), &testSnaps{}, writers, &out); code != 1 {
		t.Errorf("espace sous 5 %% : code %d attendu 1 :\n%s", code, out.String())
	}
	out.Reset()
	if code := vssTest(context.Background(), vssConfig(false), fakeVSSDeps(100*gib), &testSnaps{err: errors.New("accès refusé")}, writers, &out); code != 2 ||
		!strings.Contains(out.String(), "ÉCHEC  cliché de") || !strings.Contains(out.String(), "vss.enabled n'est pas vrai") {
		t.Errorf("cliché impossible : code %d :\n%s", code, out.String())
	}
}

// La section vss est propre à Windows : refusée ailleurs, avec le renvoi à EVO-26.
func TestVSSSectionRefusedOffWindows(t *testing.T) {
	cfg := vssConfig(true)
	err := configMissing(cfg, func(f platform.Feature) bool { return f != platform.Snapshots }, false)
	if err == nil || !strings.Contains(err.Error(), "vss : clichés VSS : propres à Windows") || !strings.Contains(err.Error(), "EVO-26") {
		t.Errorf("%v", err)
	}
	if err := configMissing(cfg, func(platform.Feature) bool { return true }, false); err != nil {
		t.Errorf("Windows : %v", err)
	}
}

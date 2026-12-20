package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/lock"
	"github.com/E-C-G/kura-agent/internal/restore"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/verify"
	"github.com/E-C-G/kura-agent/pkg/config"
)

type oneFileBucket struct{ gets int }

func (b *oneFileBucket) ListVersions(context.Context, string) ([]restore.Version, error) {
	h := md5.Sum([]byte("abc"))
	return []restore.Version{{Key: "srv/data/a.txt", VersionID: "v1", Size: 3, Latest: true,
		LastModified: time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC), ETag: `"` + hex.EncodeToString(h[:]) + `"`}}, nil
}

func (b *oneFileBucket) GetVersion(context.Context, string, string) (restore.Object, error) {
	b.gets++
	return restore.Object{Body: io.NopCloser(strings.NewReader("abc")), Size: 3}, nil
}

type countReporter struct{ finished int }

func (r *countReporter) Start(context.Context) error { return nil }
func (r *countReporter) Finish(context.Context, verify.Result) error {
	r.finished++
	return nil
}

func testVerifyDeps(t *testing.T, cfgYAML string) (verifyDeps, *oneFileBucket, *countReporter, string) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	os.WriteFile(cfgPath, []byte(cfgYAML), 0o644)
	b := &oneFileBucket{}
	rep := &countReporter{}
	now := time.Date(2026, 12, 14, 3, 12, 0, 0, time.UTC)
	return verifyDeps{
		checkAdmin: func() error { return nil },
		loadConfig: func(p string) (*config.Config, []byte, error) {
			data, err := os.ReadFile(p)
			if err != nil {
				return nil, nil, err
			}
			cfg, err := config.Parse(data, config.LoadOptions{})
			return cfg, data, err
		},
		lock:       func() (func(), error) { return func() {}, nil },
		bucket:     func(*config.Config) (verify.Bucket, error) { return b, nil },
		reporter:   func(*config.Config) (verify.Reporter, error) { return rep, nil },
		workDir:    filepath.Join(dir, "verify"),
		logsDir:    filepath.Join(dir, "logs"),
		resultFile: filepath.Join(dir, "verify.json"),
		histFile:   filepath.Join(dir, "verifications.jsonl"),
		statusFile: filepath.Join(dir, "status.json"),
		freeSpace:  func(string) (uint64, error) { return 100 << 30, nil },
		ensureDir:  func(d string) error { return os.MkdirAll(d, 0o700) },
		now:        func() time.Time { return now },
	}, b, rep, cfgPath
}

const verifyYAML = `version: 1
profile: {endpoint: https://s3.example.com, bucket: acme-srv01}
schedule: {type: daily, time: "22:30"}
jobs:
  - {id: data, source: /nulle/part, destination: srv/data}
verify: {every: 7d}
`

func TestRunVerifyCommand(t *testing.T) {
	d, b, rep, cfgPath := testVerifyDeps(t, verifyYAML)
	var out, errs bytes.Buffer
	if code := runVerify([]string{"--config", cfgPath}, &out, &errs, d); code != verify.ExitOK {
		t.Fatalf("code %d : %s %s", code, out.String(), errs.String())
	}
	if b.gets != 1 || rep.finished != 1 || !strings.Contains(out.String(), "Test de restauration verify-2026-12-14_0312 : ok") {
		t.Fatalf("%d lecture(s), %d bilan(s) :\n%s", b.gets, rep.finished, out.String())
	}
	out.Reset()
	if code := runVerify([]string{"--last"}, &out, &errs, d); code != 0 || !strings.Contains(out.String(), "ok (code 0)") {
		t.Fatalf("--last : %d %s", code, out.String())
	}
	// Sauvegarde en cours : refusé, rien n'est lu.
	d.lock = func() (func(), error) { return nil, lock.ErrBusy }
	if code := runVerify([]string{"--config", cfgPath}, &out, &errs, d); code != verify.ExitRefused || b.gets != 1 {
		t.Fatalf("pendant une sauvegarde : code %d", code)
	}
	// --plan : ni verrou, ni téléchargement, ni bilan.
	out.Reset()
	if code := runVerify([]string{"--config", cfgPath, "--plan"}, &out, &errs, d); code != 0 || b.gets != 1 || rep.finished != 1 {
		t.Fatalf("--plan : code %d, %d lecture(s)", code, b.gets)
	}
	if !strings.Contains(out.String(), "rien n'a été téléchargé") {
		t.Errorf("%s", out.String())
	}
	if code := runVerify([]string{"--config", cfgPath, "--job", "inconnu"}, &out, &errs, func() verifyDeps { d.lock = func() (func(), error) { return func() {}, nil }; return d }()); code != verify.ExitConfig {
		t.Errorf("job inconnu : code %d", code)
	}
}

// run lance le test après une sauvegarde planifiée réussie et complète, quand il est
// dû ; jamais après une erreur, une simulation ou --job ; son résultat ne change rien
// au code de run.
func TestVerifyAfterRun(t *testing.T) {
	d, b, rep, cfgPath := testVerifyDeps(t, verifyYAML)
	cfg, _, err := d.loadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []state.Status{{ExitCode: 2}, {ExitCode: 0, DryRun: true}, {ExitCode: 1, Partial: true}, {ExitCode: 5}} {
		if ran, _ := verifyAfterRun(context.Background(), cfgPath, cfg, &st, io.Discard, io.Discard, d); ran {
			t.Errorf("lancé après %+v", st)
		}
	}
	if ran, code := verifyAfterRun(context.Background(), cfgPath, cfg, &state.Status{ExitCode: 1}, io.Discard, io.Discard, d); !ran || code != 0 {
		t.Fatalf("test dû non lancé (%v, %d)", ran, code)
	}
	if b.gets != 1 || rep.finished != 1 {
		t.Fatalf("%d lecture(s), %d bilan(s)", b.gets, rep.finished)
	}
	// Le lendemain : pas dû.
	d.now = func() time.Time { return time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC) }
	if ran, _ := verifyAfterRun(context.Background(), cfgPath, cfg, &state.Status{}, io.Discard, io.Discard, d); ran {
		t.Error("lancé le lendemain")
	}
	// Une semaine plus tard : dû.
	d.now = func() time.Time { return time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC) }
	if ran, _ := verifyAfterRun(context.Background(), cfgPath, cfg, &state.Status{}, io.Discard, io.Discard, d); !ran {
		t.Error("non lancé une semaine plus tard")
	}
	// every: off : jamais planifié.
	cfg.Verify.Every = config.Every{Off: true, Raw: "off"}
	d.now = func() time.Time { return time.Date(2027, 2, 1, 2, 0, 0, 0, time.UTC) }
	if ran, _ := verifyAfterRun(context.Background(), cfgPath, cfg, &state.Status{}, io.Discard, io.Discard, d); ran {
		t.Error("lancé avec every: off")
	}
}

// Quarantaine illisible : verify refuse (code 3) sans rien lire du bucket, comme restore,
// et le bilan part en échec.
func TestVerifyRefusesUnreadableQuarantine(t *testing.T) {
	d, b, rep, cfgPath := testVerifyDeps(t, verifyYAML)
	d.quarantine = func() ([]state.QuarantineEntry, error) { return nil, errors.New("JSON invalide") }
	var out, errs bytes.Buffer
	if code := runVerify([]string{"--config", cfgPath}, &out, &errs, d); code != verify.ExitConfig {
		t.Fatalf("code %d : %s %s", code, out.String(), errs.String())
	}
	if b.gets != 0 || rep.finished != 1 {
		t.Errorf("%d lecture(s), %d bilan(s)", b.gets, rep.finished)
	}
}

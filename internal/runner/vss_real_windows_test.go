//go:build windows

package runner

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/E-C-G/kura-agent/internal/awsinstall"
	"github.com/E-C-G/kura-agent/internal/execx"
	"github.com/E-C-G/kura-agent/internal/fakes3"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// TestVSSRealRun : vraie exécution avec la section vss (administrateur, KURA_TEST_VSS=1),
// vraie CLI AWS vers un faux bucket local. Le fichier tenu ouvert en exclusif part avec
// le contenu d'avant le cliché ; le .ost inscrit dans FilesNotToSnapshot reste dans le
// cliché sans writers : un job avec delete: true ne le supprime pas du bucket ; le
// journal ne cite que les chemins d'origine ; le cliché n'existe plus après l'exécution.
func TestVSSRealRun(t *testing.T) {
	if os.Getenv("KURA_TEST_VSS") != "1" {
		t.Skip("KURA_TEST_VSS=1 pour un vrai cliché (administrateur)")
	}
	aws, err := awsinstall.Find()
	if err != nil {
		t.Fatalf("CLI AWS introuvable : %v", err)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	os.MkdirAll(filepath.Join(src, "GESTION"), 0o755)
	locked := filepath.Join(src, "GESTION", "base.db")
	os.WriteFile(locked, []byte("avant le cliché"), 0o644)
	os.WriteFile(filepath.Join(src, "lisez-moi.txt"), []byte("ordinaire"), 0o644)
	ost := filepath.Join(src, "alice.ost")
	os.WriteFile(ost, []byte("ost"), 0o644)

	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\BackupRestore\FilesNotToSnapshot`,
		registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	k.SetStringsValue("KuraTestVSSRun", []string{ost})
	defer func() { k.DeleteValue("KuraTestVSSRun"); k.Close() }()

	name, _ := windows.UTF16PtrFromString(locked)
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	s3 := fakes3.New("kura-ci")
	defer s3.Close()
	s3.Put("DATA/alice.ost", []byte("ost"))
	s3.Put("DATA/ancien.txt", []byte("supprimé de la source"))

	cfg := &config.Config{
		Version:  1,
		Profile:  config.Profile{Name: "ci", Endpoint: s3.URL, Region: "us-east-1", Bucket: "kura-ci"},
		Schedule: config.Schedule{Type: "daily", Time: "22:30"},
		VSS:      &config.VSS{Enabled: true},
		Jobs:     []config.Job{{ID: "data", Source: src, Destination: "DATA", Delete: true, Guard: &config.Guard{MinSourceFiles: 1, MaxDeleteRatio: 0.9}}},
	}
	cfg.ApplyDefaults()
	var device string
	st, err := Run(context.Background(), cfg, Options{}, Deps{
		Exec: execx.System{}, AWSCLI: aws,
		AWSEnv:      []string{"AWS_ACCESS_KEY_ID=AKIDTEST", "AWS_SECRET_ACCESS_KEY=secret", "AWS_EC2_METADATA_DISABLED=true"},
		StatusFile:  filepath.Join(dir, "status.json"),
		HistoryFile: filepath.Join(dir, "history.jsonl"),
		RunsDir:     filepath.Join(dir, "runs"),
		StagingDir:  filepath.Join(dir, "staging"),
		LockedFile:  filepath.Join(dir, "locked.json"),
		Sleep:       func(context.Context, time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "runs", st.RunID, "data.log"))
	runLog, _ := os.ReadFile(filepath.Join(dir, "runs", st.RunID, "run.log"))
	t.Logf("data.log :\n%s\nrun.log :\n%s", log, runLog)
	j := st.Jobs[0]
	if j.Result != state.ResultOK || j.Snapshot != state.SnapshotVSS {
		t.Fatalf("job : %+v", j)
	}
	if b, ok := s3.Object("DATA/GESTION/base.db"); !ok || string(b) != "avant le cliché" {
		t.Errorf("base.db dans le bucket : %q, %v", b, ok)
	}
	if _, ok := s3.Object("DATA/alice.ost"); !ok {
		t.Errorf("le .ost ne doit pas être supprimé du bucket : %v", s3.Keys())
	}
	if _, ok := s3.Object("DATA/ancien.txt"); ok {
		t.Errorf("delete: true doit retirer ce qui a quitté la source : %v", s3.Keys())
	}
	// Après la commande, la sortie de aws ne cite que la source d'origine.
	out := string(log)
	if i := strings.Index(out, "\n"); i >= 0 {
		for _, l := range strings.Split(out[i+1:], "\n") {
			if strings.Contains(l, "GLOBALROOT") && !strings.HasPrefix(l, "$ ") {
				t.Errorf("ligne non ramenée au chemin d'origine : %s", l)
			}
		}
	}
	if !strings.Contains(out, "upload: "+filepath.Join(src, "GESTION", "base.db")) {
		t.Errorf("le journal doit citer le chemin d'origine")
	}
	for _, l := range strings.Split(string(runLog), "\n") {
		i := strings.Index(l, "cliché=")
		if i < 0 || !strings.Contains(l, "GLOBALROOT") {
			continue
		}
		v := l[i+len("cliché="):]
		if q, err := strconv.QuotedPrefix(v); err == nil {
			device, _ = strconv.Unquote(q)
		} else {
			device = strings.Fields(v)[0]
		}
	}
	if device == "" {
		t.Fatal("chemin du cliché absent du journal")
	}
	if _, err := os.Stat(device); err == nil {
		t.Errorf("le cliché %s existe encore après l'exécution", device)
	}
}

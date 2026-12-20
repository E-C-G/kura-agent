package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

func simConfig(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "dev")
	staging := filepath.Join(dir, "staging")
	os.MkdirAll(src, 0o755)
	text := fmt.Sprintf(`version: 1
profile:
  name: poste
  endpoint: https://s3.eu-west-2.wasabisys.com
  bucket: poste-eric
schedule:
  type: daily
  time: "12:30"
tools:
  zip: "/usr/bin/zip"
prepare:
  - id: arch
    type: zip
    source: %q
jobs:
  - id: dev-d
    source: %q
    destination: D/Developpement
    delete: true
    exclude: ["*.tmp"]
  - id: arch
    source: "${STAGING:arch}"
    destination: Z
`, src, src)
	return text, src, staging
}

func fakeSim(staging string, output string, code int, got *[]string) simDeps {
	return simDeps{
		resolveAWS: func(string) (string, error) { return "/usr/bin/aws", nil },
		keysEnv:    func(*config.Config) ([]string, error) { return []string{"AWS_ACCESS_KEY_ID=x"}, nil },
		runAWS: func(_ context.Context, aws string, args, env []string, out io.Writer) (int, error) {
			*got = args
			io.WriteString(out, output)
			return code, nil
		},
		stagingDir: staging,
	}
}

func TestSimulateJob(t *testing.T) {
	text, src, staging := simConfig(t)
	var b strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "(dryrun) upload: %s/f%d to s3://poste-eric/D/Developpement/f%d\n", src, i, i)
	}
	b.WriteString("(dryrun) delete: s3://poste-eric/D/Developpement/vieux.txt\n")
	var args []string
	var out strings.Builder
	sum, err := simulateJob(fakeSim(staging, b.String(), 0, &args), []byte(text), "dev-d", &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sum, "Simulation de dev-d : 40 envoi(s), 1 suppression(s)") {
		t.Errorf("bilan : %s", sum)
	}
	a := strings.Join(args, " ")
	if !strings.Contains(a, "--dryrun") || !strings.Contains(a, "--delete") || !strings.Contains(a, "--exclude *.tmp") {
		t.Errorf("arguments : %s", a)
	}
	r := out.String()
	if !strings.Contains(r, "1 suppression(s) prévue(s)") || !strings.Contains(r, "vieux.txt") ||
		strings.Count(r, "upload:") != simShown || !strings.Contains(r, "… et 10 autre(s)") {
		t.Errorf("rapport :\n%s", r)
	}
}

func TestSimulateJobRefusals(t *testing.T) {
	text, src, staging := simConfig(t)
	var args []string
	d := fakeSim(staging, "", 0, &args)
	cases := map[string]struct {
		text, job, want string
	}{
		"préparation":    {text, "arch", "préparation"},
		"job absent":     {text, "nope", "introuvable"},
		"texte invalide": {text + "jobs: [\n", "dev-d", "invalide"},
	}
	for name, c := range cases {
		if _, err := simulateJob(d, []byte(c.text), c.job, io.Discard); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s : %v", name, err)
		}
	}
	// Source absente (disque démonté) : refus avant aws.
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}
	if _, err := simulateJob(d, []byte(text), "dev-d", io.Discard); err == nil || !strings.Contains(err.Error(), "introuvable") {
		t.Errorf("source absente : %v", err)
	}
	if args != nil {
		t.Errorf("aws lancé malgré un refus : %v", args)
	}
	os.MkdirAll(src, 0o755)
	fail := fakeSim(staging, "An error occurred (AccessDenied)\n", 255, &args)
	var out strings.Builder
	if _, err := simulateJob(fail, []byte(text), "dev-d", &out); err == nil || !strings.Contains(out.String(), "AccessDenied") {
		t.Errorf("échec d'aws : %v, rapport %q", err, out.String())
	}
}

func TestFailedFiles(t *testing.T) {
	text, src, _ := simConfig(t)
	status := filepath.Join(t.TempDir(), "status.json")
	when := time.Date(2026, 11, 30, 12, 37, 0, 0, time.UTC)
	st := state.Status{StartedAt: when, Jobs: []state.JobStatus{
		{ID: "dev-d", FailedFiles: []string{filepath.Join(src, "MOD1", "outils", "bin", "ericbatd.log")}, FailedTotal: 1},
		{ID: "ancien", FailedFiles: []string{"/x/y"}},
	}}
	if err := state.WriteAtomic(status, st); err != nil {
		t.Fatal(err)
	}
	got, at := failedFiles(status, []byte(text), runtime.GOOS == "windows")
	if !at.Equal(when) || len(got) != 2 {
		t.Fatalf("%+v %v", got, at)
	}
	if got[0].Job != "dev-d" || got[0].Pattern != "MOD1/outils/bin/ericbatd.log" || got[0].Problem != "" {
		t.Errorf("%+v", got[0])
	}
	if got[1].Pattern != "" || !strings.Contains(got[1].Problem, "absent") {
		t.Errorf("job disparu : %+v", got[1])
	}
	if got, _ := failedFiles(filepath.Join(t.TempDir(), "absent.json"), []byte(text), runtime.GOOS == "windows"); got != nil {
		t.Errorf("sans status.json : %+v", got)
	}
}

func TestConfigJobs(t *testing.T) {
	text, _, _ := simConfig(t)
	if got := strings.Join(configJobs([]byte(text)), ","); got != "dev-d,arch" {
		t.Errorf("%s", got)
	}
	if configJobs([]byte("jobs: [\n")) != nil {
		t.Error("texte illisible")
	}
}

// Comme run : un lien de la source est exclu de la simulation, et une source qui est
// elle-même un lien est refusée avant aws.
func TestSimulateJobExcludesLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("liens symboliques : droits d'administrateur sous Windows")
	}
	text, src, staging := simConfig(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(src, "secrets")); err != nil {
		t.Fatal(err)
	}
	var args []string
	var out strings.Builder
	if _, err := simulateJob(fakeSim(staging, "", 0, &args), []byte(text), "dev-d", &out); err != nil {
		t.Fatal(err)
	}
	a := strings.Join(args, " ")
	if !strings.Contains(a, "--exclude secrets/*") || !strings.Contains(out.String(), "non suivi(s), exclu(s) : secrets") {
		t.Errorf("lien non exclu : %s\n%s", a, out.String())
	}

	linked := filepath.Join(t.TempDir(), "dev")
	if err := os.Symlink(src, linked); err != nil {
		t.Fatal(err)
	}
	args = nil
	text2 := strings.ReplaceAll(text, fmt.Sprintf("%q", src), fmt.Sprintf("%q", linked))
	if _, err := simulateJob(fakeSim(staging, "", 0, &args), []byte(text2), "dev-d", io.Discard); err == nil || args != nil {
		t.Errorf("source en lien acceptée : %v, %v", err, args)
	}
}

// Un job avec include : la simulation passe les mêmes filtres que run.
func TestSimulateJobInclude(t *testing.T) {
	text, _, staging := simConfig(t)
	text = strings.Replace(text, `    exclude: ["*.tmp"]`, "    include: [\"*.docx\"]\n    exclude: [\"*.tmp\"]", 1)
	var args []string
	if _, err := simulateJob(fakeSim(staging, "", 0, &args), []byte(text), "dev-d", io.Discard); err != nil {
		t.Fatal(err)
	}
	if a := strings.Join(args, " "); !strings.Contains(a, "--exclude * --include *.docx --exclude *.tmp") {
		t.Errorf("filtres : %s", a)
	}
}

// La simulation ne lance pas une CLI AWS qu'un utilisateur peut modifier.
func TestSimulationRefusesUserWritableAWS(t *testing.T) {
	aws := filepath.Join(t.TempDir(), "aws")
	if err := os.WriteFile(aws, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := realSimDeps().resolveAWS(aws); err == nil || !strings.Contains(err.Error(), "refusée pour la simulation") {
		t.Fatalf("CLI modifiable acceptée : %v", err)
	}
}

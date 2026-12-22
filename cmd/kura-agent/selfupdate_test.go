package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/E-C-G/kura-agent/internal/selfupdate"
	"github.com/E-C-G/kura-agent/internal/state"
)

// fakeReleases sert la release v0.8.2 réelle et son attestation (données de
// internal/selfupdate/testdata).
func fakeReleases(t *testing.T) *selfupdate.Client {
	t.Helper()
	dir := filepath.Join("..", "..", "internal", "selfupdate", "testdata")
	rel, err := os.ReadFile(filepath.Join(dir, "release_v0.8.2.json"))
	if err != nil {
		t.Fatal(err)
	}
	att, err := os.ReadFile(filepath.Join(dir, "attestations_v0.8.2.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/attestations/") {
			_, _ = w.Write(att)
			return
		}
		_, _ = w.Write(rel)
	}))
	t.Cleanup(srv.Close)
	return &selfupdate.Client{API: srv.URL, HTTP: srv.Client()}
}

func withVersion(t *testing.T, v string) {
	t.Helper()
	old := version
	version = v
	t.Cleanup(func() { version = old })
}

func TestSelfUpdateCheck(t *testing.T) {
	c := fakeReleases(t)
	var out, errb bytes.Buffer

	withVersion(t, "0.8.1")
	if code := runSelfUpdate([]string{"--check"}, &out, &errb, c); code != exitUpdateNewer ||
		!strings.Contains(out.String(), "Mise à jour disponible") || !strings.Contains(out.String(), "attestation de release GitHub vérifiée") {
		t.Fatalf("code %d\n%s%s", code, out.String(), errb.String())
	}

	out.Reset()
	withVersion(t, "0.8.2")
	if code := runSelfUpdate([]string{"--check", "--json"}, &out, &errb, c); code != exitUpdateOK {
		t.Fatalf("à jour : code %d %s", code, errb.String())
	}
	var j selfUpdateOut
	if err := json.Unmarshal(out.Bytes(), &j); err != nil || j.Newer || !j.Verified || j.Latest != "0.8.2" || j.SHA256 == "" {
		t.Fatalf("JSON : %+v %v\n%s", j, err, out.String())
	}

	out.Reset()
	withVersion(t, "dev")
	if code := runSelfUpdate([]string{"--check"}, &out, &errb, c); code != exitUpdateOK || !strings.Contains(out.String(), "développement") {
		t.Fatalf("dev : code %d\n%s", code, out.String())
	}
}

func TestSelfUpdateCheckFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "panne", http.StatusBadGateway)
	}))
	defer srv.Close()
	withVersion(t, "0.8.1")
	var out, errb bytes.Buffer
	c := &selfupdate.Client{API: srv.URL, HTTP: srv.Client()}
	if code := runSelfUpdate([]string{"--check"}, &out, &errb, c); code != exitUpdateFailed || !strings.Contains(errb.String(), "502") {
		t.Fatalf("code %d %s", code, errb.String())
	}
}

func TestUpdateSettingsFromConfig(t *testing.T) {
	dir := t.TempDir()
	var errb bytes.Buffer
	if p, c := updateSettings(filepath.Join(dir, "absent.yaml"), &errb); p != "" || c != "stable" || errb.Len() != 0 {
		t.Fatalf("fichier absent : %q %q %s", p, c, errb.String())
	}
	cfg := filepath.Join(dir, "config.yaml")
	for _, k := range []struct{ line, channel, warn string }{
		{"", "stable", ""},
		{"  channel: beta\n", "beta", ""},
		{"  channel: nightly\n", "stable", "inconnu"},
	} {
		errb.Reset()
		// Le reste du fichier n'a pas à être valide.
		writeText(t, cfg, "version: 99\nupdate:\n  proxy: http://proxy.example.com:3128\n"+k.line)
		p, c := updateSettings(cfg, &errb)
		if p != "http://proxy.example.com:3128" || c != k.channel || !strings.Contains(errb.String(), k.warn) || (k.warn == "") != (errb.Len() == 0) {
			t.Errorf("%q : %q %q %s", k.line, p, c, errb.String())
		}
	}
}

// Canal du poste, --channel et préversion en attente, jusqu'à la sortie affichée.
func TestSelfUpdateCheckChannel(t *testing.T) {
	c := fakeReleases(t)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	writeText(t, cfg, "update:\n  channel: stable\n")
	var out, errb bytes.Buffer

	withVersion(t, "0.9.0-beta.2")
	if code := runSelfUpdate([]string{"--check", "--config", cfg}, &out, &errb, c); code != exitUpdateOK ||
		!strings.Contains(out.String(), "0.9.0-beta.2 installée, en attente de la prochaine stable") {
		t.Fatalf("en attente : %d\n%s%s", code, out.String(), errb.String())
	}
	out.Reset()
	if code := runSelfUpdate([]string{"--check", "--json", "--config", cfg}, &out, &errb, c); code != exitUpdateOK ||
		!strings.Contains(out.String(), `"waiting": true`) || strings.Contains(out.String(), "channel") {
		t.Fatalf("JSON stable : %d\n%s", code, out.String())
	}
	for _, args := range [][]string{{"--check", "--channel", "nightly"}, {"--rollback", "--channel", "beta"},
		{"--to-stable", "--check"}, {"--to-stable", "--channel", "beta"}, {"--to-stable", "--rollback"}, {"--to-stable", "--version", "v0.8.2"}} {
		if code := runSelfUpdate(args, &out, &errb, c); code != 2 {
			t.Errorf("%v : code %d", args, code)
		}
	}
	errb.Reset()
	if code := runSelfUpdate([]string{"--check", "--version", "v0.9.0-beta.1", "--config", cfg}, &out, &errb, c); code != exitUpdateFailed ||
		!strings.Contains(errb.String(), "hors du canal stable") {
		t.Fatalf("préversion visée en stable : %d %s", code, errb.String())
	}
}

func TestPrintUpdateStatusChannel(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KURA_DATA_DIR", dir)
	cfg := filepath.Join(dir, "canal.yaml")
	noted := selfupdate.Status{Channel: "beta", Available: &selfupdate.Available{Version: "0.31.0-beta.2"}}
	for _, k := range []struct{ version, channel, want string }{
		{"0.30.0", "beta", "0.30.0 ; version 0.31.0-beta.2 disponible (canal beta)"},
		{"0.30.0", "stable", "0.30.0\n"}, // beta notée oubliée
		{"0.31.0-beta.2", "beta", "0.31.0-beta.2 (canal beta)\n"},
		{"0.31.0-beta.2", "stable", "0.31.0-beta.2 installée, en attente de la prochaine stable"},
		{"0.31.0-alpha.1", "beta", "disponible (canal beta)"},
		{"0.32.0-alpha.1", "beta", "en attente de la prochaine version du canal beta"},
	} {
		if err := state.WriteAtomic(updateStatusFile(), noted); err != nil {
			t.Fatal(err)
		}
		writeText(t, cfg, "update:\n  channel: "+k.channel+"\n")
		withVersion(t, k.version)
		var out bytes.Buffer
		printUpdateStatus(&out, cfg)
		if !strings.Contains(out.String(), k.want) {
			t.Errorf("%s en %s : %s", k.version, k.channel, out.String())
		}
	}
}

package report

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/pkg/config"
)

func protectionEvent(alert bool) ProtectionEvent {
	until := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	ev := ProtectionEvent{Change: ChangeSuspended, Alert: alert, By: `SRV01\eric`, At: time.Unix(1_800_000_000, 0),
		Until: &until, SkippedRuns: 1, Summary: "planification suspendue jusqu'au 21/12/2026 08:00 par SRV01\\eric"}
	return ev
}

// healthchecks : /fail pour une alerte (le check passe en échec), /log sinon.
func TestProtectionHealthchecks(t *testing.T) {
	s := newServer(t, nil)
	r := &config.Report{Type: config.ReportHealthchecks, URL: s.URL + "/ping/abc"}
	ev := protectionEvent(true)
	ev.Reasons = []string{"job compta retiré", "exclusions ajoutées au job data (*.pst)"}
	if err := Protection(context.Background(), r, creds.Store{}, opts(s, ""), ev); err != nil {
		t.Fatal(err)
	}
	if err := Protection(context.Background(), r, creds.Store{}, opts(s, ""), protectionEvent(false)); err != nil {
		t.Fatal(err)
	}
	if len(s.hits) != 2 || s.hits[0].path != "/ping/abc/fail" || s.hits[1].path != "/ping/abc/log" {
		t.Fatalf("%+v", s.hits)
	}
	b := s.hits[0].body
	if !strings.HasPrefix(b, "kura-agent : planification suspendue") ||
		!strings.Contains(b, "protection affaiblie : job compta retiré ; exclusions ajoutées au job data (*.pst)") {
		t.Errorf("%s", b)
	}
	if strings.Contains(s.hits[1].body, "protection affaiblie") {
		t.Errorf("trace sans raison : %s", s.hits[1].body)
	}
}

// webhook : protection_changed, signé comme run_finished, sans file d'attente.
func TestProtectionWebhook(t *testing.T) {
	s := newServer(t, nil)
	store := creds.Store{Dir: t.TempDir()}
	store.Set("webhook", "jeton-42")
	pending := t.TempDir()
	r := &config.Report{Type: config.ReportWebhook, URL: s.URL + "/kura", Token: "credential:webhook", HMAC: true}
	if err := Protection(context.Background(), r, store, opts(s, pending), protectionEvent(true)); err != nil {
		t.Fatal(err)
	}
	h := s.hits[0]
	if want := "sha256=" + Sign("jeton-42", h.header.Get("X-Kura-Timestamp"), []byte(h.body)); h.header.Get("X-Kura-Signature") != want {
		t.Error("signature")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(h.body), &m); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{"event": "protection_changed", "schema": 1.0, "host": "SRV01", "bucket": "acme-srv01",
		"change": "suspended", "alert": true, "by": `SRV01\eric`, "skipped_runs": 1.0, "agent_version": "1.2.3"} {
		if m[k] != want {
			t.Errorf("%s = %v, attendu %v", k, m[k], want)
		}
	}
	if rs, ok := m["reasons"].([]any); !ok || len(rs) != 0 {
		t.Errorf("reasons : %v", m["reasons"])
	}
	for _, k := range []string{"until", "at", "sent_at", "summary"} {
		if _, ok := m[k]; !ok {
			t.Errorf("%s absent", k)
		}
	}

	down := newServer(t, func(int) int { return 503 })
	if err := Protection(context.Background(), &config.Report{Type: config.ReportWebhook, URL: down.URL}, creds.Store{}, opts(down, pending), protectionEvent(true)); err == nil {
		t.Fatal("erreur attendue")
	}
	if files := (&webhook{opt: Options{PendingDir: pending}}).pendingFiles(); len(files) != 0 {
		t.Fatalf("mis en attente : %v", files)
	}
	if err := Protection(context.Background(), nil, creds.Store{}, opts(s, ""), protectionEvent(true)); err != nil {
		t.Fatal("sans destination :", err)
	}
}

// Le message protection_changed a exactement les champs (et les types) de l'exemple
// du README (modification de la configuration).
func TestProtectionMatchesReadme(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	for _, m := range regexp.MustCompile("(?s)```json\r?\n(.*?)```").FindAllSubmatch(data, -1) {
		if bytes.Contains(m[1], []byte(`"protection_changed"`)) {
			if err := json.Unmarshal(m[1], &want); err != nil {
				t.Fatalf("exemple du README illisible : %v", err)
			}
		}
	}
	if want == nil {
		t.Fatal("exemple protection_changed absent du README")
	}
	s := newServer(t, nil)
	ev := ProtectionEvent{Change: ChangeConfig, Alert: true, By: `SRV01\admin`, At: time.Unix(1_800_000_000, 0),
		Reasons: []string{"job compta retiré"}, Summary: "configuration modifiée"}
	if err := Protection(context.Background(), &config.Report{Type: config.ReportWebhook, URL: s.URL}, creds.Store{}, opts(s, ""), ev); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(s.hits[0].body), &got); err != nil {
		t.Fatal(err)
	}
	ws, gs := map[string]string{}, map[string]string{}
	shape("", want, ws)
	shape("", got, gs)
	for k, typ := range ws {
		if gs[k] != typ {
			t.Errorf("README %s (%s), envoyé %q", k, typ, gs[k])
		}
	}
	for k := range gs {
		if _, ok := ws[k]; !ok {
			t.Errorf("envoyé mais absent du README : %s", k)
		}
	}
}

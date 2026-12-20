package report

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Check dédié : /start, puis succès ou /fail, sur le même rid.
func TestVerifyDedicatedCheck(t *testing.T) {
	for _, ok := range []bool{true, false} {
		s := newServer(t, nil)
		v, err := NewVerify(&config.Report{Type: config.ReportHealthchecks, URL: s.URL + "/ping/test"},
			&config.Report{Type: config.ReportHealthchecks, URL: s.URL + "/ping/sauvegarde"}, creds.Store{}, opts(s, ""))
		if err != nil || !v.Dedicated() {
			t.Fatal(err)
		}
		v.Start(context.Background())
		v.Finish(context.Background(), ok, "Test de restauration : ok", map[string]any{"run_id": "x"})
		want := "/ping/test/fail"
		if ok {
			want = "/ping/test"
		}
		if len(s.hits) != 2 || s.hits[0].path != "/ping/test/start" || s.hits[1].path != want || s.hits[0].rid != s.hits[1].rid {
			t.Fatalf("appels : %+v", s.hits)
		}
	}
}

// Sans verify.report : un seul /log sur le check de la sauvegarde, qui ne change pas
// son état.
func TestVerifyFallbackLog(t *testing.T) {
	s := newServer(t, nil)
	v, _ := NewVerify(nil, &config.Report{Type: config.ReportHealthchecks, URL: s.URL + "/ping/sauvegarde"}, creds.Store{}, opts(s, ""))
	v.Start(context.Background())
	v.Finish(context.Background(), false, "échec", nil)
	if len(s.hits) != 1 || s.hits[0].path != "/ping/sauvegarde/log" {
		t.Fatalf("appels : %+v", s.hits)
	}
	if v, err := NewVerify(nil, nil, creds.Store{}, opts(s, "")); v != nil || err != nil {
		t.Fatalf("sans destination : %v %v", v, err)
	}
}

func TestVerifyFinishedWebhook(t *testing.T) {
	s := newServer(t, nil)
	store := creds.Store{Dir: t.TempDir()}
	store.Set("webhook", "jeton-42")
	v, err := NewVerify(nil, &config.Report{Type: config.ReportWebhook, URL: s.URL + "/kura", Token: "credential:webhook", HMAC: true},
		store, opts(s, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	v.Start(context.Background())
	body := map[string]any{"run_id": "verify-2026-12-14_0312", "result": "ok", "exit_code": 0, "event": "ignoré"}
	if err := v.Finish(context.Background(), true, "texte", body); err != nil {
		t.Fatal(err)
	}
	if len(s.hits) != 1 {
		t.Fatalf("appels : %+v", s.hits)
	}
	h := s.hits[0]
	if want := "sha256=" + Sign("jeton-42", h.header.Get("X-Kura-Timestamp"), []byte(h.body)); h.header.Get("X-Kura-Signature") != want {
		t.Error("signature")
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(h.body), &p); err != nil {
		t.Fatal(err)
	}
	if p["event"] != "verify_finished" || p["schema"] != float64(1) || p["host"] != "SRV01" || p["run_id"] != "verify-2026-12-14_0312" ||
		p["agent_version"] != "1.2.3" || p["sent_at"] == nil {
		t.Fatalf("%s", h.body)
	}
	if !strings.HasPrefix(h.body, `{"event":"verify_finished","schema":1,`) {
		t.Errorf("ordre : %s", h.body)
	}
}

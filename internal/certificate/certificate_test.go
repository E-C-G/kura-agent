package certificate

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/verify"
	"github.com/E-C-G/kura-agent/pkg/config"
	"github.com/E-C-G/kura-agent/pkg/pack"
	"github.com/E-C-G/kura-agent/pkg/pra"
)

// Heures locales : la planification (22:30) se lit dans le fuseau du poste.
var testAt = time.Date(2026, 12, 14, 3, 12, 0, 0, time.Local)

func testConfig() *config.Config {
	return &config.Config{
		Profile:  config.Profile{Name: "acme-srv01", Bucket: "acme-srv01"},
		Schedule: config.Schedule{Type: "daily", Time: "22:30"},
		Jobs: []config.Job{
			{ID: "data", Name: "Données", Source: "/srv/data", Destination: "srv01/data"},
			{ID: "db", Source: "/var/lib/kura/staging/pg", Destination: "srv01/db", Prepare: "pg"},
			{ID: "photos", Source: "/srv/photos", Destination: "srv01/photos"},
		},
	}
}

func testResult() verify.Result {
	ls := testAt.Add(-4*time.Hour - 40*time.Minute)
	return verify.Result{RunID: "verify-2026-12-14_0312", Result: verify.ResultOK, StartedAt: testAt,
		EndedAt: testAt.Add(250 * time.Second), DurationS: 250, Phases: verify.Phases{DownloadS: 200},
		Bytes: 2_000_000_000, Files: 22, ThroughputBps: 10_000_000, LastSuccess: &ls, LastSuccessAgeS: testAt.Sub(ls).Seconds(),
		Jobs: []verify.JobResult{
			{ID: "data", Result: verify.ResultOK, Files: 21, Bytes: 1_000_000_000, Sampled: 21, TotalFiles: 48210, TotalBytes: 96_000_000_000, ETagOK: 21, SourceOK: 9},
			{ID: "db", Result: verify.ResultOK, Files: 1, Bytes: 1_000_000_000, Sampled: 1, TotalFiles: 1, TotalBytes: 1_000_000_000, ETagOK: 1, Prepare: "pg",
				Checks: []verify.Check{{Type: "pg_dump", Result: verify.CheckFailed, Files: 1, Message: "copie illisible : /var/lib/kura/verify/verify-x/db/paie.dump"}}},
		},
		Prepares: []verify.PrepareResult{{ID: "pg", Type: "db_export", Engine: "postgresql", Result: verify.ResultOK, Check: "pg_restore_list", Files: 1,
			Message: "/var/lib/kura/verify/verify-x/db/paie.dump"}},
		Tools: map[string]string{"agent": "0.27.0", "aws_cli": "2.27.3", "pg_dump": "16.4"}, ConfigSHA256: "abc",
	}
}

// runs : une sauvegarde par jour à 22:30 pendant days jours avant le test ; absent les
// jours de missing, en erreur les jours de failed (comptés depuis le test).
func runs(days int, missing, failed map[int]bool) []state.Status {
	var out []state.Status
	var last *time.Time
	for d := days; d >= 1; d-- {
		start := time.Date(2026, 12, 14, 22, 30, 0, 0, time.Local).AddDate(0, 0, -d)
		if missing[d] {
			continue
		}
		end := start.Add(10 * time.Minute)
		st := state.Status{State: "idle", RunID: start.Format("2006-01-02_1504"), StartedAt: start, EndedAt: &end,
			Result: state.ResultOK, Jobs: []state.JobStatus{{ID: "data"}, {ID: "db"}, {ID: "photos"}}}
		if failed[d] {
			st.Result, st.ExitCode = state.ResultError, 2
		} else {
			e := end
			last = &e
		}
		st.LastSuccess = last
		out = append(out, st)
	}
	return out
}

func TestBuildRPO(t *testing.T) {
	// Trou de 3 jours (aucune exécution) et un échec.
	in := Inputs{Result: testResult(), Config: testConfig(), Host: "SRV01", IssuedAt: testAt.Add(5 * time.Minute),
		Runs: runs(40, map[int]bool{10: true, 11: true, 12: true}, map[int]bool{20: true})}
	p := Build(in)
	if p.RPO.MaxGapS == nil || math.Abs(*p.RPO.MaxGapS-4*86400) > 1 {
		t.Fatalf("plus grand écart : %v", p.RPO.MaxGapS)
	}
	if p.RPO.Planned == nil || p.RPO.SuccessRate == nil || p.RPO.Executed != 27 || p.RPO.Succeeded != 26 {
		t.Fatalf("taux : %+v", p.RPO)
	}
	if want := float64(26) / float64(*p.RPO.Planned); math.Abs(*p.RPO.SuccessRate-want) > 1e-9 {
		t.Fatalf("taux %v, attendu %v", *p.RPO.SuccessRate, want)
	}
	if !p.RPO.WindowFrom.Equal(testAt.Add(-RPOWindow)) || p.RPO.LastSuccess == nil {
		t.Fatalf("période %v, dernière réussite %v", p.RPO.WindowFrom, p.RPO.LastSuccess)
	}

	// Poste récent : 10 jours d'historique, période raccourcie.
	in.Runs = runs(10, nil, nil)
	p = Build(in)
	if p.RPO.Executed != 10 || p.RPO.WindowFrom.Before(testAt.AddDate(0, 0, -12)) {
		t.Fatalf("poste récent : %+v", p.RPO)
	}
	if *p.RPO.SuccessRate != 1 || math.Abs(*p.RPO.MaxGapS-86400) > 1 {
		t.Fatalf("poste récent : taux %v, écart %v", *p.RPO.SuccessRate, *p.RPO.MaxGapS)
	}

	// Sans historique : ni écart ni taux, jamais inventés.
	in.Runs = nil
	p = Build(in)
	if p.RPO.MaxGapS != nil || p.RPO.SuccessRate != nil {
		t.Fatalf("sans historique : %+v", p.RPO)
	}
}

func TestBuildScopeAndRTO(t *testing.T) {
	p := Build(Inputs{Result: testResult(), Config: testConfig(), Host: "SRV01.acme.local", IssuedAt: testAt})
	if p.Number != "srv01-acme-local-"+testAt.Local().Format("20060102-1504") || p.Bucket != "acme-srv01" || p.Profile != "acme-srv01" {
		t.Fatalf("identité : %s %s", p.Number, p.Bucket)
	}
	if len(p.Scope.Jobs) != 2 || p.Scope.Jobs[0].Source != "/srv/data" || p.Scope.Jobs[1].Source != "préparation pg" {
		t.Fatalf("périmètre : %+v", p.Scope.Jobs)
	}
	if len(p.Scope.Excluded) != 1 || p.Scope.Excluded[0].ID != "photos" {
		t.Fatalf("exclus : %+v", p.Scope.Excluded)
	}
	if p.RTO.TotalBytes != 97_000_000_000 || p.RTO.EstimatedFullS != 9700 || p.RTO.DurationS != 250 {
		t.Fatalf("RTO : %+v", p.RTO)
	}
	if p.Versions.Agent != "0.27.0" || p.Versions.AWSCLI != "2.27.3" || p.Versions.Tools["pg_dump"] != "16.4" {
		t.Fatalf("versions : %+v", p.Versions)
	}
	txt := Text(p, "", "")
	if !strings.Contains(txt, "Durée mesurée sur un échantillon de 2,0 Go ; restauration complète (97,0 Go) estimée à 2 h 41 min au même débit.") {
		t.Fatalf("texte :\n%s", txt)
	}
}

// Le certificat ne contient aucun chemin de fichier restauré, aucun nom de fichier,
// aucun secret.
func TestPayloadHasNoRestoredPathsOrSecrets(t *testing.T) {
	cfg := testConfig()
	cfg.Profile.AWSCredentials = "credential:wasabi"
	p := Build(Inputs{Result: testResult(), Config: cfg, Host: "SRV01", IssuedAt: testAt, Runs: runs(5, nil, nil)})
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	data, err := pra.Sign(p, priv)
	if err != nil {
		t.Fatal(err)
	}
	_, got, _ := pra.Parse(data)
	js, _ := json.Marshal(got)
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				for _, bad := range []string{"/var/lib/kura/verify", "paie", "staging", "wasabi", "credential:", "message_detail"} {
					if strings.Contains(k, bad) {
						t.Errorf("clé %q", k)
					}
				}
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case string:
			for _, bad := range []string{"/var/lib/kura/verify", "paie", "staging", "wasabi", "credential:"} {
				if strings.Contains(x, bad) {
					t.Errorf("%q dans le certificat", x)
				}
			}
		}
	}
	var v any
	json.Unmarshal(js, &v)
	walk(v)
	if strings.Contains(string(data), base64Seed(priv)) {
		t.Fatal("clé privée dans le certificat")
	}
}

func base64Seed(k ed25519.PrivateKey) string {
	b, _ := json.Marshal(k.Seed())
	return strings.Trim(string(b), `"`)
}

func TestStoreIssueListPrune(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "certificates")
	s := Store{Dir: dir}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	for i := 0; i < Keep+3; i++ {
		r := testResult()
		r.StartedAt = testAt.Add(time.Duration(i) * 24 * time.Hour)
		r.RunID = fmt.Sprintf("verify-%d", i)
		ref, err := s.Issue(Build(Inputs{Result: r, Config: testConfig(), Host: "SRV01", IssuedAt: r.StartedAt}), priv)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pra.Verify(ref.Signed, pub); err != nil || ref.Key != pra.Fingerprint(pub) {
			t.Fatalf("certificat %d : %v", i, err)
		}
		fi, err := os.Stat(filepath.Join(dir, ref.File))
		if err != nil || (fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
			t.Fatalf("fichier %s : %v %v", ref.File, err, fi.Mode())
		}
	}
	list, err := s.List()
	if err != nil || len(list) != Keep {
		t.Fatalf("%d certificat(s) gardé(s), %v", len(list), err)
	}
	if list[0].Payload.RunID != fmt.Sprintf("verify-%d", Keep+2) || list[Keep-1].Payload.RunID != "verify-3" {
		t.Fatalf("ordre : %s … %s", list[0].Payload.RunID, list[Keep-1].Payload.RunID)
	}
	e, _ := s.ForRun("verify-10")
	if e == nil || e.Digest == "" {
		t.Fatal("ForRun")
	}
	// Même numéro (deux tests la même minute) : jamais d'écrasement.
	r := testResult()
	r.StartedAt = testAt.Add(time.Duration(Keep+2) * 24 * time.Hour)
	ref, err := s.Issue(Build(Inputs{Result: r, Config: testConfig(), Host: "SRV01", IssuedAt: r.StartedAt}), priv)
	if err != nil || !strings.HasSuffix(ref.File, "-2"+pra.Ext) {
		t.Fatalf("doublon : %v %+v", err, ref)
	}
}

func TestLoadKey(t *testing.T) {
	s := creds.Store{Dir: t.TempDir()}
	if _, err := LoadKey(s.Resolve); !errors.Is(err, ErrNoKey) {
		t.Fatalf("clé absente : %v", err)
	}
	cr, pub, _ := pack.NewSigningCredential()
	s.Set(cr.Name, cr.Value)
	k, err := LoadKey(s.Resolve)
	if err != nil || !k.Public().(ed25519.PublicKey).Equal(pub) {
		t.Fatalf("clé : %v", err)
	}
	s.Set(cr.Name, "abîmée")
	if _, err := LoadKey(s.Resolve); err == nil || strings.Contains(err.Error(), "abîmée") {
		t.Fatalf("clé illisible : %v", err)
	}
}

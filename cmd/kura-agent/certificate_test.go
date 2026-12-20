package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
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

// lastReporter garde le dernier résultat envoyé au bilan.
type lastReporter struct{ last verify.Result }

func (r *lastReporter) Start(context.Context) error { return nil }
func (r *lastReporter) Finish(_ context.Context, res verify.Result) error {
	r.last = res
	return nil
}

// certDeps : verify de test avec un coffre (clé de signature si withKey), dossier des
// certificats et historique.
func certDeps(t *testing.T, withKey bool) (verifyDeps, *lastReporter, string, ed25519.PublicKey, string) {
	d, _, _, cfgPath := testVerifyDeps(t, verifyYAML)
	dir := filepath.Dir(cfgPath)
	store := creds.Store{Dir: filepath.Join(dir, "credentials")}
	var pub ed25519.PublicKey
	var seed string
	if withKey {
		cr, p, _ := pack.NewSigningCredential()
		store.Set(cr.Name, cr.Value)
		pub, seed = p, cr.Value
	}
	rep := &lastReporter{}
	d.reporter = func(*config.Config) (verify.Reporter, error) { return rep, nil }
	d.secret = store.Resolve
	d.certDir = filepath.Join(dir, "certificates")
	d.historyFile = filepath.Join(dir, "history.jsonl")
	d.suspendFile = filepath.Join(dir, "suspend.json")
	d.host = func() string { return "SRV01" }
	d.machine = func() *state.Machine { return &state.Machine{OS: "linux", OSName: "Debian 12", Arch: "amd64"} }
	ls := time.Date(2026, 12, 13, 22, 40, 0, 0, time.UTC)
	st := state.Status{RunID: "2026-12-13_2230", StartedAt: ls.Add(-10 * time.Minute), EndedAt: &ls, LastSuccess: &ls,
		Result: state.ResultOK, Jobs: []state.JobStatus{{ID: "data"}}}
	state.WriteAtomic(d.statusFile, st)
	state.AppendCapped(d.historyFile, st, 100)
	return d, rep, cfgPath, pub, seed
}

func TestVerifyCertificate(t *testing.T) {
	d, rep, cfgPath, pub, seed := certDeps(t, true)
	var out, errs bytes.Buffer
	if code := runVerify([]string{"--config", cfgPath, "--certificate"}, &out, &errs, d); code != verify.ExitOK {
		t.Fatalf("code %d : %s %s", code, out.String(), errs.String())
	}
	res, _ := verify.ReadLast(d.resultFile)
	if res.Certificate == nil || res.Certificate.Signed != nil {
		t.Fatalf("verify.json : %+v", res.Certificate)
	}
	// Le bilan (webhook) porte le certificat entier ; healthchecks, son numéro.
	if rep.last.Certificate == nil || len(rep.last.Certificate.Signed) == 0 {
		t.Fatal("certificat absent du bilan")
	}
	if txt := verify.Text(rep.last, "", 0); !strings.Contains(txt, "Certificat de PRA srv01-") {
		t.Fatalf("texte du bilan :\n%s", txt)
	}
	data, err := os.ReadFile(filepath.Join(d.certDir, res.Certificate.File))
	if err != nil {
		t.Fatal(err)
	}
	// La signature se vérifie avec la clé publique que donne certificate --public-key.
	out.Reset()
	if code := runCertificate([]string{"--public-key", "--json"}, &out, &errs, d); code != 0 {
		t.Fatalf("--public-key : %d %s", code, errs.String())
	}
	var pk struct{ PublicKey, Fingerprint string }
	json.Unmarshal(bytes.ReplaceAll(out.Bytes(), []byte("public_key"), []byte("publickey")), &pk)
	k, err := pra.ParsePublicKey(pk.PublicKey)
	if err != nil || !k.Equal(pub) || pk.Fingerprint != res.Certificate.Key {
		t.Fatalf("clé publique %q : %v", out.String(), err)
	}
	p, err := pra.Verify(data, k)
	if err != nil {
		t.Fatal(err)
	}
	if p.RunID != res.RunID || p.Host != "SRV01" || p.Bucket != "acme-srv01" || p.RPO.LastSuccess == nil || p.System.Name != "Debian 12" {
		t.Fatalf("contenu : %+v", p)
	}
	// --verify : avec la clé donnée (sans droits ni coffre), puis avec celle du poste.
	out.Reset()
	d2 := d
	d2.checkAdmin = func() error { return os.ErrPermission }
	if code := runCertificate([]string{"--verify", filepath.Join(d.certDir, res.Certificate.File), "--key", pk.PublicKey}, &out, &errs, d2); code != 0 ||
		!strings.Contains(out.String(), "Signature valide") {
		t.Fatalf("--verify --key : %d %s %s", code, out.String(), errs.String())
	}
	altered := filepath.Join(filepath.Dir(cfgPath), "altéré"+pra.Ext)
	var env pra.Envelope
	json.Unmarshal(data, &env)
	env.Payload[10] ^= 1
	b, _ := json.Marshal(env)
	os.WriteFile(altered, b, 0o600)
	if code := runCertificate([]string{"--verify", altered}, &out, &errs, d); code != exitCertInvalid {
		t.Fatalf("certificat altéré : code %d", code)
	}
	// --list et --last : le certificat du dernier test, sans en refaire un.
	out.Reset()
	if code := runCertificate([]string{"--list"}, &out, &errs, d); code != 0 || !strings.Contains(out.String(), p.Number) {
		t.Fatalf("--list : %d %s", code, out.String())
	}
	out.Reset()
	if code := runCertificate([]string{"--last"}, &out, &errs, d); code != 0 || !strings.Contains(out.String(), p.Number) {
		t.Fatalf("--last : %d %s %s", code, out.String(), errs.String())
	}
	if list, _ := certStore(d).List(); len(list) != 1 {
		t.Fatalf("%d certificat(s)", len(list))
	}
	// La clé privée n'apparaît nulle part : sortie, journal du test, verify.json, bilan.
	logs, _ := os.ReadFile(filepath.Join(d.logsDir, res.RunID, "verify.log"))
	vj, _ := os.ReadFile(d.resultFile)
	hist, _ := os.ReadFile(d.histFile)
	sent, _ := json.Marshal(rep.last)
	for name, s := range map[string]string{"sortie": out.String() + errs.String(), "verify.log": string(logs), "verify.json": string(vj),
		"verifications.jsonl": string(hist), "bilan": string(sent), "certificat": string(data)} {
		if strings.Contains(s, seed) {
			t.Errorf("clé privée dans %s", name)
		}
	}
}

// Sans clé de signature : le test tourne, le certificat est refusé (code 7), le bilan le dit.
func TestVerifyCertificateWithoutKey(t *testing.T) {
	d, rep, cfgPath, _, _ := certDeps(t, false)
	var out, errs bytes.Buffer
	if code := runVerify([]string{"--config", cfgPath, "--certificate"}, &out, &errs, d); code != verify.ExitCertificate {
		t.Fatalf("code %d : %s %s", code, out.String(), errs.String())
	}
	if rep.last.Result != verify.ResultOK || rep.last.CertificateError == "" ||
		!strings.Contains(verify.Text(rep.last, "", 0), "Certificat de PRA refusé : clé de signature absente") {
		t.Fatalf("bilan : %+v", rep.last)
	}
	if list, _ := certStore(d).List(); len(list) != 0 {
		t.Fatal("certificat écrit sans clé")
	}
	if code := runCertificate([]string{"--last", "--config", cfgPath}, &out, &errs, d); code != exitCertNone {
		t.Fatalf("--last sans clé : %d", code)
	}
	// Options refusées.
	for _, args := range [][]string{{"--certificate", "--job", "data"}, {"--certificate", "--plan"}, {"--certificate", "--last"}} {
		if code := runVerify(append([]string{"--config", cfgPath}, args...), io.Discard, io.Discard, d); code != verify.ExitRefused {
			t.Errorf("%v : code %d", args, code)
		}
	}
	for _, args := range [][]string{{}, {"--last", "--list"}, {"--key", "abc"}, {"--last", "x"}} {
		if code := runCertificate(args, io.Discard, io.Discard, d); code != exitCertRefused {
			t.Errorf("%v : code %d", args, code)
		}
	}
}

// Test sans certificat demandé : certificate --last n'en produit pas après coup, même
// depuis un verify.json « ok » ; test en échec : aucun certificat.
func TestCertificateLastNeverSignsAfterwards(t *testing.T) {
	d, _, cfgPath, _, _ := certDeps(t, true)
	if code := runVerify([]string{"--config", cfgPath}, io.Discard, io.Discard, d); code != 0 {
		t.Fatalf("code %d", code)
	}
	var out, errs bytes.Buffer
	if code := runCertificate([]string{"--last", "--json"}, &out, &errs, d); code != exitCertNone || out.Len() != 0 {
		t.Fatalf("--last : %d %s", code, out.String())
	}
	if !strings.Contains(errs.String(), "verify --certificate") {
		t.Errorf("%s", errs.String())
	}
	if list, _ := certStore(d).List(); len(list) != 0 {
		t.Fatal("certificat produit après coup")
	}
	r, _ := verify.ReadLast(d.resultFile)
	r.Result, r.RunID = verify.ResultFailed, "verify-autre"
	state.WriteAtomic(d.resultFile, r)
	if code := runCertificate([]string{"--last"}, io.Discard, io.Discard, d); code != exitCertNone {
		t.Fatalf("test en échec : code %d", code)
	}
}

// verify.certificate: true : le test planifié produit son certificat.
func TestScheduledVerifyCertificate(t *testing.T) {
	d, _, cfgPath, _, _ := certDeps(t, true)
	os.WriteFile(cfgPath, []byte(strings.Replace(verifyYAML, "verify: {every: 7d}", "verify: {every: 7d, certificate: true}", 1)), 0o644)
	cfg, _, err := d.loadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if ran, code := verifyAfterRun(context.Background(), cfgPath, cfg, &state.Status{ExitCode: 0}, io.Discard, io.Discard, d); !ran || code != 0 {
		t.Fatalf("(%v, %d)", ran, code)
	}
	list, _ := certStore(d).List()
	if len(list) != 1 || !list[0].Payload.Test.Scheduled {
		t.Fatalf("%d certificat(s)", len(list))
	}
}

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeEnv struct {
	vars     map[string]string
	profiles map[string]string
	accounts map[string]bool
}

func (f fakeEnv) LookupEnv(n string) (string, bool) { v, ok := f.vars[n]; return v, ok }
func (f fakeEnv) ProfileDir(a string) (string, error) {
	if d, ok := f.profiles[a]; ok {
		return d, nil
	}
	return "", errors.New("inconnu")
}
func (f fakeEnv) AccountExists(a string) bool { return f.accounts[a] }

func testEnv() fakeEnv {
	return fakeEnv{
		vars:     map[string]string{"USERNAME": "svc-kura"},
		profiles: map[string]string{"alice": `C:\Users\alice`},
		accounts: map[string]bool{"alice": true, "admin": true},
	}
}

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "configs", "example.yaml"), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatalf("la config d'exemple doit être valide : %v", err)
	}
	if len(c.Jobs) != 2 {
		t.Fatalf("2 jobs attendus, reçu %d", len(c.Jobs))
	}
	out, _ := c.Job("outlook")
	if want := "C:/Users/alice/AppData/Local/Microsoft/Outlook"; out.Source != want {
		t.Errorf("source outlook = %q, attendu %q", out.Source, want)
	}
	if c.PreTasks[0].GracefulTimeout.Duration != 60*time.Second {
		t.Errorf("graceful_timeout mal lu : %v", c.PreTasks[0].GracefulTimeout)
	}
	if c.Schedule.MaxDuration.Duration != 6*time.Hour {
		t.Errorf("max_duration mal lu : %v", c.Schedule.MaxDuration)
	}
	data, _ := c.Job("data")
	if data.Guard == nil || data.Guard.MaxDeletes != 500 {
		t.Errorf("garde-fou du job data mal lu : %+v", data.Guard)
	}
}

func TestDefaultGuardWhenDeleteWithoutGuard(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "configs", "example.yaml"), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := c.Job("outlook")
	if out.Guard == nil || out.Guard.MinSourceFiles != 1 {
		t.Fatalf("un job avec delete doit recevoir un garde-fou par défaut, reçu %+v", out.Guard)
	}
}

func TestExpandString(t *testing.T) {
	env := testEnv()
	cases := []struct {
		in, want, err string
	}{
		{"${PROFILE:alice}/AppData", "C:/Users/alice/AppData", ""},
		{"C/${USERNAME}/x", "C/svc-kura/x", ""},
		{"sans variable", "sans variable", ""},
		{"${PROFILE}", "", "précisez le compte"},
		{"${PROFILE:inconnu}/x", "", "profil introuvable"},
		{"${ABSENTE}", "", "variable d'environnement absente"},
		{"${USERNAME:x}", "", "seule ${PROFILE:compte}"},
	}
	for _, tc := range cases {
		got, err := ExpandString(tc.in, env)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q : erreur contenant %q attendue, reçu %v", tc.in, tc.err, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%q : attendu %q, reçu %q (%v)", tc.in, tc.want, got, err)
		}
	}
}

const minimal = `
version: 1
profile:
  endpoint: https://s3.eu-central-1.wasabisys.com
  bucket: acme-srv01
schedule:
  type: daily
  time: "22:30"
jobs:
  - id: data
    source: "%s"
    destination: DATA
`

func parseWith(t *testing.T, yaml string, opt LoadOptions) error {
	t.Helper()
	if opt.Env == nil {
		opt.Env = testEnv()
	}
	_, err := Parse([]byte(yaml), opt)
	return err
}

func TestValidationCollectsAllErrors(t *testing.T) {
	bad := `
version: 2
profile:
  endpoint: http://s3.example.com
  bucket: Bad_Bucket
  checksum_algorithm: MD5
schedule:
  type: monthly
jobs:
  - id: Data
    source: ""
    destination: /DATA
  - id: a
    source: x
    destination: C/alice
  - id: b
    source: y
    destination: C/alice/Outlook
    depends_on_pre_task: outlook.exe
notify:
  webhook:
    url: https://hook.example/abc
    token: secret-en-clair
`
	err := parseWith(t, bad, LoadOptions{})
	var ve ValidationErrors
	if !errors.As(err, &ve) {
		t.Fatalf("ValidationErrors attendu, reçu %v", err)
	}
	wantFields := []string{
		"version", "profile.bucket", "profile.endpoint", "profile.checksum_algorithm",
		"schedule.type", "jobs[0].id", "jobs[0].source", "jobs[0].destination",
		"jobs[2].destination", "jobs[2].depends_on_pre_task", "notify.report.token",
	}
	got := map[string]bool{}
	for _, fe := range ve {
		got[fe.Field] = true
	}
	for _, f := range wantFields {
		if !got[f] {
			t.Errorf("erreur attendue sur %s ; erreurs reçues :\n%v", f, err)
		}
	}
}

func TestUnknownFieldIsRejected(t *testing.T) {
	y := strings.Replace(minimal, "destination: DATA", "destination: DATA\n    delet: true", 1)
	err := parseWith(t, strings.Replace(y, "%s", "E:/", 1), LoadOptions{})
	if err == nil || !strings.Contains(err.Error(), "delet") {
		t.Fatalf("une faute de frappe doit être refusée, reçu %v", err)
	}
}

func TestCheckSystemVerifiesSourceAndAccounts(t *testing.T) {
	dir := t.TempDir()
	ok := strings.Replace(minimal, "%s", filepath.ToSlash(dir), 1)
	if err := parseWith(t, ok, LoadOptions{CheckSystem: true}); err != nil {
		t.Fatalf("source existante refusée : %v", err)
	}
	missing := strings.Replace(minimal, "%s", filepath.ToSlash(filepath.Join(dir, "absent")), 1)
	if err := parseWith(t, missing, LoadOptions{CheckSystem: true}); err == nil {
		t.Fatal("une source absente doit être refusée avec CheckSystem")
	}
	file := filepath.Join(dir, "f.txt")
	os.WriteFile(file, []byte("x"), 0o644)
	notDir := strings.Replace(minimal, "%s", filepath.ToSlash(file), 1)
	if err := parseWith(t, notDir, LoadOptions{CheckSystem: true}); err == nil {
		t.Fatal("une source qui n'est pas un dossier doit être refusée")
	}
	withTray := ok + "tray:\n  users: [alice, fantome]\n"
	err := parseWith(t, withTray, LoadOptions{CheckSystem: true})
	if err == nil || !strings.Contains(err.Error(), "fantome") {
		t.Fatalf("un compte inexistant doit être signalé, reçu %v", err)
	}
	// Sans CheckSystem (usage kura-ctl), ni la source ni les comptes ne sont vérifiés.
	if err := parseWith(t, strings.Replace(withTray, filepath.ToSlash(dir), "Z:/ailleurs", 1), LoadOptions{}); err != nil {
		t.Fatalf("sans CheckSystem, rien ne doit être vérifié sur la machine : %v", err)
	}
}

func TestNested(t *testing.T) {
	cases := map[[2]string]bool{
		{"DATA", "DATA"}:               true,
		{"C/alice", "C/alice/Outlook"}: true,
		{"C/alice/Outlook", "C/alice"}: true,
		{"C/alice", "C/jjx"}:           false,
		{"DATA", "C/alice/Outlook"}:    false,
	}
	for in, want := range cases {
		if got := nested(in[0], in[1]); got != want {
			t.Errorf("nested(%q, %q) = %v, attendu %v", in[0], in[1], got, want)
		}
	}
}

func TestPartialGuardGetsMinimumOneFile(t *testing.T) {
	y := strings.Replace(minimal, "destination: DATA", "destination: DATA\n    delete: true\n    guard: {max_deletes: 500}", 1)
	c, err := Parse([]byte(strings.Replace(y, "%s", "E:/", 1)), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	if g := c.Jobs[0].Guard; g.MinSourceFiles != 1 || g.MaxDeletes != 500 {
		t.Fatalf("garde-fou partiel : minimum 1 attendu, reçu %+v", g)
	}
}

func TestReportTypes(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	ok := []string{
		"notify:\n  report:\n    type: healthchecks\n    url: https://hc-ping.com/abc\n",
		"notify:\n  report:\n    type: healthchecks\n    url: credential:hc-url\n",
		"notify:\n  report:\n    type: webhook\n    url: https://hook.example.com/x\n",
		"notify:\n  report:\n    type: webhook\n    url: https://hook.example.com/x\n    token: credential:webhook\n    hmac: true\n",
	}
	for _, y := range ok {
		if err := parseWith(t, base+y, LoadOptions{}); err != nil {
			t.Errorf("config valide refusée :\n%s\n%v", y, err)
		}
	}
	bad := map[string]string{
		"notify:\n  report:\n    url: https://hc-ping.com/abc\n":                                                  "notify.report.type",
		"notify:\n  report:\n    type: slack\n    url: https://x.example.com\n":                                   "notify.report.type",
		"notify:\n  report:\n    type: healthchecks\n":                                                            "notify.report.url",
		"notify:\n  report:\n    type: healthchecks\n    url: http://hc-ping.com/abc\n":                           "notify.report.url",
		"notify:\n  report:\n    type: healthchecks\n    url: https://hc-ping.com/abc\n    token: credential:x\n": "notify.report.token",
		"notify:\n  report:\n    type: webhook\n    url: https://h.example.com\n    token: en-clair\n":            "notify.report.token",
		"notify:\n  report:\n    type: webhook\n    url: https://h.example.com\n    hmac: true\n":                 "notify.report.hmac",
		"notify:\n  report:\n    type: webhook\n    url: credential:Mauvais_Nom\n":                                "notify.report.url",
	}
	for y, field := range bad {
		err := parseWith(t, base+y, LoadOptions{})
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("erreur sur %s attendue pour :\n%s\nreçu : %v", field, y, err)
		}
	}
}

func TestUpdateProxy(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	for _, px := range []string{"http://proxy.example.com:3128", "https://proxy.example.com", "http://10.0.0.1:8080/"} {
		if err := parseWith(t, base+"update:\n  proxy: "+px+"\n", LoadOptions{}); err != nil {
			t.Errorf("%s refusé : %v", px, err)
		}
	}
	for _, px := range []string{"proxy.example.com:3128", "socks5://proxy:1080", "http://alice:secret@proxy:3128", "http://proxy:3128/chemin", "http://"} {
		if err := parseWith(t, base+"update:\n  proxy: "+px+"\n", LoadOptions{}); err == nil || !strings.Contains(err.Error(), "update.proxy") {
			t.Errorf("%s accepté : %v", px, err)
		}
	}
}

func TestUpdateChannel(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	for in, want := range map[string]string{"": ChannelStable, "update:\n  channel: stable\n": ChannelStable,
		"update:\n  channel: beta\n": ChannelBeta, "update:\n  channel: pre-release\n": ChannelPreRelease} {
		c, err := Parse([]byte(base+in), LoadOptions{Env: testEnv()})
		if err != nil {
			t.Errorf("%q refusé : %v", in, err)
			continue
		}
		if got, known := c.Update.ReleaseChannel(); got != want || !known {
			t.Errorf("%q : canal %q %v", in, got, known)
		}
	}
	for _, bad := range []string{"alpha", "Beta", "prerelease", "nightly"} {
		if err := parseWith(t, base+"update:\n  channel: "+bad+"\n", LoadOptions{}); err == nil || !strings.Contains(err.Error(), "update.channel") {
			t.Errorf("%s accepté : %v", bad, err)
		}
		// Lecture de la seule section : stable, valeur signalée comme inconnue.
		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, []byte("version: 99\nupdate:\n  channel: "+bad+"\n  proxy: http://proxy:3128\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		u, err := ReadUpdate(p)
		if got, known := u.ReleaseChannel(); err != nil || got != ChannelStable || known || u.Proxy == "" {
			t.Errorf("ReadUpdate %s : %q %v %+v %v", bad, got, known, u, err)
		}
	}
}

// La clé notify.webhook de la v0.1.0 reste lue : une config existante continue de fonctionner.
func TestLegacyWebhookKey(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	c, err := Parse([]byte(base+"notify:\n  webhook:\n    url: https://hook.example.com/x\n    token: credential:webhook\n"), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	if r := c.Notify.Report; r == nil || r.Type != ReportWebhook || r.URL != "https://hook.example.com/x" || r.Token != "credential:webhook" {
		t.Fatalf("ancienne clé mal reprise : %+v", r)
	}
	// Une URL vide (exemple de la v0.1.0) ne crée aucune destination.
	c, err = Parse([]byte(base+"notify:\n  webhook:\n    url: \"\"\n    token: credential:webhook\n"), LoadOptions{Env: testEnv()})
	if err != nil || c.Notify.Report != nil {
		t.Fatalf("webhook vide : aucune destination attendue, reçu %+v (%v)", c.Notify.Report, err)
	}
	// Les deux formes à la fois, différentes : refusé.
	err = parseWith(t, base+"notify:\n  webhook:\n    url: https://a.example.com\n  report:\n    type: healthchecks\n    url: https://hc-ping.com/x\n", LoadOptions{})
	if err == nil || !strings.Contains(err.Error(), "notify.webhook") {
		t.Fatalf("deux destinations contradictoires doivent être refusées, reçu %v", err)
	}
}

func TestAWSCredentials(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	withKeys := strings.Replace(base, "profile:\n", "profile:\n  aws_credentials: credential:wasabi\n", 1)
	if err := parseWith(t, withKeys, LoadOptions{}); err != nil {
		t.Fatalf("aws_credentials valide refusé : %v", err)
	}
	for y, field := range map[string]string{
		strings.Replace(base, "profile:\n", "profile:\n  aws_credentials: AKIAEXEMPLE:secret\n", 1):                       "profile.aws_credentials",
		strings.Replace(base, "profile:\n", "profile:\n  aws_credentials: credential:wasabi\n  aws_profile: wasabi\n", 1): "profile.aws_profile",
	} {
		err := parseWith(t, y, LoadOptions{})
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("erreur sur %s attendue, reçu : %v", field, err)
		}
	}
}

func TestCredentialRefs(t *testing.T) {
	c := &Config{
		Profile: Profile{AWSCredentials: "credential:wasabi"},
		Notify: Notify{Report: &Report{Type: ReportWebhook, URL: "credential:hook-url",
			Token: "credential:hook-url"}},
	}
	got := c.CredentialRefs()
	want := []CredentialRef{{Name: "wasabi", Field: "profile.aws_credentials", AWS: true},
		{Name: "hook-url", Field: "notify.report.url"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("CredentialRefs = %+v, attendu %+v", got, want)
	}
	if refs := (&Config{Notify: Notify{Report: &Report{URL: "https://x.example.com"}}}).CredentialRefs(); len(refs) != 0 {
		t.Fatalf("aucune référence attendue, reçu %+v", refs)
	}
}

func TestMatchAccount(t *testing.T) {
	for _, c := range []struct {
		name, user string
		want       bool
	}{
		{"alice", `SRV01\alice`, true},
		{"Alice", "alice", true},
		{`SRV01\alice`, `srv01\ALICE`, true},
		{`ACME\alice`, `SRV01\alice`, false},
		{"alice", `SRV01\bob`, false},
	} {
		if got := MatchAccount(c.name, c.user); got != c.want {
			t.Errorf("MatchAccount(%q, %q) = %v", c.name, c.user, got)
		}
	}
	if !Listed([]string{"bob", "alice"}, `X\alice`) || Listed(nil, "alice") {
		t.Error("Listed")
	}
}

func TestReadTray(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.yaml")
	os.WriteFile(p, []byte("version: 99\njobs: []\ntray:\n  users: [alice]\n  inconnu: 1\n"), 0o644)
	tr, err := ReadTray(p)
	if err != nil || len(tr.Users) != 1 || tr.Users[0] != "alice" {
		t.Fatalf("ReadTray = %+v, %v", tr, err)
	}
}

func TestMissingProfileOnlyDisablesItsJob(t *testing.T) {
	y := `
version: 1
profile:
  endpoint: https://s3.eu-central-1.wasabisys.com
  bucket: acme-srv01
schedule:
  type: daily
  time: "22:30"
jobs:
  - id: data
    source: E:/
    destination: DATA
  - id: outlook-bob
    source: ${PROFILE:bob}/AppData/Local/Microsoft/Outlook
    destination: C/bob/Outlook
`
	c, err := Parse([]byte(y), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatalf("un profil absent ne doit pas invalider toute la configuration : %v", err)
	}
	if c.Jobs[0].Unavailable != "" || !strings.Contains(c.Jobs[1].Unavailable, "bob") || len(c.Unavailable()) != 1 {
		t.Fatalf("jobs : %+v", c.Jobs)
	}
	if _, err := Parse([]byte(y), LoadOptions{Env: testEnv(), CheckSystem: true}); err == nil || !strings.Contains(err.Error(), "jobs[1].source") {
		t.Fatalf("validate doit signaler le profil absent : %v", err)
	}
	if _, err := Parse([]byte(strings.Replace(y, "${PROFILE:bob}", "${PROFILE}", 1)), LoadOptions{Env: testEnv()}); err == nil {
		t.Fatal("une variable mal écrite reste une erreur de configuration")
	}
}

func TestSecondDocumentRefused(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	if err := parseWith(t, base+"---\n", LoadOptions{}); err != nil {
		t.Fatalf("« --- » final vide refusé : %v", err)
	}
	if err := parseWith(t, base+"---\nnotify:\n  report: {type: webhook, url: https://hook.example/x}\n", LoadOptions{}); err == nil {
		t.Fatal("second document accepté")
	}
}

func TestTrailingCommentDocumentAccepted(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	if err := parseWith(t, base+"---\n# fin\n", LoadOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestLockedFiles(t *testing.T) {
	parse := func(block string) (*Config, error) {
		y := strings.Replace(minimal, "destination: DATA", "destination: DATA\n    locked_files:\n"+block, 1)
		return Parse([]byte(strings.Replace(y, "%s", "E:/", 1)), LoadOptions{Env: testEnv()})
	}
	c, err := parse("      tolerate: [\"GESTION/*\", \"*.xlsx\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	l := c.Jobs[0].LockedFiles
	if l == nil || l.RemindAfter.Duration != 7*24*time.Hour || l.MaxFiles != 500 || len(l.Tolerate) != 2 {
		t.Fatalf("valeurs par défaut : %+v", l)
	}
	c, err = parse("      tolerate: [\"GESTION/*\"]\n      remind_after: 3d\n      max_files: 50\n")
	if err != nil {
		t.Fatal(err)
	}
	if l := c.Jobs[0].LockedFiles; l.RemindAfter.Duration != 72*time.Hour || l.MaxFiles != 50 {
		t.Fatalf("valeurs lues : %+v", l)
	}
	for block, want := range map[string]string{
		"      remind_after: 7d\n":                           "locked_files.tolerate",
		"      tolerate: [\"*\"]\n":                          "tolère tout",
		"      tolerate: [\" \"]\n":                          "motif vide",
		"      tolerate: [\"a/*\"]\n      max_files: -1\n":   "max_files",
		"      tolerate: [\"a/*\"]\n      remind_after: x\n": "durée invalide",
		"      tolerate: [\"a/*\"]\n      remind: 7d\n":      "remind",
	} {
		if _, err := parse(block); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q : erreur contenant %q attendue, reçu %v", block, want, err)
		}
	}
}

func TestDurationDays(t *testing.T) {
	for s, want := range map[string]time.Duration{"7d": 168 * time.Hour, "0d": 0, "90s": 90 * time.Second, "1h30m": 90 * time.Minute} {
		if got, err := ParseDuration(s); err != nil || got != want {
			t.Errorf("%s : %v, %v", s, got, err)
		}
	}
	for _, s := range []string{"d", "1.5d", "-1d", "7days", "99999d"} {
		if _, err := ParseDuration(s); err == nil {
			t.Errorf("%q accepté", s)
		}
	}
}

func TestHistoryDays(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	c, err := Parse([]byte(base), LoadOptions{Env: testEnv()})
	if err != nil || c.Logging.HistoryDays != 365 || c.Logging.RetentionDays != 90 {
		t.Fatalf("défauts : %+v, %v", c.Logging, err)
	}
	c, err = Parse([]byte(base+"logging:\n  retention_days: 400\n"), LoadOptions{Env: testEnv()})
	if err != nil || c.Logging.HistoryDays != 400 {
		t.Errorf("history_days absent suit retention_days au-delà de 365 : %+v, %v", c.Logging, err)
	}
	if err := parseWith(t, base+"logging:\n  history_days: 730\n", LoadOptions{}); err != nil {
		t.Errorf("730 jours refusés : %v", err)
	}
	err = parseWith(t, base+"logging:\n  retention_days: 90\n  history_days: 30\n", LoadOptions{})
	if err == nil || !strings.Contains(err.Error(), "logging.history_days") {
		t.Errorf("history_days inférieur à retention_days accepté : %v", err)
	}
}

package awscli

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/E-C-G/kura-agent/pkg/config"
)

var profile = config.Profile{
	Endpoint:          "https://s3.eu-central-1.wasabisys.com",
	Bucket:            "acme-srv01",
	ChecksumAlgorithm: "CRC32",
}

// La commande générée doit reproduire le script planifié actuel.
func TestSyncArgsMatchCurrentScript(t *testing.T) {
	data := config.Job{
		ID: "data", Source: "E:/", Destination: "DATA", Delete: true,
		Exclude: []string{"*$RECYCLE.BIN*", "*System Volume Information*"},
	}
	got := strings.Join(SyncArgs(profile, data, false), " ")
	want := "s3 sync E:/ s3://acme-srv01/DATA --endpoint-url https://s3.eu-central-1.wasabisys.com --no-progress --no-follow-symlinks " +
		"--exclude *$RECYCLE.BIN* --exclude *System Volume Information* --delete"
	if got != want {
		t.Errorf("commande :\n reçu   %s\n attendu %s", got, want)
	}

	outlook := config.Job{ID: "outlook", Source: "C:/Users/alice/AppData/Local/Microsoft/Outlook", Destination: "C/alice/Outlook", Delete: true}
	got = strings.Join(SyncArgs(profile, outlook, true), " ")
	if !strings.Contains(got, "s3://acme-srv01/C/alice/Outlook") || !strings.HasSuffix(got, "--delete --dryrun") {
		t.Errorf("commande outlook en simulation inattendue : %s", got)
	}
}

func TestEnvNeverPagesAndSetsProfile(t *testing.T) {
	env := Env(config.Profile{AWSProfile: "wasabi"})
	if strings.Join(env, " ") != "AWS_PAGER= PYTHONUTF8=1 PYTHONIOENCODING=utf-8 "+
		"AWS_REQUEST_CHECKSUM_CALCULATION=WHEN_REQUIRED AWS_RESPONSE_CHECKSUM_VALIDATION=WHEN_REQUIRED "+
		"AWS_RETRY_MODE=standard AWS_MAX_ATTEMPTS=10 AWS_PROFILE=wasabi" {
		t.Errorf("environnement inattendu : %v", env)
	}
}

func TestClassify(t *testing.T) {
	cases := map[int]Outcome{0: OK, 2: Warning, 1: Retryable, 254: Retryable, 255: Retryable, 252: Failed, 253: Failed, 130: Failed}
	for code, want := range cases {
		if got := Classify(code); got != want {
			t.Errorf("Classify(%d) = %v, attendu %v", code, got, want)
		}
	}
}

func TestCounterCountsAcrossChunks(t *testing.T) {
	var sink strings.Builder
	c := NewCounter(&sink)
	chunks := []string{
		"upload: E:\\a.txt to s3://acme-srv01/DATA/a.txt\nupl",
		"oad: E:\\b.txt to s3://acme-srv01/DATA/b.txt\n(dryrun) delete: s3://acme-srv01/DATA/old.txt\n",
		"warning: Skipping file E:\\locked.pst. File/Directory is not readable.\n",
		"delete: s3://acme-srv01/DATA/x.txt", // dernière ligne sans saut de ligne
	}
	for _, ch := range chunks {
		c.Write([]byte(ch))
	}
	got := c.Counts()
	if !reflect.DeepEqual(got, Counts{Uploaded: 2, Deleted: 2, Skipped: 1,
		Locked: []LockedFile{{Path: `E:\locked.pst`, Skipped: true}}, Problems: []string{`E:\locked.pst`}, ProblemsTotal: 1}) {
		t.Errorf("comptes = %+v", got)
	}
	if sink.String() != strings.Join(chunks, "") {
		t.Error("la sortie doit être recopiée telle quelle dans le journal")
	}
}

// Le filtrage reproduit celui de la CLI (motif joint au dossier source, fnmatch).
func TestExcludeMatcher(t *testing.T) {
	m := excludeMatcher("D:/Projets", []string{"*/.git/*", "*/.venv/*", "*.pyc", "*Thumbs.db", "build[0-9]/*"}, true)
	for path, want := range map[string]bool{
		`D:\Projets\outils\agent\.venv\lib64`:              true,
		`D:\Projets\outils\agent\.venv\bin\\U0001d70bthon`: true,
		`d:\projets\x\.GIT\config`:                         true, // casse indifférente
		`D:\Projets\a\b\c.pyc`:                             true,
		`D:\Projets\photos\Thumbs.db`:                      true,
		`D:\Projets\build7\out.bin`:                        true,
		`D:\Projets\buildx\out.bin`:                        false,
		`D:\Projets\.venv-notes.txt`:                       false,
		`D:\Projets\src\main.go`:                           false,
		`E:\Autre\.venv\lib64`:                             false, // hors de la source
	} {
		if got := m(path); got != want {
			t.Errorf("%s : %v, attendu %v", path, got, want)
		}
	}
}

func TestSkippedExcludedAreSeparated(t *testing.T) {
	c := NewCounter(nil)
	c.Excluded = excludeMatcher("D:/Projets", []string{"*/.venv/*"}, true)
	c.Write([]byte("warning: Skipping file D:\\Projets\\p\\.venv\\lib64. File does not exist.\n" +
		"warning: Skipping file D:\\Projets\\p\\notes. version 2.docx. File/Directory is not readable.\n"))
	if got := c.Counts(); got.Skipped != 1 || got.SkippedExcluded != 1 {
		t.Fatalf("comptes : %+v", got)
	}
}

// Hors Windows : chemins Unix, casse respectée.
func TestExcludeMatcherUnix(t *testing.T) {
	m := excludeMatcher("/home/alice/Documents/", []string{"*/.git/*", "*.tmp"}, false)
	for path, want := range map[string]bool{
		"/home/alice/Documents/projet/.git/config": true,
		"/home/alice/Documents/a.tmp":              true,
		"/home/alice/Documents/projet/.GIT/config": false, // casse respectée
		"/home/alice/Documents/A.TMP":              false,
		"/home/bob/Documents/a.tmp":                false, // hors de la source
	} {
		if got := m(path); got != want {
			t.Errorf("%s : %v, attendu %v", path, got, want)
		}
	}
}

// Chaque fichier envoyé est contrôlé : un lien apparu en cours de route est relevé une fois.
func TestCounterLinked(t *testing.T) {
	c := NewCounter(nil)
	var seen []string
	c.Linked = func(p string) (string, bool) {
		seen = append(seen, p)
		if strings.Contains(p, `\j\`) {
			return "Outlook/j", true
		}
		return "", false
	}
	c.Write([]byte("upload: C:\\Users\\alice\\Outlook\\a.pst to s3://b/k/a.pst\n" +
		"upload: C:\\Users\\alice\\Outlook\\j\\x.secret to s3://b/k/j/x.secret\n" +
		"upload: C:\\Users\\alice\\Outlook\\j\\y.secret to s3://b/k/j/y.secret\n"))
	got := c.Counts()
	if got.Uploaded != 3 || len(got.Linked) != 1 || got.Linked[0] != "Outlook/j" {
		t.Fatalf("%+v", got)
	}
	if seen[0] != `C:\Users\alice\Outlook\a.pst` {
		t.Fatalf("chemin extrait : %q", seen[0])
	}
}

// Les motifs d'exclusion d'un lien relevé écartent le lien et tout ce qui passe par lui.
func TestLinkExcludePatternsMatch(t *testing.T) {
	m := excludeMatcher(`C:\Users\alice\Outlook`, []string{"j [[]1]", "j [[]1]/*"}, true)
	for _, p := range []string{`C:\Users\alice\Outlook\j [1]`, `C:\Users\alice\Outlook\j [1]\wasabi.secret`, `c:\users\alice\outlook\J [1]\a\b`} {
		if !m(p) {
			t.Errorf("%s non exclu", p)
		}
	}
	if m(`C:\Users\alice\Outlook\j1\a`) || m(`C:\Users\alice\Outlook\alice.pst`) {
		t.Error("exclusion trop large")
	}
}

// Lignes de la CLI sur un serveur (logiciel de gestion ouvert, Excel ouvert, nom trop long) : seules les
// erreurs d'ouverture locale sont des fichiers verrouillés ; un refus du bucket n'en est
// jamais un.
func TestLockedAndFailedLines(t *testing.T) {
	out := strings.Join([]string{
		`warning: Skipping file E:\\CACHE\eyJhIjoxfQ.webp. File does not exist.`,
		`warning: Skipping file E:\\Documents\~$classeur.xlsx. File/Directory is not readable.`,
		`upload failed: E:\GESTION\BASES\CLIENTS$.DAT to s3://acme-srv01/DATA/GESTION/BASES/CLIENTS$.DAT AWS_ERROR_NO_PERMISSION: User does not have permission to perform the requested action.`,
		`upload failed: E:\Mes docs\a b.txt to s3://acme-srv01/DATA/Mes docs/a b.txt [WinError 32] The process cannot access the file because it is being used by another process`,
		`upload failed: E:\x.txt to s3://acme-srv01/DATA/x.txt An error occurred (AccessDenied) when calling the PutObject operation: Access Denied`,
		`delete failed: s3://acme-srv01/DATA/y.txt An error occurred (AccessDenied) when calling the DeleteObject operation`,
		`fatal error: Could not connect to the endpoint URL`,
	}, "\n") + "\n"
	got := CountLines(strings.NewReader(out))
	want := []LockedFile{
		{Path: `E:\\Documents\~$classeur.xlsx`, Skipped: true},
		{Path: `E:\GESTION\BASES\CLIENTS$.DAT`},
		{Path: `E:\Mes docs\a b.txt`},
	}
	if !reflect.DeepEqual(got.Locked, want) {
		t.Errorf("Locked = %+v", got.Locked)
	}
	if got.Skipped != 2 || got.FailedOther != 3 {
		t.Errorf("Skipped = %d, FailedOther = %d ; attendu 2 et 3", got.Skipped, got.FailedOther)
	}
}

func TestRelPath(t *testing.T) {
	cases := []struct {
		source, local string
		windows       bool
		want          string
		ok            bool
	}{
		{"E:/", `E:\\GESTION\BASES\a$b.DAT`, true, "GESTION/BASES/a$b.DAT", true},
		{"E:/", `e:\Gestion\b`, true, "Gestion/b", true},
		{`C:\Users\alice\Outlook`, `C:\Users\alice\Outlook\alice.pst`, true, "alice.pst", true},
		{`C:\Users\alice\Outlook`, `C:\Users\alice\OutlookX\alice.pst`, true, "", false},
		{"/srv/data", "/srv/data/compta/a.db", false, "compta/a.db", true},
		{"/srv/data", "/srv/database/a.db", false, "", false},
		{"/srv/data", "/SRV/data/a.db", false, "", false},
	}
	for _, c := range cases {
		got, ok := relPath(c.source, c.local, c.windows)
		if got != c.want || ok != c.ok {
			t.Errorf("relPath(%q, %q) = %q, %v ; attendu %q, %v", c.source, c.local, got, ok, c.want, c.ok)
		}
	}
}

func TestRelMatcher(t *testing.T) {
	m := relMatcher([]string{"GESTION/*", "*.xlsx", `Outlook\*.pst`}, true)
	for rel, want := range map[string]bool{
		"GESTION/BASES/CLIENTS$.DAT": true,
		"gestion/a":                  true,
		"Documents/classeur.xlsx":    true,
		"Outlook/alice.pst":          true,
		"Documents/classeur.docx":    false,
		"AUTRE/GESTION/a":            false,
	} {
		if m(rel) != want {
			t.Errorf("%q : %v, attendu %v", rel, !want, want)
		}
	}
	if relMatcher([]string{"GESTION/*"}, false)("gestion/a") {
		t.Error("hors Windows, la casse compte")
	}
}

func TestParseKeys(t *testing.T) {
	keys, err := ParseKeys([]byte("[\n  \"DATA/a\",\n  \"DATA/b\"\n]\n"))
	if err != nil || !reflect.DeepEqual(keys, []string{"DATA/a", "DATA/b"}) {
		t.Errorf("ParseKeys = %v, %v", keys, err)
	}
	if keys, err := ParseKeys([]byte("null\n")); err != nil || len(keys) != 0 {
		t.Errorf("null : %v, %v", keys, err)
	}
	if _, err := ParseKeys([]byte("oops")); err == nil {
		t.Error("sortie illisible acceptée")
	}
}

// Lignes de la CLI sous Windows : elle double la barre après « E: ».
// Les motifs ancrés à la source doivent reconnaître ces fichiers exclus, sinon un
// avertissement « Skipping file » compte comme un fichier manquant.
func TestExcludeMatcherDriveRootDoubleSlash(t *testing.T) {
	m := excludeMatcher("E:/", []string{"*$RECYCLE.BIN*", "*System Volume Information*", "*~$*", "*.SEM", "CACHE/eyJ*"}, true)
	for _, p := range []string{
		`E:\\CACHE\eyJhIjoxLCJiIjoyLCJjIjozfQ.webp`,
		`E:\\Documents\~$classeur.xlsx`,
		`E:\\GESTION\SEMA\RESIDENT.SEM`,
		`E:\\System Volume Information\{3808876b-c176-4e48-b7ae-04046e6cc752}`,
		`E:\CACHE\eyJautre.webp`,
	} {
		if !m(p) {
			t.Errorf("%s : non reconnu comme exclu", p)
		}
	}
	for _, p := range []string{`E:\\Documents\classeur.xlsx`, `E:\\AUTRE\CACHE\eyJx.webp`} {
		if m(p) {
			t.Errorf("%s : exclu à tort", p)
		}
	}
	out := "warning: Skipping file E:\\\\CACHE\\eyJhIjoxfQ.webp. File does not exist.\n" +
		"warning: Skipping file E:\\\\Documents\\~$classeur.xlsx. File/Directory is not readable.\n" +
		"warning: Skipping file E:\\\\GESTION\\SEMA\\RESIDENT.SEM. File/Directory is not readable.\n"
	c := &Counter{Excluded: m}
	c.Write([]byte(out))
	if got := c.Counts(); got.Skipped != 0 || got.SkippedExcluded != 3 || len(got.Locked) != 0 {
		t.Errorf("comptes : %+v", got)
	}
}

// include : tout écarter, reprendre les motifs, puis les exclusions du job et, en
// dernier, celles des liens (ajoutées à la fin de j.Exclude par le runner).
func TestSyncArgsInclude(t *testing.T) {
	pst := config.Job{
		ID: "pst", Source: "E:/", Destination: "PST/E", Delete: true,
		Include: []string{"*.pst", "*.ost"},
		Exclude: []string{"*$RECYCLE.BIN*", "a/j", "a/j/*"},
	}
	got := strings.Join(SyncArgs(profile, pst, false), " ")
	want := "--exclude * --include *.pst --include *.ost --exclude *$RECYCLE.BIN* --exclude a/j --exclude a/j/* --delete"
	if !strings.HasSuffix(got, want) {
		t.Errorf("filtres :\n reçu   %s\n attendu …%s", got, want)
	}
	// Sans include : aucun --exclude * ajouté.
	pst.Include = nil
	if got := strings.Join(SyncArgs(profile, pst, false), " "); strings.Contains(got, "--exclude * ") || strings.Contains(got, "--include") {
		t.Errorf("sans include, filtres inchangés attendus : %s", got)
	}
}

func TestFilterMatcher(t *testing.T) {
	m := filterMatcher("E:/", []string{"*.pst"}, []string{"*$RECYCLE.BIN*"}, true)
	for path, want := range map[string]bool{
		`E:\ACME - Alice Martin.pst`:     false,
		`E:\archives\2024\old.PST`:       false,
		`E:\compta\bilan.xlsx`:           true, // hors include
		`E:\$RECYCLE.BIN\S-1-5\mail.pst`: true, // exclu
	} {
		if got := m(path); got != want {
			t.Errorf("%s : écarté=%v, attendu %v", path, got, want)
		}
	}
	if filterMatcher("E:/", nil, nil, true)(`E:\x`) {
		t.Error("sans filtre, rien n'est écarté")
	}
}

// Fichiers en échec relevés : « upload failed » et fichiers ignorés hors exclusions,
// sans doublon (nouvelle tentative), bornés à MaxProblems.
func TestCounterProblems(t *testing.T) {
	out := `upload: D:\Developpement\a.txt to s3://poste-eric/D/Developpement/a.txt
upload failed: D:\Developpement\MOD1\outils\bin\ericbatd.log to s3://poste-eric/D/Developpement/MOD1/outils/bin/ericbatd.log AWS_ERROR_NO_PERMISSION: Attempt to perform operation failed (Permission denied).
warning: Skipping file D:\Developpement\x\.venv\lib64. File does not exist.
warning: Skipping file D:\Developpement\verrou.pst. File/Directory is not readable.
upload failed: D:\Developpement\MOD1\outils\bin\ericbatd.log to s3://poste-eric/D/Developpement/MOD1/outils/bin/ericbatd.log AWS_ERROR_NO_PERMISSION
upload failed: connection reset
`
	c := NewCounter(nil)
	c.Excluded = func(p string) bool { return strings.Contains(p, `\.venv\`) }
	c.Write([]byte(out))
	got := c.Counts()
	want := []string{`D:\Developpement\MOD1\outils\bin\ericbatd.log`, `D:\Developpement\verrou.pst`}
	if !reflect.DeepEqual(got.Problems, want) || got.ProblemsTotal != 2 {
		t.Fatalf("problèmes : %q (%d)", got.Problems, got.ProblemsTotal)
	}

	var b strings.Builder
	for i := 0; i < MaxProblems+7; i++ {
		fmt.Fprintf(&b, "upload failed: /src/f%d to s3://b/k%d boom\n", i, i)
	}
	many := CountLines(strings.NewReader(b.String()))
	if len(many.Problems) != MaxProblems || many.ProblemsTotal != MaxProblems+7 {
		t.Fatalf("plafond : %d gardés, %d au total", len(many.Problems), many.ProblemsTotal)
	}
}

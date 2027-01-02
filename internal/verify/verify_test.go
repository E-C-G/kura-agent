package verify

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/E-C-G/kura-agent/internal/restore"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// fakeBucket : versions en mémoire ; seules des lectures sont possibles.
type fakeBucket struct {
	mu      sync.Mutex
	objs    []fakeObj
	gets    int
	listErr error
}

type fakeObj struct {
	key, vid string
	data     []byte // contenu servi
	etag     string // ETag listé (MD5 du contenu d'origine)
	mod      time.Time
	deleted  bool
}

var t0 = time.Date(2026, 12, 13, 22, 31, 0, 0, time.UTC)

func md5hex(b []byte) string { h := md5.Sum(b); return hex.EncodeToString(h[:]) }

func (f *fakeBucket) put(key string, data []byte, mod time.Time) *fakeObj {
	f.objs = append(f.objs, fakeObj{key: key, vid: fmt.Sprintf("v%d", len(f.objs)+1), data: data,
		etag: `"` + md5hex(data) + `"`, mod: mod})
	return &f.objs[len(f.objs)-1]
}

func (f *fakeBucket) ListVersions(_ context.Context, prefix string) ([]restore.Version, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []restore.Version
	latest := map[string]int{}
	for i, o := range f.objs {
		if strings.HasPrefix(o.key, prefix) {
			if j, ok := latest[o.key]; !ok || f.objs[j].mod.Before(o.mod) {
				latest[o.key] = i
			}
		}
	}
	for i, o := range f.objs {
		if !strings.HasPrefix(o.key, prefix) {
			continue
		}
		out = append(out, restore.Version{Key: o.key, VersionID: o.vid, LastModified: o.mod, Size: int64(len(o.data)),
			Latest: latest[o.key] == i, Deleted: o.deleted, ETag: o.etag})
	}
	return out, nil
}

func (f *fakeBucket) GetVersion(_ context.Context, key, vid string) (restore.Object, error) {
	f.mu.Lock()
	f.gets++
	f.mu.Unlock()
	for _, o := range f.objs {
		if o.key == key && o.vid == vid {
			return restore.Object{Body: io.NopCloser(bytes.NewReader(o.data)), Size: int64(len(o.data))}, nil
		}
	}
	return restore.Object{}, fmt.Errorf("NoSuchVersion")
}

type bench struct {
	cfg    *config.Config
	b      *fakeBucket
	src    string
	data   string
	logs   string
	status *state.Status
	rep    *fakeReporter
	free   uint64
}

type fakeReporter struct {
	starts int
	last   *Result
}

func (r *fakeReporter) Start(context.Context) error { r.starts++; return nil }
func (r *fakeReporter) Finish(_ context.Context, res Result) error {
	r.last = &res
	return nil
}

func newBench(t *testing.T) *bench {
	t.Helper()
	root := t.TempDir()
	b := &bench{b: &fakeBucket{}, src: filepath.Join(root, "src"), data: filepath.Join(root, "data"),
		logs: filepath.Join(root, "logs"), rep: &fakeReporter{}, free: 100 << 30}
	if err := os.MkdirAll(b.src, 0o755); err != nil {
		t.Fatal(err)
	}
	b.cfg = &config.Config{Version: 1,
		Profile: config.Profile{Bucket: "acme-backup", Endpoint: "https://s3.example.com"},
		Jobs:    []config.Job{{ID: "data", Source: b.src, Destination: "srv01/data"}},
		Verify:  &config.Verify{},
	}
	b.cfg.ApplyDefaults()
	last := t0
	b.status = &state.Status{LastSuccess: &last, JobLastSuccess: map[string]time.Time{"data": t0}}
	return b
}

func (b *bench) deps() Deps {
	return Deps{
		Bucket:      func() (Bucket, error) { return b.b, nil },
		WorkDir:     filepath.Join(b.data, "verify"),
		LogsDir:     b.logs,
		ResultFile:  filepath.Join(b.data, "verify.json"),
		HistoryFile: filepath.Join(b.data, "verifications.jsonl"),
		Status:      b.status,
		FreeSpace:   func(string) (uint64, error) { return b.free, nil },
		EnsureDir:   func(dir string) error { return os.MkdirAll(dir, 0o700) },
		Reporter:    b.rep,
		Now:         func() time.Time { return t0.Add(5 * time.Hour) },
		Rand:        rand.New(rand.NewPCG(1, 2)),
	}
}

// file : fichier présent sur le poste et dans le bucket, envoyé après sa modification.
func (b *bench) file(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(b.src, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	mtime := t0.Add(-time.Hour)
	os.Chtimes(p, mtime, mtime)
	b.b.put("srv01/data/"+rel, []byte(content), t0)
}

func (b *bench) run(t *testing.T, opt Options) Result {
	t.Helper()
	res, err := Run(context.Background(), b.cfg, opt, b.deps())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func emptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("%s n'est pas vide : %v", dir, entries)
	}
}

func TestVerifyOK(t *testing.T) {
	b := newBench(t)
	for i := range 30 {
		b.file(t, fmt.Sprintf("dossier/f%02d.txt", i), strings.Repeat("x", i+1))
	}
	res := b.run(t, Options{})
	if res.Result != ResultOK || res.ExitCode != ExitOK {
		t.Fatalf("résultat %s (%d) : %s %+v", res.Result, res.ExitCode, res.Message, res.Jobs)
	}
	j := res.Jobs[0]
	if j.Sampled != 21 || j.Files != 21 || j.ETagOK != 21 || j.SourceOK != 21 || j.TotalFiles != 30 {
		t.Errorf("job : %+v", j)
	}
	if b.rep.starts != 1 || b.rep.last == nil || b.rep.last.RunID != res.RunID {
		t.Errorf("bilan : %d début(s), fin %+v", b.rep.starts, b.rep.last)
	}
	emptyDir(t, filepath.Join(b.data, "verify"))
	last, err := ReadLast(filepath.Join(b.data, "verify.json"))
	if err != nil || last == nil || last.RunID != res.RunID {
		t.Fatalf("verify.json : %+v %v", last, err)
	}
	hist, _ := ReadHistory(filepath.Join(b.data, "verifications.jsonl"))
	if len(hist) != 1 {
		t.Errorf("%d ligne(s) dans verifications.jsonl", len(hist))
	}
	log, _ := os.ReadFile(filepath.Join(b.logs, res.RunID, "verify.log"))
	if strings.Count(string(log), "OK data/dossier/") != 21 {
		t.Errorf("verify.log :\n%s", log)
	}
	if res.LastSuccessAgeS != 5*3600 {
		t.Errorf("âge de la dernière sauvegarde : %v", res.LastSuccessAgeS)
	}
}

func TestVerifyNewestAlwaysSampled(t *testing.T) {
	b := newBench(t)
	for i := range 50 {
		b.file(t, fmt.Sprintf("f%02d", i), "a")
	}
	b.b.objs[17].mod = t0.Add(time.Minute)
	b.cfg.Verify.SampleFiles = new(int)
	*b.cfg.Verify.SampleFiles = 3
	res := b.run(t, Options{Plan: true})
	if res.Jobs[0].Sampled != 4 {
		t.Fatalf("échantillon : %+v", res.Jobs[0])
	}
	if b.b.gets != 0 {
		t.Errorf("--plan a téléchargé %d fichier(s)", b.b.gets)
	}
	if _, err := os.Stat(filepath.Join(b.data, "verify.json")); err == nil {
		t.Error("--plan a écrit verify.json")
	}
}

func TestVerifyAlteredByteFails(t *testing.T) {
	b := newBench(t)
	b.file(t, "a.txt", "contenu d'origine")
	b.b.objs[0].data = []byte("contenu d'origino")
	res := b.run(t, Options{})
	if res.Result != ResultFailed || res.ExitCode != ExitFailed || res.Jobs[0].Different != 1 {
		t.Fatalf("résultat %s (%d) %+v", res.Result, res.ExitCode, res.Jobs[0])
	}
	log, _ := os.ReadFile(filepath.Join(b.logs, res.RunID, "verify.log"))
	if !strings.Contains(string(log), "DIFFÉRENT data/a.txt") {
		t.Errorf("verify.log :\n%s", log)
	}
	emptyDir(t, filepath.Join(b.data, "verify"))
}

func TestVerifyMultipartETag(t *testing.T) {
	b := newBench(t)
	data := bytes.Repeat([]byte("0123456789abcdef"), (9<<20)/16)
	b.file(t, "gros.bin", string(data))
	all := md5.New()
	h1, h2 := md5.Sum(data[:8<<20]), md5.Sum(data[8<<20:])
	all.Write(h1[:])
	all.Write(h2[:])
	b.b.objs[0].etag = `"` + hex.EncodeToString(all.Sum(nil)) + `-2"`
	res := b.run(t, Options{})
	if res.Result != ResultOK || res.Jobs[0].ETagOK != 1 || res.Jobs[0].SourceOK != 1 || res.Jobs[0].ContentUnchecked {
		t.Fatalf("%s %+v", res.Result, res.Jobs[0])
	}
	b.b.objs[0].data = append([]byte("X"), data[1:]...)
	if res := b.run(t, Options{}); res.ExitCode != ExitFailed {
		t.Fatalf("plusieurs parties altérées : %s %+v", res.Result, res.Jobs[0])
	}
}

func TestVerifySourceComparison(t *testing.T) {
	b := newBench(t)
	b.file(t, "inchange.txt", "même")
	b.file(t, "modifie.txt", "avant")
	p := filepath.Join(b.src, "modifie.txt")
	os.WriteFile(p, []byte("après !"), 0o644)
	os.Chtimes(p, t0.Add(time.Hour), t0.Add(time.Hour))
	b.file(t, "meme-date.txt", "abc")
	os.WriteFile(filepath.Join(b.src, "meme-date.txt"), []byte("abd"), 0o644)
	os.Chtimes(filepath.Join(b.src, "meme-date.txt"), t0.Add(-time.Hour), t0.Add(-time.Hour))
	res := b.run(t, Options{})
	j := res.Jobs[0]
	if j.SourceOK != 1 || j.SourceChanged != 1 || j.SourceDifferent != 1 || j.Different != 0 {
		t.Fatalf("%+v", j)
	}
	if res.Result != ResultPartial {
		t.Errorf("différent de la source à date égale : %s attendu partiel", res.Result)
	}
}

func TestVerifyCapAndSpace(t *testing.T) {
	b := newBench(t)
	b.file(t, "a", strings.Repeat("a", 600))
	b.file(t, "b", strings.Repeat("b", 600))
	b.cfg.Verify.MaxBytes = &config.Size{Bytes: 1000}
	res := b.run(t, Options{})
	if res.Result != ResultPartial || res.ExitCode != ExitPartial || res.Jobs[0].NotTested != 1 || res.Jobs[0].Files != 1 {
		t.Fatalf("plafond : %s %+v", res.Result, res.Jobs[0])
	}
	b.free = 1 << 30
	b.b.gets = 0
	res = b.run(t, Options{})
	if res.ExitCode != ExitRefused || res.Result != ResultFailed || b.b.gets != 0 || !strings.Contains(res.Message, "espace disque") {
		t.Fatalf("espace : %s (%d) %q, %d lecture(s)", res.Result, res.ExitCode, res.Message, b.b.gets)
	}
	if b.rep.last == nil || b.rep.last.ExitCode != ExitRefused {
		t.Error("le refus faute d'espace part au bilan")
	}
}

func TestVerifyBucketUnreachable(t *testing.T) {
	b := newBench(t)
	b.b.listErr = fmt.Errorf("dial tcp srv01/data/secret.txt : refusé")
	res := b.run(t, Options{})
	if res.ExitCode != ExitBucket || res.Result != ResultFailed {
		t.Fatalf("%s %d", res.Result, res.ExitCode)
	}
	if strings.Contains(res.Message, "secret") {
		t.Errorf("détail de l'erreur dans le résultat : %q", res.Message)
	}
}

func TestVerifyJobOptionSendsNoReport(t *testing.T) {
	b := newBench(t)
	b.file(t, "a", "a")
	res := b.run(t, Options{JobIDs: []string{"data"}})
	if !res.Partial || b.rep.starts != 0 || b.rep.last != nil {
		t.Fatalf("--job : bilan envoyé (%d, %+v)", b.rep.starts, b.rep.last)
	}
	if _, err := Run(context.Background(), b.cfg, Options{JobIDs: []string{"inconnu"}}, b.deps()); err == nil {
		t.Fatal("job inconnu accepté")
	}
}

func TestVerifyQuarantine(t *testing.T) {
	b := newBench(t)
	b.file(t, "ok.txt", "a")
	b.file(t, "lien/x.txt", "b")
	d := b.deps()
	d.Quarantine = []state.QuarantineEntry{{Prefix: "srv01/data/lien"}}
	res, _ := Run(context.Background(), b.cfg, Options{}, d)
	if res.Jobs[0].Quarantined != 1 || res.Jobs[0].Files != 1 || res.Result != ResultPartial {
		t.Fatalf("%s %+v", res.Result, res.Jobs[0])
	}
}

func TestCleanRemovesLeftovers(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "verify-2026-12-01_0300", "data"), 0o700)
	os.WriteFile(filepath.Join(dir, "verify-2026-12-01_0300", "data", "copie"), []byte("x"), 0o600)
	target := t.TempDir()
	os.WriteFile(filepath.Join(target, "garde"), []byte("x"), 0o600)
	if err := os.Symlink(target, filepath.Join(dir, "lien")); err != nil {
		t.Skip("liens indisponibles :", err)
	}
	if err := Clean(dir); err != nil {
		t.Fatal(err)
	}
	emptyDir(t, dir)
	if _, err := os.Stat(filepath.Join(target, "garde")); err != nil {
		t.Error("Clean a suivi le lien")
	}
}

func TestVerifyCancelled(t *testing.T) {
	b := newBench(t)
	b.file(t, "a", "a")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Run(ctx, b.cfg, Options{}, b.deps())
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != ExitCancelled {
		t.Fatalf("%s %d", res.Result, res.ExitCode)
	}
	emptyDir(t, filepath.Join(b.data, "verify"))
}

// --- résultats de préparation ---------------------------------------------------

func (b *bench) prepareJob(id string, p config.Prepare) {
	b.cfg.Prepare = append(b.cfg.Prepare, p)
	b.cfg.Jobs = append(b.cfg.Jobs, config.Job{ID: id, Source: "/staging/" + p.ID, Destination: "srv01/" + id, Prepare: p.ID})
	b.status.JobLastSuccess[id] = t0
}

func zipOf(t *testing.T) []byte {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for i := range 3 {
		w, _ := z.Create(fmt.Sprintf("doc%d.txt", i))
		w.Write(bytes.Repeat([]byte("compta "), 2000))
	}
	z.Close()
	return buf.Bytes()
}

func gz(b []byte) []byte {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	z.Write(b)
	z.Close()
	return buf.Bytes()
}

func tarGz(t *testing.T) []byte {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	tw := tar.NewWriter(z)
	for _, n := range []string{"a", "b"} {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: 5000})
		tw.Write(bytes.Repeat([]byte(n), 5000))
	}
	tw.Close()
	z.Close()
	return buf.Bytes()
}

func ageOf(t *testing.T, n int, plain []byte) ([]byte, []config.Recipient) {
	var recips []age.Recipient
	var conf []config.Recipient
	for range n {
		id, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		recips = append(recips, id.Recipient())
		conf = append(conf, config.Recipient{Age: id.Recipient().String()})
	}
	var buf bytes.Buffer
	w, _ := age.Encrypt(&buf, recips...)
	w.Write(plain)
	w.Close()
	return buf.Bytes(), conf
}

// gpgOf : chiffré OpenPGP de synthèse (n paquets de clé, puis données chiffrées en
// longueurs partielles).
func gpgOf(n int) []byte {
	var b []byte
	for range n {
		b = append(b, 0xC1, 12)
		b = append(b, bytes.Repeat([]byte{3}, 12)...)
	}
	b = append(b, 0xD2, 0xE9) // étiquette 18, morceau partiel de 512 octets
	b = append(b, bytes.Repeat([]byte{9}, 512)...)
	b = append(b, 100)
	b = append(b, bytes.Repeat([]byte{9}, 100)...)
	return b
}

func TestPrepareChecks(t *testing.T) {
	ageData, ageRecips := ageOf(t, 2, bytes.Repeat([]byte("clair "), 30000))
	emptyAge, emptyRecips := ageOf(t, 1, nil)
	cases := []struct {
		name   string
		p      config.Prepare
		files  map[string][]byte
		want   string // résultat du job sur le bon fichier
		broken func([]byte) []byte
	}{
		{"zip", config.Prepare{ID: "z", Type: config.PrepareZip}, map[string][]byte{"z.zip": zipOf(t)}, ResultOK,
			func(b []byte) []byte { c := append([]byte(nil), b...); c[60] ^= 0xff; return c }},
		{"mysql", config.Prepare{ID: "m", Type: config.PrepareDBExport, Engine: config.EngineMySQL},
			map[string][]byte{"gestion.sql.gz": gz([]byte("CREATE TABLE t;\n-- Dump completed on 2026-12-13 22:31:02\n"))}, ResultOK,
			func(b []byte) []byte { return b[:len(b)-6] }},
		{"docker", config.Prepare{ID: "d", Type: config.PrepareDocker}, map[string][]byte{"pg.tar.gz": tarGz(t)}, ResultOK,
			func(b []byte) []byte { return b[:len(b)/2] }},
		{"age", config.Prepare{ID: "a", Type: config.PrepareAge, Recipients: ageRecips}, map[string][]byte{"compta.zip.age": ageData}, ResultOK,
			func(b []byte) []byte { return b[:ageHeaderLen(b)+ageNonce+ageChunk+ageTag+5] }}, // coupé au début d'un bloc
		{"age-vide", config.Prepare{ID: "a", Type: config.PrepareAge, Recipients: emptyRecips}, map[string][]byte{"x.age": emptyAge}, ResultOK,
			func(b []byte) []byte { return b[:len(b)-1] }},
		{"age-entete", config.Prepare{ID: "a", Type: config.PrepareAge, Recipients: ageRecips}, map[string][]byte{"c.age": ageData}, ResultOK,
			func(b []byte) []byte { return b[:ageHeaderLen(b)-10] }},
		{"gpg", config.Prepare{ID: "g", Type: config.PrepareGPG, Recipients: []config.Recipient{{Fingerprint: "A"}, {Fingerprint: "B"}}},
			map[string][]byte{"compta.zip.gpg": gpgOf(2)}, ResultPartial, // structure ok, tools.gpg absent : liste des clés impossible
			func(b []byte) []byte { return b[:len(b)-10] }},
		{"pg", config.Prepare{ID: "p", Type: config.PrepareDBExport, Engine: config.EnginePostgreSQL},
			map[string][]byte{"gestion.dump": []byte("PGDMP\x01\x0e\x00 table des matières"), "globals.sql": []byte("CREATE ROLE x;")},
			ResultPartial, // pg_restore absent : contrôle impossible
			func([]byte) []byte { return []byte("pas un export") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, broken := range []bool{false, true} {
				b := newBench(t)
				b.cfg.Jobs = nil
				b.prepareJob("j", c.p)
				for name, data := range c.files {
					if broken && !strings.HasSuffix(name, ".sql") {
						data = c.broken(data)
					}
					b.b.put("srv01/j/"+name, data, t0)
				}
				res := b.run(t, Options{})
				want := c.want
				if broken {
					want = ResultFailed
				}
				if res.Jobs[0].Result != want {
					t.Errorf("abîmé=%v : %s attendu, %s : %+v %+v", broken, want, res.Jobs[0].Result, res.Jobs[0], res.Prepares)
				}
				if len(res.Prepares) != 1 || res.Prepares[0].ID != c.p.ID {
					t.Errorf("préparations : %+v", res.Prepares)
				}
				if (c.p.Type == config.PrepareAge || c.p.Type == config.PrepareGPG) && !broken &&
					res.Jobs[0].Checks[0].Result != CheckStructureOnly && res.Jobs[0].Checks[0].Result != CheckNotTested {
					t.Errorf("chiffré : %+v", res.Jobs[0].Checks)
				}
			}
		})
	}
}

func TestEncryptedNeverClaimsContent(t *testing.T) {
	data, recips := ageOf(t, 1, []byte("secret"))
	b := newBench(t)
	b.cfg.Jobs = nil
	b.prepareJob("compta", config.Prepare{ID: "compta-chiffre", Type: config.PrepareAge, Recipients: recips})
	b.b.put("srv01/compta/compta.zip.age", data, t0)
	res := b.run(t, Options{})
	if res.Result != ResultOK || res.Jobs[0].Checks[0].Result != CheckStructureOnly || res.Prepares[0].Check != CheckStructureOnly {
		t.Fatalf("%s %+v %+v", res.Result, res.Jobs[0], res.Prepares)
	}
	if txt := Text(res, "", 0); !strings.Contains(txt, "structure seule, contenu non relu") {
		t.Errorf("texte :\n%s", txt)
	}
	if !res.Jobs[0].ContentUnchecked || !strings.Contains(res.Jobs[0].Message, "contenu non relu") {
		t.Errorf("job ok sans mention : %+v", res.Jobs[0])
	}
	// Une clé de moins que déclarée : refusé.
	b.cfg.Prepare[0].Recipients = append(b.cfg.Prepare[0].Recipients, recips[0])
	if res := b.run(t, Options{}); res.Result != ResultFailed {
		t.Errorf("nombre de destinataires : %s", res.Result)
	}
}

func TestFreshness(t *testing.T) {
	b := newBench(t)
	b.cfg.Jobs = nil
	b.prepareJob("j", config.Prepare{ID: "m", Type: config.PrepareDBExport, Engine: config.EngineMySQL})
	b.b.put("srv01/j/a.sql.gz", gz([]byte("-- Dump completed\n")), t0.Add(-72*time.Hour))
	res := b.run(t, Options{})
	if res.Result != ResultPartial || !strings.Contains(res.Jobs[0].Message, "résultat ancien") || len(res.Warnings) != 1 {
		t.Fatalf("%s %+v", res.Result, res.Jobs[0])
	}
}

func TestPGGlobalsRequired(t *testing.T) {
	b := newBench(t)
	b.cfg.Jobs = nil
	b.prepareJob("j", config.Prepare{ID: "p", Type: config.PrepareDBExport, Engine: config.EnginePostgreSQL})
	b.b.put("srv01/j/a.dump", []byte("PGDMP..."), t0)
	if res := b.run(t, Options{}); res.Result != ResultFailed {
		t.Fatalf("sans globals.sql : %s %+v", res.Result, res.Jobs[0])
	}
}

// Archive du système : system.json doit accompagner l'archive dans le bucket.
func TestSystemInfoRequired(t *testing.T) {
	data, recips := ageOf(t, 1, []byte("secret"))
	b := newBench(t)
	b.cfg.Jobs = nil
	b.cfg.Prepare = []config.Prepare{{ID: "systeme", Type: config.PrepareSystem}}
	b.prepareJob("systeme", config.Prepare{ID: "systeme-chiffre", Type: config.PrepareAge, Input: "systeme", Recipients: recips})
	b.b.put("srv01/systeme/system.tar.gz.age", data, t0)
	if res := b.run(t, Options{}); res.Result != ResultFailed || !strings.Contains(res.Prepares[0].Message, "system.json.age absent") {
		t.Fatalf("sans system.json : %s %+v", res.Result, res.Prepares)
	}
	b.b.put("srv01/systeme/system.json.age", data, t0)
	if res := b.run(t, Options{}); res.Result != ResultOK || res.Prepares[0].Check != CheckStructureOnly {
		t.Fatalf("complet : %s %+v", res.Result, res.Prepares)
	}
	b.cfg.Prepare[0].Manifest = []string{"/home"}
	if res := b.run(t, Options{}); res.Result != ResultFailed || !strings.Contains(res.Prepares[0].Message, "rights.jsonl.gz.age absent") {
		t.Fatalf("sans manifeste : %s %+v", res.Result, res.Prepares)
	}
}

// Le bilan et verify_finished ne portent ni chemin, ni nom de fichier, ni secret.
func TestResultHasNoPathsOrNames(t *testing.T) {
	b := newBench(t)
	b.file(t, "Confidentiel/salaires-2026.xlsx", "x")
	b.file(t, "Confidentiel/abimé.docx", "y")
	b.b.objs[1].data = []byte("z")
	b.cfg.Prepare = []config.Prepare{{ID: "m", Type: config.PrepareDBExport, Engine: config.EngineMySQL, Password: "credential:mot-de-passe"}}
	b.cfg.Jobs = append(b.cfg.Jobs, config.Job{ID: "db", Source: "/staging/m", Destination: "srv01/db", Prepare: "m"})
	b.b.put("srv01/db/paie.sql.gz", []byte("tronqué"), t0)
	res := b.run(t, Options{})
	js, _ := json.Marshal(res)
	for _, s := range []string{string(js), Text(res, "", 0), StatusLine(&res)} {
		for _, bad := range []string{"Confidentiel", "salaires", "abimé", "paie", b.src, "srv01/", "mot-de-passe"} {
			if strings.Contains(s, bad) {
				t.Errorf("%q dans le bilan :\n%s", bad, s)
			}
		}
	}
}

func TestDue(t *testing.T) {
	now := t0
	if !Due(nil, 7*24*time.Hour, now) || Due(nil, 0, now) {
		t.Fatal("sans test")
	}
	last := &Result{StartedAt: now.Add(-7*24*time.Hour + 20*time.Minute)}
	if !Due(last, 7*24*time.Hour, now) {
		t.Error("une semaine moins 20 min : dû (même jour de la semaine)")
	}
	last.StartedAt = now.Add(-3 * 24 * time.Hour)
	if Due(last, 7*24*time.Hour, now) {
		t.Error("3 jours : pas dû")
	}
}

func TestConfigWarnings(t *testing.T) {
	b := newBench(t)
	b.cfg.Jobs = append(b.cfg.Jobs, config.Job{ID: "db", Destination: "x", Prepare: "m"})
	b.cfg.Verify.MaxBytes = &config.Size{Bytes: 1 << 30}
	b.cfg.Verify.Every = config.Every{Duration: 24 * time.Hour, Raw: "1d"}
	st := &state.Status{PrepareLastSize: map[string]int64{"m": 3 << 30}}
	last := &Result{Jobs: []JobResult{{TotalBytes: 10 << 30}}}
	w := ConfigWarnings(b.cfg, st, last)
	if len(w) != 2 || !strings.Contains(w[0], "max_bytes") || !strings.Contains(w[1], "Wasabi") {
		t.Fatalf("%q", w)
	}
	b.cfg.Verify.Every = config.Every{Duration: 30 * 24 * time.Hour, Raw: "30d"}
	b.cfg.Verify.MaxBytes = &config.Size{Bytes: 4 << 30}
	if w := ConfigWarnings(b.cfg, st, last); len(w) != 0 {
		t.Errorf("%q", w)
	}
}

// ageHeaderLen : longueur de l'en-tête texte d'un chiffré age.
func ageHeaderLen(b []byte) int {
	i := bytes.Index(b, []byte("\n--- "))
	return i + 1 + bytes.IndexByte(b[i+1:], '\n') + 1
}

// La structure seule ne voit pas une coupure à l'intérieur du dernier bloc (le
// marqueur de fin est chiffré) ; elle voit un en-tête abîmé, un nombre de
// destinataires différent et une taille qui ne tombe pas sur le découpage.
func TestCheckAgeSizes(t *testing.T) {
	for _, n := range []int{0, 1, 64 << 10, 64<<10 + 1, 3 * 64 << 10} {
		data, recips := ageOf(t, 1, bytes.Repeat([]byte{1}, n))
		if err := checkAge(bytes.NewReader(data), int64(len(data)), len(recips)); err != nil {
			t.Errorf("%d octets : %v", n, err)
		}
		if err := checkAge(bytes.NewReader(data), int64(len(data)), 2); err == nil {
			t.Errorf("%d octets : 2 destinataires acceptés", n)
		}
		h := ageHeaderLen(data)
		for _, cut := range []int{h + ageNonce + 5, h - 3, 10} {
			if cut >= len(data) {
				continue
			}
			c := data[:cut]
			if err := checkAge(bytes.NewReader(c), int64(len(c)), 1); err == nil {
				t.Errorf("%d octets coupé à %d : accepté", n, cut)
			}
		}
	}
}

// sample_files: 0 : un job de fichiers dont rien n'est relu n'est jamais « ok » ; un
// job de préparation, relu en entier, l'est.
func TestVerifyNoFileReadIsNotOK(t *testing.T) {
	b := newBench(t)
	for i := range 3 {
		b.file(t, fmt.Sprintf("f%d.txt", i), "a")
	}
	b.cfg.Verify.SampleFiles = new(int)
	res := b.run(t, Options{})
	j := res.Jobs[0]
	if res.Result != ResultPartial || res.ExitCode != ExitPartial || j.Result != ResultPartial || j.Sampled != 0 {
		t.Fatalf("%s (%d) %+v", res.Result, res.ExitCode, j)
	}
	if j.Message != "aucun fichier relu sur 3 (verify.sample_files: 0)" {
		t.Errorf("message : %q", j.Message)
	}
	if b.b.gets != 0 {
		t.Errorf("%d lecture(s)", b.b.gets)
	}

	p := newBench(t)
	p.cfg.Jobs = nil
	p.prepareJob("j", config.Prepare{ID: "m", Type: config.PrepareDBExport, Engine: config.EngineMySQL})
	p.b.put("srv01/j/a.sql.gz", gz([]byte("-- Dump completed\n")), t0)
	p.cfg.Verify.SampleFiles = new(int)
	if res := p.run(t, Options{}); res.Result != ResultOK || res.Jobs[0].Files != 1 {
		t.Fatalf("préparation : %s %+v", res.Result, res.Jobs[0])
	}
}

// Quarantaine illisible : refusé avant toute lecture du bucket, comme restore ; le bilan
// part quand même, en échec.
func TestVerifyUnreadableQuarantineRefused(t *testing.T) {
	b := newBench(t)
	b.file(t, "a.txt", "a")
	d := b.deps()
	d.QuarantineErr = fmt.Errorf("quarantine.json illisible")
	var certified bool
	d.Certify = func(Result) (*CertificateRef, error) { certified = true; return &CertificateRef{}, nil }
	res, err := Run(context.Background(), b.cfg, Options{Certificate: true}, d)
	if err != nil {
		t.Fatal(err)
	}
	if res.Result != ResultFailed || res.ExitCode != ExitConfig || !strings.Contains(res.Message, "quarantaine illisible") {
		t.Fatalf("%s (%d) %s", res.Result, res.ExitCode, res.Message)
	}
	if b.b.gets != 0 || certified {
		t.Errorf("%d lecture(s), certificat %v", b.b.gets, certified)
	}
	if b.rep.last == nil || b.rep.last.Result != ResultFailed {
		t.Errorf("bilan : %+v", b.rep.last)
	}
}

// status.json illisible : la fraîcheur des préparations ne se vérifie pas, leurs jobs
// finissent partiels ; un job de fichiers n'en dépend pas.
func TestVerifyUnreadableStatus(t *testing.T) {
	b := newBench(t)
	b.file(t, "a.txt", "a")
	b.prepareJob("j", config.Prepare{ID: "m", Type: config.PrepareDBExport, Engine: config.EngineMySQL})
	b.b.put("srv01/j/a.sql.gz", gz([]byte("-- Dump completed\n")), t0)
	d := b.deps()
	d.Status, d.StatusErr = nil, fmt.Errorf("status.json illisible")
	res, err := Run(context.Background(), b.cfg, Options{}, d)
	if err != nil {
		t.Fatal(err)
	}
	if res.Result != ResultPartial || res.Jobs[0].Result != ResultOK || res.Jobs[1].Result != ResultPartial {
		t.Fatalf("%s %+v", res.Result, res.Jobs)
	}
	if !strings.Contains(res.Jobs[1].Message, "fraîcheur non vérifiée") || len(res.Warnings) != 1 {
		t.Errorf("%q %q", res.Jobs[1].Message, res.Warnings)
	}
}

func TestConfigWarningsNoFileSampled(t *testing.T) {
	b := newBench(t)
	b.cfg.Jobs = append(b.cfg.Jobs, config.Job{ID: "db", Destination: "x", Prepare: "m"})
	b.cfg.Verify.SampleFiles = new(int)
	w := ConfigWarnings(b.cfg, nil, nil)
	if len(w) != 1 || !strings.Contains(w[0], "sample_files: 0") || !strings.Contains(w[0], "(data)") {
		t.Fatalf("%q", w)
	}
	b.cfg.Verify.Jobs = []string{"db"}
	if w := ConfigWarnings(b.cfg, nil, nil); len(w) != 0 {
		t.Errorf("verify.jobs limité aux préparations : %q", w)
	}
}

// ETag d'une autre forme : taille seule (la comparaison à la source passe aussi par
// l'ETag) ; le job reste ok mais le dit.
func TestVerifySizeOnlyIsSaid(t *testing.T) {
	b := newBench(t)
	b.file(t, "a.bin", "abc")
	b.b.objs[0].etag = `"0123456789abcdef0123456789abcdef-3"`
	res := b.run(t, Options{})
	if res.Result != ResultOK || !res.Jobs[0].ContentUnchecked || res.Jobs[0].ETagUnchecked != 1 {
		t.Fatalf("taille seule : %s %+v", res.Result, res.Jobs[0])
	}
}

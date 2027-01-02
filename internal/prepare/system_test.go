//go:build linux

package prepare

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"filippo.io/age"
	"golang.org/x/sys/unix"

	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

type systemFixture struct {
	t        *testing.T
	dir      string // racine fictive : etc, opt…
	staging  string
	agentDir string // dossier de l'agent, sous etc
	id       *age.X25519Identity
	p        config.Prepare
	log      bytes.Buffer
}

func newSystemFixture(t *testing.T) *systemFixture {
	t.Helper()
	dir := t.TempDir()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	f := &systemFixture{t: t, dir: filepath.Join(dir, "m"), staging: filepath.Join(dir, "staging"), id: id}
	f.agentDir = f.path("etc/kura")
	os.Mkdir(f.staging, 0o700)
	f.write("etc/shadow", "root:secret", 0o640)
	f.write("etc/kura/config.yaml", "agent", 0o600)
	f.write("opt/appli/bin/outil", "outil", 0o755)
	f.p = config.Prepare{ID: "systeme", Type: config.PrepareSystem, Paths: []string{f.path("etc"), f.path("opt")}}
	return f
}

func (f *systemFixture) path(rel string) string { return filepath.Join(f.dir, rel) }

func (f *systemFixture) write(rel, data string, mode os.FileMode) {
	f.t.Helper()
	p := f.path(rel)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(data), 0o600), os.Chmod(p, mode)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *systemFixture) run() state.PrepareStatus {
	enc := config.Prepare{ID: "systeme-chiffre", Type: config.PrepareAge, Input: "systeme",
		Recipients: []config.Recipient{{Age: f.id.Recipient().String()}}}
	cfg := &config.Config{Prepare: []config.Prepare{f.p, enc}}
	return Run(context.Background(), cfg, enc, Deps{StagingDir: f.staging, AgentDirs: []string{f.agentDir},
		Log: slog.New(slog.NewTextHandler(&f.log, nil)), FreeSpace: func(string) (uint64, error) { return 1 << 50, nil }})
}

// open déchiffre un fichier produit.
func (f *systemFixture) open(name string) []byte {
	f.t.Helper()
	in, err := os.Open(filepath.Join(f.staging, "systeme-chiffre", name))
	if err != nil {
		f.t.Fatal(err)
	}
	defer in.Close()
	r, err := age.Decrypt(in, f.id)
	if err != nil {
		f.t.Fatal(err)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		f.t.Fatal(err)
	}
	return data
}

// entries : en-têtes de l'archive par nom, sans le chemin du dossier de test.
func (f *systemFixture) entries() map[string]*tar.Header {
	f.t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(f.open("system.tar.gz.age")))
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]*tar.Header{}
	prefix := f.dir[1:] + "/"
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			f.t.Fatal(err)
		}
		if name, ok := strings.CutPrefix(h.Name, prefix); ok {
			out[name] = h
		}
	}
}

func (f *systemFixture) info() SystemInfo {
	f.t.Helper()
	var i SystemInfo
	if err := json.Unmarshal(f.open("system.json.age"), &i); err != nil {
		f.t.Fatal(err)
	}
	return i
}

func rawACL(entries ...[3]uint32) []byte {
	b := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range entries {
		b = binary.LittleEndian.AppendUint16(b, uint16(e[0]))
		b = binary.LittleEndian.AppendUint16(b, uint16(e[1]))
		b = binary.LittleEndian.AppendUint32(b, e[2])
	}
	return b
}

const noID = 0xffffffff

// u::rw- u:1234:r-- g::r-- m::rw- o::---
func testACL() []byte {
	return rawACL([3]uint32{1, 6, noID}, [3]uint32{2, 4, 1234}, [3]uint32{4, 4, noID}, [3]uint32{0x10, 6, noID}, [3]uint32{0x20, 0, noID})
}

func setxattr(t *testing.T, p, name string, v []byte) bool {
	t.Helper()
	err := unix.Setxattr(p, name, v, 0)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EPERM) {
		t.Logf("%s non posé ici (%v) : non vérifié", name, err)
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true
}

// L'archive garde droits, bits spéciaux, ACL, attributs et liens, et n'existe que chiffrée.
func TestSystemArchive(t *testing.T) {
	f := newSystemFixture(t)
	os.Chmod(f.path("opt/appli/bin/outil"), 0o755|os.ModeSetuid)
	os.Chmod(f.path("opt/appli"), 0o775|os.ModeSetgid)
	os.Symlink("/ailleurs/cible", f.path("etc/lien"))
	os.Link(f.path("etc/shadow"), f.path("etc/shadow2"))
	l, err := net.Listen("unix", f.path("opt/s"))
	if err != nil {
		t.Skip("socket : ", err)
	}
	defer l.Close()
	acl := setxattr(t, f.path("etc/shadow"), aclAccess, testACL())
	dacl := setxattr(t, f.path("opt/appli"), aclDefault, testACL())
	usr := setxattr(t, f.path("opt/appli/bin/outil"), "user.note", []byte("a\x00b"))

	ps := f.run()
	if ps.Result != state.ResultOK || ps.Files != 2 || ps.System == nil {
		t.Fatalf("%+v\n%s", ps, f.log.String())
	}
	if got := listFiles(t, f.staging); !slices.Equal(got, []string{"systeme-chiffre/system.json.age", "systeme-chiffre/system.tar.gz.age"}) {
		t.Fatalf("zone de préparation : %v", got)
	}
	e := f.entries()
	if h := e["opt/appli/bin/outil"]; h == nil || h.Mode != 0o4755 || h.Uid != os.Getuid() || h.Size != 5 {
		t.Errorf("setuid : %+v", h)
	} else if usr && h.PAXRecords["SCHILY.xattr.user.note"] != "a\x00b" {
		t.Errorf("attribut : %q", h.PAXRecords)
	}
	if h := e["opt/appli/"]; h == nil || h.Mode != 0o2775 {
		t.Errorf("setgid : %+v", h)
	} else if dacl && (h.PAXRecords["SCHILY.xattr."+aclDefault] != string(testACL()) || h.PAXRecords["SCHILY.acl.default"] == "") {
		t.Errorf("ACL par défaut : %q", h.PAXRecords)
	}
	if h := e["etc/lien"]; h == nil || h.Typeflag != tar.TypeSymlink || h.Linkname != "/ailleurs/cible" {
		t.Errorf("lien : %+v", h)
	}
	if h := e["etc/shadow2"]; h == nil || h.Typeflag != tar.TypeLink || h.Linkname != f.path("etc/shadow")[1:] {
		t.Errorf("lien physique : %+v", h)
	}
	if h := e["etc/shadow"]; h == nil {
		t.Error("etc/shadow absent")
	} else if acl && (h.PAXRecords["SCHILY.xattr."+aclAccess] != string(testACL()) ||
		h.PAXRecords["SCHILY.acl.access"] != "user::rw-,user:1234:r--,group::r--,mask::rw-,other::---") {
		t.Errorf("ACL : %q", h.PAXRecords)
	}
	i := f.info()
	if i.Version != 1 || i.OS == "" || i.Kernel == "" || i.Entries != ps.System.Entries || i.Skipped != 1 || !slices.Equal(i.Paths, f.p.Paths) {
		t.Errorf("system.json : %+v", i)
	}
	if _, ok := i.Users[1234]; acl && !ok {
		t.Errorf("compte cité par une ACL absent : %v", i.Users)
	}
}

func listFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return err
	})
	return out
}

// Coffre et dossiers de l'agent jamais archivés, même par un lien physique ou désignés
// par paths ; caches et exclusions de la configuration laissés de côté.
func TestSystemExclusions(t *testing.T) {
	f := newSystemFixture(t)
	f.write("opt/appli/tmp/x", "x", 0o644)
	f.write("opt/appli/py/__pycache__/x.pyc", "x", 0o644)
	f.p.Exclude = []string{f.path("opt/*/tmp/**")}
	if ps := f.run(); ps.Result != state.ResultOK {
		t.Fatalf("%+v", ps)
	}
	e := f.entries()
	for name := range e {
		if strings.HasPrefix(name, "etc/kura") || strings.Contains(name, "tmp") || strings.Contains(name, "__pycache__") {
			t.Errorf("%s archivé", name)
		}
	}
	if e["opt/appli/py/"] == nil {
		t.Error("opt/appli/py absent")
	}
	for _, p := range []string{f.agentDir, filepath.Join(f.agentDir, "sous")} {
		os.MkdirAll(p, 0o755)
		f.p.Paths = []string{p}
		if ps := f.run(); ps.Result != state.ResultError || !strings.Contains(ps.Message, "dossier de l'agent") {
			t.Errorf("%s : %+v", p, ps)
		}
	}

	skip := systemSkip(config.SystemExclusions(), nil, nil)
	fi, _ := os.Stat(f.dir)
	for p, want := range map[string]bool{
		"/etc/credstore.encrypted": true, "/var/lib/systemd/credential.secret": true, "/run/credentials": true,
		"/etc/kura": true, "/var/lib/kura": true, "/var/log/kura": true, "/root/.cache": true,
		"/opt/cache": true, "/opt/a/b/cache": true, "/usr/local/x/__pycache__": true,
		"/etc/kura-autre": false, "/etc/cache": false, "/opt/a/cached": false, "/etc/ssh": false, "/root/.ssh": false,
	} {
		if got := skip(p, fi); got != want {
			t.Errorf("%s : exclu = %v", p, got)
		}
	}
	// Clé du coffre vue sous un autre nom : reconnue à son identité de fichier.
	f.write("cle", "k", 0o600)
	os.Link(f.path("cle"), f.path("etc/autre-nom"))
	key, _ := os.Stat(f.path("cle"))
	other, _ := os.Lstat(f.path("etc/autre-nom"))
	if !systemSkip(nil, nil, []os.FileInfo{key})("/etc/autre-nom", other) {
		t.Error("lien physique vers un fichier protégé archivé")
	}
}

// Dossier illisible : échec, rien dans la zone, et aucun chemin dans le message.
func TestSystemUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root lit tout")
	}
	f := newSystemFixture(t)
	f.write("etc/prive/secret", "x", 0o600)
	os.Chmod(f.path("etc/prive"), 0)
	defer os.Chmod(f.path("etc/prive"), 0o700)
	ps := f.run()
	if ps.Result != state.ResultError || strings.Contains(ps.Message, "prive") || strings.Contains(ps.Message, f.dir) {
		t.Fatalf("%+v", ps)
	}
	if !strings.Contains(f.log.String(), "etc/prive") {
		t.Errorf("chemin absent du journal : %s", f.log.String())
	}
	if got := listFiles(t, f.staging); len(got) != 0 {
		t.Errorf("reste dans la zone : %v", got)
	}
}

// walkOne archive dir en appelant hook sur chaque entrée avant sa lecture.
func walkOne(t *testing.T, dir string, system bool, hook func(rel string)) (tarStats, map[string]string, error) {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	w := tarWalk{tw: tw, system: system, skip: func(rel string, _ os.FileInfo) bool { hook(rel); return false }}
	err := w.tree(context.Background(), dir, "x")
	tw.Close()
	got := map[string]string{}
	for tr := tar.NewReader(&buf); ; {
		h, e := tr.Next()
		if e != nil {
			break
		}
		data, _ := io.ReadAll(tr)
		got[h.Name] = string(data)
	}
	return w.st, got, err
}

// Machine en marche : un fichier effacé ou remplacé par un lien pendant la lecture est
// noté, sans échec ni lien suivi.
func TestSystemFileVanishes(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a", "b", "c", "secret"} {
		os.WriteFile(filepath.Join(dir, n), []byte(n), 0o600)
	}
	st, got, err := walkOne(t, dir, true, func(rel string) {
		switch rel {
		case "a":
			os.Remove(filepath.Join(dir, "a"))
		case "b":
			os.Remove(filepath.Join(dir, "b"))
			os.Symlink("secret", filepath.Join(dir, "b"))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.changed, []string{filepath.Join(dir, "a"), filepath.Join(dir, "b")}) {
		t.Errorf("modifiés : %v", st.changed)
	}
	if _, ok := got["x/b"]; ok || got["x/c"] != "c" {
		t.Errorf("archive : %v", got)
	}
}

// Extraction par GNU tar (commande du README) : propriétaires, modes, ACL et capacités
// identiques. En root (la CI le lance avec sudo).
func TestSystemRealTar(t *testing.T) {
	if os.Getenv("KURA_TEST_SYSTEM") != "1" {
		t.Skip("KURA_TEST_SYSTEM=1, en root")
	}
	if os.Getuid() != 0 {
		t.Fatal("root attendu")
	}
	f := newSystemFixture(t)
	outil, shadow := f.path("opt/appli/bin/outil"), f.path("etc/shadow")
	if err := errors.Join(os.Chown(outil, 0, 1234), os.Chmod(outil, 0o755|os.ModeSetgid), os.Chown(shadow, 1234, 42), os.Chmod(shadow, 0o640),
		os.Symlink("shadow", f.path("etc/lien")),
		unix.Setxattr(shadow, aclAccess, testACL(), 0),
		unix.Setxattr(f.path("opt/appli"), aclDefault, testACL(), 0),
		unix.Setxattr(f.path("opt/appli/bin"), "user.note", []byte("x"), 0)); err != nil {
		t.Fatal(err)
	}
	// cap_net_raw=ep
	capacite := f.path("opt/appli/bin/ping")
	f.write("opt/appli/bin/ping", "ping", 0o755)
	if err := unix.Setxattr(capacite, "security.capability", []byte{1, 0, 0, 2, 0, 0x20, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, 0); err != nil {
		t.Fatal(err)
	}
	// Point de montage non traversé.
	mnt := f.path("opt/disque")
	os.Mkdir(mnt, 0o755)
	if err := unix.Mount("tmpfs", mnt, "tmpfs", 0, ""); err != nil {
		t.Fatal(err)
	}
	defer unix.Unmount(mnt, 0)
	f.write("opt/disque/dedans", "x", 0o644)

	ps := f.run()
	if ps.Result != state.ResultOK || ps.System.Mounts != 1 {
		t.Fatalf("%+v %+v\n%s", ps, ps.System, f.log.String())
	}
	tgz := filepath.Join(t.TempDir(), "system.tar.gz")
	os.WriteFile(tgz, f.open("system.tar.gz.age"), 0o600)
	for _, args := range [][]string{{"--xattrs", "--xattrs-include=*", "--acls"}, {"--xattrs", "--xattrs-include=*"}} {
		out := t.TempDir()
		if msg, err := exec.Command("tar", append([]string{"-xzpf", tgz, "-C", out, "--same-owner"}, args...)...).CombinedOutput(); err != nil || len(msg) > 0 {
			t.Fatalf("tar %v : %v %s", args, err, msg)
		}
		for _, rel := range []string{"etc", "etc/shadow", "etc/lien", "opt/appli", "opt/appli/bin", "opt/appli/bin/outil", "opt/appli/bin/ping", "opt/disque"} {
			a, b := f.path(rel), filepath.Join(out, f.path(rel))
			if rel == "opt/disque" {
				if e, err := os.ReadDir(b); err != nil || len(e) != 0 {
					t.Errorf("point de montage : %v %v", e, err)
				}
				continue
			}
			if x, y := describe(t, a), describe(t, b); x != y {
				t.Errorf("tar %v, %s :\navant %s\naprès %s", args, rel, x, y)
			}
		}
	}
}

// describe : type, droits, propriétaires, date, lien et attributs d'un chemin.
func describe(t *testing.T, p string) string {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	sys := fi.Sys().(*syscall.Stat_t)
	m := map[string]any{"mode": fi.Mode().String(), "uid": sys.Uid, "gid": sys.Gid, "date": fi.ModTime().UnixNano()}
	if fi.Mode()&os.ModeSymlink != 0 {
		m["lien"], _ = os.Readlink(p)
	} else {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if m["attributs"], err = fileXattrs(f); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// rights relit le manifeste des droits, par chemin relatif au dossier de test.
func (f *systemFixture) rights() map[string]Right {
	f.t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(f.open("rights.jsonl.gz.age")))
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]Right{}
	for dec := json.NewDecoder(gz); dec.More(); {
		var r Right
		if err := dec.Decode(&r); err != nil {
			f.t.Fatal(err)
		}
		out[strings.TrimPrefix(r.FullPath(), f.dir+"/")] = r
	}
	return out
}

// Manifeste : droits, ACL, liens et dossiers vides de /home, sans le contenu des fichiers.
func TestSystemRights(t *testing.T) {
	f := newSystemFixture(t)
	f.write("home/alice/note", "contenu-confidentiel", 0o640)
	f.write("home/alice/.cle", "k", 0o600)
	os.MkdirAll(f.path("home/alice/vide"), 0o755)
	os.Chmod(f.path("home/alice/vide"), 0o770|os.ModeSetgid|os.ModeSticky)
	os.Symlink("../bob\xff", f.path("home/alice/lien"))
	os.Link(f.path("home/alice/note"), f.path("home/alice/note2"))
	f.write("home/alice/latin\xe9", "x", 0o644)
	f.write("home/bob/tmp/x", "x", 0o644)
	acl := setxattr(t, f.path("home/alice/note"), aclAccess, testACL())
	f.p.Manifest = []string{f.path("home"), f.path("srv")}
	f.p.Exclude = []string{f.path("home/*/tmp")}

	ps := f.run()
	if ps.Result != state.ResultWarning || !strings.Contains(ps.Message, "droits de "+f.path("srv")+" non relevés") || ps.Files != 3 {
		t.Fatalf("%+v\n%s", ps, f.log.String())
	}
	r := f.rights()
	if len(r) != 9 || ps.System.Manifest != 9 || f.info().ManifestEntries != 9 {
		t.Fatalf("%d entrées, bilan %+v : %v", len(r), ps.System, r)
	}
	if e := r["home/alice/vide"]; e.Type != RightDir || e.Mode != "3770" || e.UID != os.Getuid() {
		t.Errorf("dossier vide : %+v", e)
	}
	if e := r["home/alice/lien"]; e.Type != RightLink || e.LinkTarget() != "../bob\xff" {
		t.Errorf("lien : %+v", e)
	}
	if e := r["home/alice/latin\xe9"]; e.Type != RightFile || e.Mode != "644" {
		t.Errorf("nom hors UTF-8 : %+v", e)
	}
	a, b := r["home/alice/note"], r["home/alice/note2"]
	if a.HardLink == 0 || a.HardLink != b.HardLink || r["home/alice/.cle"].HardLink != 0 {
		t.Errorf("liens physiques : %+v %+v", a, b)
	}
	if acl && !bytes.Equal(a.Xattrs[aclAccess], testACL()) {
		t.Errorf("ACL : %+v", a)
	}
	if _, ok := r["home/bob/tmp"]; ok {
		t.Error("dossier exclu relevé")
	}
	gz, _ := gzip.NewReader(bytes.NewReader(f.open("rights.jsonl.gz.age")))
	if raw, _ := io.ReadAll(gz); bytes.Contains(raw, []byte("confidentiel")) {
		t.Error("contenu d'un fichier dans le manifeste")
	}
	if !slices.Equal(f.info().Manifest, f.p.Manifest[:1]) {
		t.Errorf("system.json : %+v", f.info().Manifest)
	}
}

// Une entrée illisible n'empêche ni le manifeste ni l'archive ; le bilan la compte.
func TestSystemRightsUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root lit tout")
	}
	f := newSystemFixture(t)
	f.write("home/alice/prive", "x", 0)
	f.write("home/alice/z", "x", 0o644)
	f.p.Manifest = []string{f.path("home")}
	ps := f.run()
	if ps.Result != state.ResultWarning || ps.System.Unreadable != 1 || strings.Contains(ps.Message, "alice") {
		t.Fatalf("%+v %+v", ps, ps.System)
	}
	if _, ok := f.rights()["home/alice/z"]; !ok {
		t.Error("manifeste arrêté à l'entrée illisible")
	}
}

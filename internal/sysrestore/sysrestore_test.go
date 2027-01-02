//go:build linux

package sysrestore

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"

	"github.com/E-C-G/kura-agent/internal/prepare"
)

var old = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

type bench struct {
	t   *testing.T
	dir string
	tgt *Target
	log []Entry
}

func newBench(t *testing.T, files map[string]string) *bench {
	t.Helper()
	b := &bench{t: t, dir: t.TempDir()}
	for name, data := range files {
		b.write(name, data)
	}
	tgt, err := OpenTarget(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tgt.Close() })
	b.tgt = tgt
	return b
}

func (b *bench) path(name string) string { return filepath.Join(b.dir, name) }

func (b *bench) write(name, data string) {
	b.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(b.path(name)), 0o755), os.WriteFile(b.path(name), []byte(data), 0o644)); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) want(name, data string) {
	b.t.Helper()
	got, err := os.ReadFile(b.path(name))
	if err != nil || string(got) != data {
		b.t.Errorf("%s : %q, attendu %q (%v)", name, got, data, err)
	}
}

func (b *bench) absent(name string) {
	b.t.Helper()
	if _, err := os.Lstat(b.path(name)); !errors.Is(err, os.ErrNotExist) {
		b.t.Errorf("%s présent (%v)", name, err)
	}
}

// h : en-tête au compte du test.
func h(typ byte, name, link string, mode int64) *tar.Header {
	return &tar.Header{Typeflag: typ, Name: name, Linkname: link, Mode: mode, Uid: os.Getuid(), Gid: os.Getgid(), ModTime: old, Format: tar.FormatPAX}
}

type item struct {
	h    *tar.Header
	data string
}

func d(name string) item         { return item{h(tar.TypeDir, name+"/", "", 0o755), ""} }
func f(name, data string) item   { return item{h(tar.TypeReg, name, "", 0o644), data} }
func l(name, target string) item { return item{h(tar.TypeSymlink, name, target, 0o777), ""} }

func opener(t *testing.T, write func(w io.Writer)) Opener {
	t.Helper()
	var buf bytes.Buffer
	write(&buf)
	return func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(buf.Bytes())), nil }
}

func archive(t *testing.T, items ...item) *Archive {
	t.Helper()
	info := prepare.SystemInfo{Version: 1, Paths: []string{"/etc", "/opt", "/usr/local"}, Entries: len(items)}
	open := opener(t, func(w io.Writer) {
		tw := tar.NewWriter(w)
		for _, it := range items {
			it.h.Size = int64(len(it.data))
			info.Size += it.h.Size
			if err := tw.WriteHeader(it.h); err != nil {
				t.Fatal(err)
			}
			io.WriteString(tw, it.data)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
	})
	return &Archive{Info: info, Open: open, Owners: NewOwners(info, false, nil, nil)}
}

func (b *bench) restore(a *Archive) (scan, st Stats) {
	b.t.Helper()
	scan, err := a.Scan(context.Background(), b.tgt, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	b.log = nil
	st, err = a.Extract(context.Background(), b.tgt, func(e Entry) {
		b.log = append(b.log, e)
		if e.Err != nil {
			b.t.Errorf("%s : %v", e.Path, e.Err)
		}
	})
	if err != nil {
		b.t.Fatal(err)
	}
	return scan, st
}

func TestExtract(t *testing.T) {
	b := newBench(t, map[string]string{"etc/a": "ancien", "etc/meme": "même", "etc/droits": "x", "etc/fstab": "neuf", "etc/autre": "à moi",
		"etc/dossier": "fichier à la place", "etc/ssl/cle": "k"})
	os.Symlink("a", b.path("etc/lien"))
	os.Chmod(b.path("etc/droits"), 0o600)
	setuidFile := f("usr/local/outil", "outil")
	setuidFile.h.Mode = 0o4755
	a := archive(t, d("etc"), f("etc/a", "archive"), f("etc/droits", "x"), d("etc/dossier"), f("etc/dossier/f", "f"), f("etc/fstab", "vieux"),
		l("etc/lien", "/usr/share/zoneinfo/UTC"), f("etc/meme", "même"), l("etc/ssl", "ailleurs"), d("usr"), d("usr/local"), setuidFile,
		item{h(tar.TypeLink, "usr/local/second", "usr/local/outil", 0o755), ""})
	scan, st := b.restore(a)
	if scan.Actions != st.Actions || st.Actions[Replaced] != 4 || st.Actions[Same] != 2 || st.Actions[Rights] != 1 || st.Actions[Kept] != 1 || st.Actions[Created] != 5 {
		t.Fatalf("aperçu %+v\nfait   %+v\n%+v", scan, st, b.log)
	}
	b.want("etc/a", "archive")
	b.want("etc/a.kura-avant", "ancien")
	b.want("etc/autre", "à moi")
	b.want("etc/dossier/f", "f")
	b.want("etc/dossier.kura-avant", "fichier à la place")
	b.want("etc/fstab", "neuf")
	b.want("etc/fstab.kura-archive", "vieux")
	b.want("etc/ssl.kura-avant/cle", "k")
	b.absent("etc/meme.kura-avant")
	if x, _ := os.Readlink(b.path("etc/lien")); x != "/usr/share/zoneinfo/UTC" {
		t.Errorf("lien : %s", x)
	}
	if x, _ := os.Readlink(b.path("etc/lien.kura-avant")); x != "a" {
		t.Errorf("lien gardé : %s", x)
	}
	x, err := os.Stat(b.path("usr/local/outil"))
	y, err2 := os.Stat(b.path("usr/local/second"))
	if err != nil || err2 != nil || !os.SameFile(x, y) || x.Mode() != 0o755|os.ModeSetuid || !x.ModTime().Equal(old) {
		t.Errorf("setuid, lien physique : %v %v %v", x, err, err2)
	}
	if fi, _ := os.Stat(b.path("etc/fstab.kura-archive")); fi.Mode() != 0o600 {
		t.Errorf("version de l'archive lisible : %v", fi.Mode())
	}

	// Relancée : rien à refaire, les copies d'origine intactes.
	_, st = b.restore(a)
	if st.Actions[Replaced]+st.Actions[Created]+st.Actions[Rights] != 0 {
		t.Errorf("seconde fois : %+v", st)
	}
	b.want("etc/a.kura-avant", "ancien")
	b.absent("etc/a.kura-avant.2")
	// Modifiée puis relancée : la première copie n'est jamais écrasée.
	b.write("etc/a", "retouché")
	b.restore(a)
	b.want("etc/a.kura-avant", "ancien")
	b.want("etc/a.kura-avant.2", "retouché")

	a.Identity = true
	b.restore(a)
	b.want("etc/fstab", "vieux")
	b.want("etc/fstab.kura-avant", "neuf")
	if m, _ := filepath.Glob(b.path("etc/.kura-*")); len(m) != 0 {
		t.Errorf("provisoires : %v", m)
	}
}

// Archive piégée : refusée en entier, sans une écriture.
func TestArchiveRefused(t *testing.T) {
	cases := map[string][]item{
		"..":                {d("etc"), f("etc/../../x", "x")},
		".. initial":        {f("../x", "x")},
		"absolu":            {f("/etc/x", "x")},
		"hors des dossiers": {f("var/x", "x")},
		"coffre":            {d("etc"), f("etc/credstore.encrypted/kura.x", "x")},
		"agent":             {d("etc"), d("etc/kura")},
		"deux fois":         {d("etc"), l("etc/x", "/tmp"), f("etc/x", "x")},
		"lien physique":     {d("etc"), {h(tar.TypeLink, "etc/x", "../shadow", 0o644), ""}},
		"lien vers un lien": {d("etc"), l("etc/l", "/etc/shadow"), {h(tar.TypeLink, "etc/x", "etc/l", 0o644), ""}},
		"périphérique":      {d("etc"), {h(tar.TypeBlock, "etc/sda", "", 0o666), ""}},
	}
	for name, items := range cases {
		b := newBench(t, nil)
		a := archive(t, items...)
		if _, err := a.Scan(context.Background(), b.tgt, nil); err == nil || !strings.Contains(err.Error(), "archive refusée") {
			t.Errorf("%s : %v", name, err)
		}
		if e, _ := os.ReadDir(b.dir); len(e) != 0 {
			t.Errorf("%s : %v écrit", name, e)
		}
	}
	a := archive(t, d("etc"), f("etc/x", "x"))
	a.Info.Entries++
	if _, err := a.Scan(context.Background(), nil, nil); !errors.Is(err, ErrMismatch) {
		t.Errorf("nombre d'entrées : %v", err)
	}
	a = archive(t, d("etc"), f("etc/x", "x"))
	if _, err := a.Extract(context.Background(), newBench(t, nil).tgt, nil); err == nil {
		t.Error("écrite sans contrôle préalable")
	}
}

// Liens : jamais suivis, ni ceux de la cible, ni ceux de l'archive ; un lien relatif qui
// sort de la cible n'est pas créé.
func TestExtractNeverFollowsLinks(t *testing.T) {
	out := t.TempDir()
	os.WriteFile(filepath.Join(out, "x"), []byte("dehors"), 0o644)
	b := newBench(t, map[string]string{"data/x": "dedans", "etc/garde": "g"})
	os.MkdirAll(b.path("opt"), 0o755)
	os.Symlink(out, b.path("opt/absolu"))
	os.Symlink("../data", b.path("opt/relatif"))
	a := archive(t, d("etc"), l("etc/bon", "../usr/x"), l("etc/sort", "../../x"), l("etc/sort2", "a/../../../x"), d("opt"),
		d("opt/absolu"), f("opt/absolu/x", "archive"), d("opt/relatif"), f("opt/relatif/x", "archive"))
	_, st := b.restore(a)
	if st.Actions[Refused] != 2 {
		t.Errorf("%+v", st)
	}
	b.absent("etc/sort")
	b.absent("etc/sort2")
	b.want("opt/absolu/x", "archive")
	b.want("data/x", "dedans")
	if got, _ := os.ReadFile(filepath.Join(out, "x")); string(got) != "dehors" {
		t.Errorf("écrit hors de la cible : %s", got)
	}
}

func acl(entries ...[3]uint32) string {
	out := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range entries {
		out = binary.LittleEndian.AppendUint16(out, uint16(e[0]))
		out = binary.LittleEndian.AppendUint16(out, uint16(e[1]))
		out = binary.LittleEndian.AppendUint32(out, e[2])
	}
	return string(out)
}

const none = 0xffffffff

func TestOwnersByName(t *testing.T) {
	info := prepare.SystemInfo{Users: map[int]string{0: "root", 1001: "alice", 1002: "bob", 1003: ""},
		Groups: map[int]string{1001: "alice", 42: "shadow"}}
	o := NewOwners(info, true, []byte("root:x:0:0::/root:/bin/sh\nalice:x:1005:1005::/home/alice:\ncassé\n"), []byte("alice:x:1005:\n"))
	m := o.meta(1001, 42, 0o6755, map[string]string{aclAccess: acl([3]uint32{1, 6, none}, [3]uint32{2, 4, 1002}, [3]uint32{2, 7, 1001}, [3]uint32{16, 7, none}, [3]uint32{32, 0, none}),
		"trusted.x": "y", capability: "c"})
	if m.uid != 1005 || m.gid != 0 || m.mode != 0o4755 || !m.stripped || m.attrs["trusted.x"] != "" || m.attrs[capability] != "c" {
		t.Errorf("%+v", m)
	}
	if want := acl([3]uint32{1, 6, none}, [3]uint32{2, 7, 1005}, [3]uint32{16, 7, none}, [3]uint32{32, 0, none}); m.attrs[aclAccess] != want {
		t.Errorf("ACL %x", m.attrs[aclAccess])
	}
	if m := o.meta(1002, 1001, 0o4755, nil); m.uid != 0 || m.gid != 1005 || m.mode != 0o755 || !m.stripped {
		t.Errorf("compte absent : %+v", m)
	}
	o.meta(1003, 0, 0o644, nil)
	if o.MissingUsers["bob"] != 2 || o.MissingUsers["numéro 1003"] != 1 || o.MissingGroups["shadow"] != 1 {
		t.Errorf("%v %v", o.MissingUsers, o.MissingGroups)
	}
	if m := NewOwners(info, false, nil, nil).meta(1002, 42, 0o6755, nil); m.uid != 1002 || m.gid != 42 || m.mode != 0o6755 {
		t.Errorf("par numéro : %+v", m)
	}
}

func TestSameNumbers(t *testing.T) {
	info := prepare.SystemInfo{Users: map[int]string{0: "root", 1001: "alice", 1500: ""}, Groups: map[int]string{42: "shadow"}}
	for passwd, want := range map[string]bool{
		"root:x:0:\nalice:x:1001:\nbob:x:1500:": true,
		"root:x:0:":                             true, // compte à revenir avec l'archive
		"alice:x:1002:":                         false,
		"bob:x:1001:":                           false,
	} {
		if got := SameNumbers(info, []byte(passwd), []byte("shadow:x:42:")); got != want {
			t.Errorf("%q : %v", passwd, got)
		}
	}
	if got := ids([]byte("a:x:2147483647:\nb:x:2147483648:\nc:x:-1:\nd:x:4294967296:")); len(got) != 1 || got["a"] != 2147483647 {
		t.Errorf("numéros hors limites : %v", got)
	}
	if SameNumbers(info, nil, []byte("shadow:x:43:")) {
		t.Error("groupe d'un autre numéro")
	}
}

// Par nom, les comptes de la cible restent les siens.
func TestByNameKeepsAccounts(t *testing.T) {
	b := newBench(t, map[string]string{"etc/passwd": "root:x:0:0:::\n", "etc/shadow-": "s"})
	a := archive(t, d("etc"), f("etc/passwd", "archive"), f("etc/shadow-", "archive"))
	for _, it := range []string{"etc/passwd", "etc/shadow-"} {
		a.Owners = NewOwners(a.Info, true, nil, nil)
		if !a.kept(it) {
			t.Errorf("%s remplacé", it)
		}
		a.Owners = NewOwners(a.Info, false, nil, nil)
		if a.kept(it) {
			t.Errorf("%s laissé", it)
		}
	}
	b.restore(a)
	b.want("etc/passwd", "archive")
}

func manifest(t *testing.T, rights ...prepare.Right) *Manifest {
	t.Helper()
	info := prepare.SystemInfo{Manifest: []string{"/home"}, ManifestEntries: len(rights)}
	return &Manifest{Info: info, Owners: NewOwners(info, false, nil, nil), Open: opener(t, func(w io.Writer) {
		enc := json.NewEncoder(w)
		for _, r := range rights {
			enc.Encode(r)
		}
	})}
}

func right(typ, path, mode, target string, hard int) prepare.Right {
	return prepare.Right{Path: path, Type: typ, Mode: mode, UID: os.Getuid(), GID: os.Getgid(), Target: target, HardLink: hard}
}

func TestManifest(t *testing.T) {
	b := newBench(t, map[string]string{"home/a/note": "n", "home/a/un": "même", "home/a/deux": "même", "home/a/occupe": "x", "secret": "s"})
	os.Link(b.path("secret"), b.path("home/a/piege")) // second nom d'un fichier hors de /home
	m := manifest(t, right("dir", "/home", "755", "", 0), right("dir", "/home/a", "2750", "", 0), right("file", "/home/a/note", "640", "", 0),
		right("file", "/home/a/un", "600", "", 1), right("file", "/home/a/deux", "600", "", 1), right("file", "/home/a/perdu", "600", "", 0),
		right("file", "/home/a/piege", "666", "", 0), right("dir", "/home/a/vide", "3770", "", 0), right("link", "/home/a/lien", "777", "note", 0),
		right("link", "/home/a/occupe", "777", "note", 0), right("link", "/home/a/sort", "777", "../../../x", 0))
	if err := m.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	apply := func() RightsStats {
		st, err := m.Apply(context.Background(), b.tgt, func(p, what string, err error) {
			if err != nil {
				t.Errorf("%s : %v", p, err)
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := apply()
	want := RightsStats{Entries: 11, Applied: 3, Same: 1, Dirs: 1, Links: 1, Relinked: 1, Missing: 1, Left: 2, Refused: 1}
	if st != want {
		t.Errorf("%+v\nattendu %+v", st, want)
	}
	for p, mode := range map[string]os.FileMode{"home/a": 0o750 | os.ModeDir | os.ModeSetgid, "home/a/note": 0o640, "secret": 0o644,
		"home/a/vide": 0o770 | os.ModeDir | os.ModeSetgid | os.ModeSticky} {
		if fi, err := os.Lstat(b.path(p)); err != nil || fi.Mode() != mode {
			t.Errorf("%s : %v %v", p, fi.Mode(), err)
		}
	}
	b.want("home/a/occupe", "x")
	b.absent("home/a/sort")
	x, _ := os.Stat(b.path("home/a/un"))
	if y, _ := os.Stat(b.path("home/a/deux")); !os.SameFile(x, y) {
		t.Error("lien physique non refait")
	}
	if st := apply(); st.Applied+st.Dirs+st.Links != 0 {
		t.Errorf("seconde fois : %+v", st)
	}

	for _, r := range []prepare.Right{right("file", "/etc/shadow", "666", "", 0), right("file", "/home/../etc/shadow", "666", "", 0),
		right("file", "home/x", "666", "", 0), right("fifo", "/home/x", "666", "", 0), right("file", "/home/x", "77777", "", 0)} {
		if err := manifest(t, r).Scan(context.Background()); err == nil || !strings.Contains(err.Error(), "refusé") {
			t.Errorf("%+v accepté : %v", r, err)
		}
	}
	short := manifest(t, right("dir", "/home", "755", "", 0))
	short.Info.ManifestEntries = 2
	if short.Scan(context.Background()) == nil {
		t.Error("manifeste d'une autre sauvegarde accepté")
	}
}

// ACL : posée, et retirée quand l'archive n'en a pas (héritée du dossier).
func TestACL(t *testing.T) {
	b := newBench(t, map[string]string{"etc/x": "x"})
	a1 := acl([3]uint32{1, 6, none}, [3]uint32{2, 4, 12345}, [3]uint32{4, 4, none}, [3]uint32{16, 4, none}, [3]uint32{32, 0, none})
	if err := unix.Setxattr(b.path("etc"), aclDefault, []byte(a1), 0); err != nil {
		t.Skipf("pas d'ACL ici : %v", err)
	}
	with := f("etc/avec", "x")
	with.h.Mode = 0o640
	with.h.PAXRecords = map[string]string{"SCHILY.xattr." + aclAccess: a1}
	b.restore(archive(t, d("etc"), with, f("etc/sans", "x")))
	get := func(p, k string) string {
		buf := make([]byte, 256)
		n, err := unix.Getxattr(b.path(p), k, buf)
		if err != nil {
			return ""
		}
		return string(buf[:n])
	}
	if get("etc/avec", aclAccess) != a1 || get("etc/sans", aclAccess) != "" || get("etc", aclDefault) != "" {
		t.Errorf("ACL : %x %x %x", get("etc/avec", aclAccess), get("etc/sans", aclAccess), get("etc", aclDefault))
	}
	if fi, _ := os.Stat(b.path("etc/sans")); fi.Mode() != 0o644 {
		t.Errorf("mode : %v", fi.Mode())
	}
}

func TestOpen(t *testing.T) {
	id, _ := age.GenerateX25519Identity()
	other, _ := age.GenerateX25519Identity()
	dir := t.TempDir()
	seal := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		out, _ := os.Create(p)
		w, _ := age.Encrypt(out, id.Recipient())
		w.Write(data)
		if err := errors.Join(w.Close(), out.Close()); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ids, err := ParseIdentities([]byte("# créée le…\n" + id.String() + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	p := seal("info", []byte(`{"version":1,"host":"srv","paths":["/etc"]}`))
	if info, err := ReadInfo(p, ids); err != nil || info.Host != "srv" {
		t.Fatalf("%+v %v", info, err)
	}
	if _, err := ReadInfo(p, []age.Identity{other}); err == nil || !strings.Contains(err.Error(), "autre clé publique") {
		t.Errorf("autre clé : %v", err)
	}
	for _, s := range []string{`{"version":2}`, `{"version":1,"paths":["/etc/../x"]}`, `{"version":1,"manifest":["home"]}`, `x`} {
		if _, err := ReadInfo(seal("bad", []byte(s)), ids); err == nil {
			t.Errorf("%s accepté", s)
		}
	}
	for _, s := range []string{"", "AGE-SECRET-KEY-1FAUX", "-----BEGIN OPENSSH PRIVATE KEY-----\nx", "age-encryption.org/v1\n"} {
		if _, err := ParseIdentities([]byte(s)); err == nil || s != "" && strings.Contains(err.Error(), "FAUX") {
			t.Errorf("%q : %v", s, err)
		}
	}
	// Chiffré tronqué : la fin est contrôlée.
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(make([]byte, 10))
	w.Close()
	full := seal("gz", gz.Bytes())
	data, _ := os.ReadFile(full)
	os.WriteFile(full, data[:len(data)-4], 0o600)
	if r, err := OpenGz(full, ids)(); err == nil {
		if _, err = io.ReadAll(r); err == nil {
			t.Error("fichier tronqué accepté")
		}
	}
}

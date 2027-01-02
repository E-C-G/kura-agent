package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/restore"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// dirBucket : bucket dont les clés sont les fichiers d'un dossier.
type dirBucket struct{ dir string }

func (b dirBucket) ListVersions(_ context.Context, prefix string) ([]restore.Version, error) {
	var out []restore.Version
	err := filepath.WalkDir(b.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		fi, err := d.Info()
		key, _ := filepath.Rel(b.dir, p)
		if strings.HasPrefix(key, prefix) {
			out = append(out, restore.Version{Key: key, VersionID: "v1", Size: fi.Size(), LastModified: fi.ModTime(), Latest: true})
		}
		return err
	})
	return out, err
}

func (b dirBucket) GetVersion(_ context.Context, key, _ string) (restore.Object, error) {
	data, err := os.ReadFile(filepath.Join(b.dir, key))
	sum := md5.Sum(data)
	return restore.Object{Body: io.NopCloser(bytes.NewReader(data)), Size: int64(len(data)), MD5: hex.EncodeToString(sum[:])}, err
}

// systemBackup : ce qu'une sauvegarde envoie, rangé dans bucket.
func systemBackup(t *testing.T, bucket, staging string, id *age.X25519Identity, paths, manifest []string) (*config.Config, state.PrepareStatus) {
	t.Helper()
	sys := config.Prepare{ID: "systeme", Type: config.PrepareSystem, Paths: paths, Manifest: manifest}
	enc := config.Prepare{ID: "systeme-chiffre", Type: config.PrepareAge, Input: "systeme",
		Recipients: []config.Recipient{{Age: id.Recipient().String()}}}
	cfg := &config.Config{Prepare: []config.Prepare{sys, enc},
		Jobs: []config.Job{{ID: "systeme", Prepare: enc.ID, Source: filepath.Join(staging, enc.ID), Destination: "SYSTEME"}}}
	for _, m := range manifest {
		cfg.Jobs = append(cfg.Jobs, config.Job{ID: filepath.Base(m), Source: m, Destination: strings.ToUpper(filepath.Base(m))})
	}
	ps := prepare.Run(context.Background(), cfg, enc, prepare.Deps{StagingDir: staging, Log: slog.New(slog.DiscardHandler),
		FreeSpace: func(string) (uint64, error) { return 1 << 50, nil }})
	if ps.Result == state.ResultError {
		t.Fatalf("%+v", ps)
	}
	// Comme aws s3 sync : fichiers ordinaires seulement, sans droits ni liens.
	for _, j := range cfg.Jobs {
		err := filepath.WalkDir(j.Source, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			rel, _ := filepath.Rel(j.Source, p)
			dst := filepath.Join(bucket, j.Destination, rel)
			data, err := os.ReadFile(p)
			return errors.Join(err, os.MkdirAll(filepath.Dir(dst), 0o755), os.WriteFile(dst, data, 0o644))
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return cfg, ps
}

func systemDeps(cfg *config.Config, bucket, work string, reports *[]report.RestoreInfo) restoreDeps {
	return restoreDeps{
		checkAdmin: func() error { return nil }, system: func() error { return nil },
		loadConfig: func(string) (*config.Config, error) { return cfg, nil },
		bucket:     func(*config.Config) (restoreBucket, error) { return dirBucket{bucket}, nil },
		now:        time.Now, freeSpace: func(string) (uint64, error) { return 1 << 50, nil },
		interactive: true, confirm: func(string) (bool, error) { return true, nil },
		owner: destOwner, inPlaceOwner: inPlaceOwner, logsDir: filepath.Join(work, "logs"), statusFile: filepath.Join(work, "restore.json"),
		account: func() string { return "root" }, workers: 4, version: "test",
		report: func(_ context.Context, _ *config.Config, i report.RestoreInfo) error {
			*reports = append(*reports, i)
			return nil
		},
		lock: func() (func(), error) { return func() {}, nil }, hostname: func() (string, error) { return "srv-neuf", nil },
		askLine: func(string) (string, error) { return "srv-neuf", nil }, systemRoot: filepath.Join(work, "cible"), workDir: work,
	}
}

type systemRestoreBench struct {
	*testing.T
	dir, src, target string
	d                restoreDeps
	reports          []report.RestoreInfo
}

// at : chemin restauré d'un fichier de la machine d'origine.
func (b *systemRestoreBench) at(rel string) string { return filepath.Join(b.target, b.src, rel) }

func (b *systemRestoreBench) write(p, data string, mode os.FileMode) {
	b.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(data), 0o600), os.Chmod(p, mode)); err != nil {
		b.Fatal(err)
	}
}

func (b *systemRestoreBench) osRelease(id, version string) {
	b.write(filepath.Join(b.target, "usr/lib/os-release"), "ID="+id+"\nVERSION_ID=\""+version+"\"\n", 0o644)
}

func newSystemRestoreBench(t *testing.T) *systemRestoreBench {
	dir := t.TempDir()
	b := &systemRestoreBench{T: t, dir: dir, src: filepath.Join(dir, "m"), target: filepath.Join(dir, "cible")}
	b.write(filepath.Join(b.src, "etc/app.conf"), "archive", 0o640)
	b.write(filepath.Join(b.src, "etc/neuf-seulement"), "n", 0o644)
	b.write(filepath.Join(b.src, "home/alice/note-secrete"), "contenu", 0o640)
	os.Symlink("note-secrete", filepath.Join(b.src, "home/alice/lien"))
	os.MkdirAll(filepath.Join(b.src, "home/alice/vide"), 0o755)
	os.Chmod(filepath.Join(b.src, "home/alice/vide"), 0o750)
	staging, bucket := filepath.Join(dir, "staging"), filepath.Join(dir, "bucket")
	os.Mkdir(staging, 0o700)
	os.Mkdir(b.target, 0o755)
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := systemBackup(t, bucket, staging, id, []string{filepath.Join(b.src, "etc")}, []string{filepath.Join(b.src, "home")})
	b.d = systemDeps(cfg, bucket, dir, &b.reports)
	b.d.askKey = func(string) (string, error) { return id.String() + "\n", nil }
	rel := osReleaseOfThisMachine(t)
	b.osRelease(rel[0], rel[1])
	b.write(b.at("etc/app.conf"), "machine", 0o600)
	return b
}

func osReleaseOfThisMachine(t *testing.T) [2]string {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		t.Skip("pas d'os-release")
	}
	var out [2]string
	for _, l := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(l, "ID="); ok {
			out[0] = strings.Trim(v, `"`)
		}
		if v, ok := strings.CutPrefix(l, "VERSION_ID="); ok {
			out[1] = strings.Trim(v, `"`)
		}
	}
	return out
}

func (b *systemRestoreBench) is(p, data string, mode os.FileMode) {
	b.Helper()
	got, err := os.ReadFile(p)
	fi, err2 := os.Stat(p)
	if err != nil || err2 != nil || string(got) != data || fi.Mode() != mode {
		b.Errorf("%s : %q %v %v %v", p, got, fi, err, err2)
	}
}

func (b *systemRestoreBench) untouched() {
	b.Helper()
	b.is(b.at("etc/app.conf"), "machine", 0o600)
	if _, err := os.Lstat(b.at("etc/neuf-seulement")); err == nil || len(b.reports) != 0 {
		b.Errorf("écrit : %v, bilans %d", err, len(b.reports))
	}
	if m, _ := filepath.Glob(filepath.Join(b.dir, "restore-system-*")); len(m) != 0 {
		b.Errorf("dossier de travail laissé : %v", m)
	}
}

func TestRestoreSystemInPlace(t *testing.T) {
	b := newSystemRestoreBench(t)
	code, out, stderr := restoreRun(b.d, "--system", "--in-place")
	if code != 0 {
		t.Fatalf("%d %s\n%s", code, out, stderr)
	}
	b.is(b.at("etc/app.conf"), "archive", 0o640)
	b.is(b.at("etc/app.conf.kura-avant"), "machine", 0o600)
	b.is(b.at("home/alice/note-secrete"), "contenu", 0o640)
	if l, _ := os.Readlink(b.at("home/alice/lien")); l != "note-secrete" {
		t.Errorf("lien : %q", l)
	}
	if fi, err := os.Stat(b.at("home/alice/vide")); err != nil || fi.Mode().Perm() != 0o750 {
		t.Errorf("dossier vide : %v %v", fi, err)
	}
	for _, s := range []string{"empreinte SHA-256", "à remplacer", "sshd -t", "visudo -c", "fstab", ".kura-avant"} {
		if !strings.Contains(out, s) {
			t.Errorf("%q absent de :\n%s", s, out)
		}
	}
	// Données par leur job, puis système : deux lignes au bilan, sans nom tiré de l'archive.
	if len(b.reports) != 2 {
		t.Fatalf("%d bilans", len(b.reports))
	}
	last := b.reports[1]
	if s := last.System; s == nil || last.Mode != "in_place" || last.Result != "ok" || s.Replaced != 1 || s.Manifest != 5 || s.ManifestMissing != 0 || s.ManifestApplied == 0 {
		t.Errorf("%+v %+v", last, last.System)
	}
	last.Log = ""
	if j, _ := json.Marshal(last); strings.Contains(string(j), "app.conf") || strings.Contains(string(j), "alice") || strings.Contains(string(j), b.src) {
		t.Errorf("nom de l'archive au bilan : %s", j)
	}
	logs, _ := filepath.Glob(filepath.Join(b.dir, "logs", "*"))
	for _, l := range logs {
		if data, _ := os.ReadFile(l); strings.Contains(string(data), "AGE-SECRET-KEY") {
			t.Error("clé privée au journal")
		}
	}
	if m, _ := filepath.Glob(filepath.Join(b.dir, "restore-system-*")); len(m) != 0 {
		t.Errorf("dossier de travail laissé : %v", m)
	}

	b.reports = nil
	if code, out, _ := restoreRun(b.d, "--system", "--in-place"); code != 0 || b.reports[len(b.reports)-1].System.Replaced != 0 {
		t.Errorf("relancée : %d %s", code, out)
	}
	b.is(b.at("etc/app.conf.kura-avant"), "machine", 0o600)
}

func TestRestoreSystemRefusals(t *testing.T) {
	type change func(b *systemRestoreBench)
	cases := []struct {
		name string
		do   change
		args []string
		want string
	}{
		{"nom de machine faux", func(b *systemRestoreBench) { b.d.askLine = func(string) (string, error) { return "srv", nil } }, []string{"--in-place"}, "non confirmé"},
		{"nom de machine, même avec --yes", func(b *systemRestoreBench) { b.d.askLine = func(string) (string, error) { return "", nil } }, []string{"--in-place", "--yes"}, "non confirmé"},
		{"en place sans terminal", func(b *systemRestoreBench) { b.d.interactive = false }, []string{"--in-place", "--yes", "--identity", "x"}, "terminal"},
		{"autre distribution", func(b *systemRestoreBench) { b.osRelease("alpine", "3") }, []string{"--in-place"}, "alpine"},
		{"autre clé", func(b *systemRestoreBench) {
			id, _ := age.GenerateX25519Identity()
			b.d.askKey = func(string) (string, error) { return id.String(), nil }
		}, []string{"--in-place"}, "autre clé publique"},
		{"sauvegarde en cours", func(b *systemRestoreBench) { b.d.lock = func() (func(), error) { return nil, errors.New("occupé") } }, []string{"--in-place"}, "verrou"},
		{"disque plein", func(b *systemRestoreBench) { b.d.freeSpace = func(string) (uint64, error) { return 1, nil } }, []string{"--in-place"}, "libres"},
		{"autre système", func(b *systemRestoreBench) { b.d.system = func() error { return errors.New("Linux seulement") } }, []string{"--in-place"}, "Linux"},
		{"avant la première sauvegarde", nil, []string{"--in-place", "--at", "2020-01-01"}, "aucune archive"},
		{"racine par --to", nil, []string{"--to", "/"}, "--in-place"},
		{"étape refusée", func(b *systemRestoreBench) { b.d.confirm = func(string) (bool, error) { return false, nil } }, []string{"--to", "CIBLE"}, "non confirmée"},
		{"--json", nil, []string{"--list", "--json"}, "--json"},
		{"--owners", nil, []string{"--list", "--owners", "x"}, "--owners"},
		{"sans destination", nil, nil, "destination"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newSystemRestoreBench(t)
			if c.do != nil {
				c.do(b)
			}
			args := []string{"--system"}
			for _, a := range c.args {
				args = append(args, strings.Replace(a, "CIBLE", b.target, 1))
			}
			code, _, stderr := restoreRun(b.d, args...)
			if code != exitRestoreRefused || !strings.Contains(stderr, c.want) {
				t.Errorf("code %d : %s", code, stderr)
			}
			b.untouched()
		})
	}
	b := newSystemRestoreBench(t)
	b.osRelease("alpine", "3")
	if code, _, stderr := restoreRun(b.d, "--system", "--in-place", "--force-distribution"); code != 0 {
		t.Errorf("--force-distribution : %d %s", code, stderr)
	}
	if code, _, _ := restoreRun(b.d, "--in-place", "--include-identity", "/etc"); code != exitRestoreRefused {
		t.Errorf("--include-identity sans --system : %d", code)
	}
}

func TestRestoreSystemList(t *testing.T) {
	b := newSystemRestoreBench(t)
	code, out, stderr := restoreRun(b.d, "--system", "--list")
	if code != 0 || !strings.Contains(out, "etc/app.conf") || !strings.Contains(out, "Système : ") {
		t.Errorf("%d %s %s", code, out, stderr)
	}
	code, out, _ = restoreRun(b.d, "--system", "--list", "--in-place")
	if code != 0 || !strings.Contains(out, "à remplacer") || !strings.Contains(out, "REMPLACÉ") {
		t.Errorf("%d %s", code, out)
	}
	b.untouched()
}

// --to vers un dossier absent : créé, privé.
func TestRestoreSystemToNewDir(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root nécessaire : les dossiers de passage (/tmp) reprennent leur propriétaire")
	}
	b := newSystemRestoreBench(t)
	to := filepath.Join(b.dir, "neuf", "racine")
	keyFile := filepath.Join(b.dir, "cle")
	key, _ := b.d.askKey("")
	os.WriteFile(keyFile, []byte(key), 0o600)
	b.d.interactive = false
	code, out, stderr := restoreRun(b.d, "--system", "--to", to, "--yes", "--identity", keyFile)
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, stderr)
	}
	if fi, _ := os.Stat(to); fi.Mode().Perm() != 0o700 {
		t.Errorf("dossier lisible par tous : %v", fi.Mode())
	}
	b.is(filepath.Join(to, b.src, "etc/app.conf"), "archive", 0o640)
	b.is(filepath.Join(to, b.src, "home/alice/note-secrete"), "contenu", 0o640)
}

func TestMajorVersion(t *testing.T) {
	if majorVersion("debian", "12.7") != "12" || majorVersion("ubuntu", "24.04") != "24.04" {
		t.Error("version majeure")
	}
	if got := printable("a\x1b[2Jb"); strings.Contains(got, "\x1b") {
		t.Errorf("%q", got)
	}
}

// Essai complet, dans deux conteneurs de la même distribution (CI) : KURA_TEST_SYSTEM=save
// sauvegarde une machine dans /echange, KURA_TEST_SYSTEM=restore la remonte sur une machine
// neuve où les comptes ont d'autres numéros, puis dans une racine montée à part. En root.
func TestSystemRealRestore(t *testing.T) {
	const share, manifest = "/echange", "/home /srv"
	phase := os.Getenv("KURA_TEST_SYSTEM")
	if phase != "save" && phase != "restore" {
		t.Skip("KURA_TEST_SYSTEM=save ou restore, en root, dans un conteneur jetable")
	}
	sh := func(script string) string {
		t.Helper()
		out, err := exec.Command("sh", "-euc", script).CombinedOutput()
		if err != nil {
			t.Fatalf("%s\n%v\n%s", script, err, out)
		}
		return string(out)
	}
	data := strings.Fields(manifest)
	all := append(config.SystemDefaultPaths(), data...)
	bucket, keyFile := filepath.Join(share, "bucket"), filepath.Join(share, "cle")

	if phase == "save" {
		sh(`useradd -m -u 1500 alice; useradd -m -u 1501 -G sudo bob; groupadd -g 1600 projet; useradd -M -u 1502 parti
			echo 'bob ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/bob; chmod 440 /etc/sudoers.d/bob
			printf 'PermitRootLogin no\n' > /etc/ssh/sshd_config.d/kura.conf
			install -o alice -g projet -m 2755 /bin/true /usr/local/bin/outil
			install -o bob -g bob -m 4755 /bin/true /usr/local/bin/bob-suid
			install -m 755 /bin/true /usr/local/bin/ping; setcap cap_net_raw+ep /usr/local/bin/ping
			mkdir -p /opt/appli /srv/projet/vide /var/spool/cron/crontabs; chgrp projet /srv/projet; chmod 2770 /srv/projet; chmod 1777 /srv/projet/vide
			setfacl -m u:alice:rwx,d:u:alice:rwx,g:projet:rx /opt/appli; echo x > /opt/appli/f; chown bob /opt/appli/f
			echo donnees > /srv/projet/f; chown alice:projet /srv/projet/f; setfacl -m u:bob:rw /srv/projet/f
			echo '0 1 * * * true' > /var/spool/cron/crontabs/alice; chown alice:crontab /var/spool/cron/crontabs/alice; chmod 600 /var/spool/cron/crontabs/alice
			su alice -c 'mkdir -m 700 ~/.ssh; echo cle > ~/.ssh/authorized_keys; chmod 600 ~/.ssh/authorized_keys; echo un > ~/un; ln ~/un ~/deux; ln -s un ~/lien; mkdir ~/vide'
			echo x > /home/alice/parti; chown parti /home/alice/parti`)
		id, err := age.GenerateX25519Identity()
		if err != nil {
			t.Fatal(err)
		}
		staging := filepath.Join(t.TempDir(), "staging")
		os.Mkdir(staging, 0o700)
		_, ps := systemBackup(t, bucket, staging, id, nil, data)
		t.Logf("%+v %+v", ps, ps.System)
		snap, _ := json.Marshal(systemSnapshot(t, "/", all))
		if err := errors.Join(os.WriteFile(keyFile, []byte(id.String()), 0o600), os.WriteFile(filepath.Join(share, "etat.json"), snap, 0o600)); err != nil {
			t.Fatal(err)
		}
		return
	}

	var before map[string]string
	snap, err := os.ReadFile(filepath.Join(share, "etat.json"))
	if err != nil || json.Unmarshal(snap, &before) != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Prepare: []config.Prepare{{ID: "systeme", Type: config.PrepareSystem}, {ID: "systeme-chiffre", Type: config.PrepareAge, Input: "systeme"}},
		Jobs: []config.Job{{ID: "systeme", Prepare: "systeme-chiffre", Source: "/var/lib/kura/staging/systeme-chiffre", Destination: "SYSTEME"},
			{ID: "home", Source: "/home", Destination: "HOME"}, {ID: "srv", Source: "/srv", Destination: "SRV"}}}
	var reports []report.RestoreInfo
	deps := func() restoreDeps {
		d := systemDeps(cfg, bucket, t.TempDir(), &reports)
		d.systemRoot = "/"
		return d
	}
	run := func(args ...string) {
		t.Helper()
		code, out, stderr := restoreRun(deps(), append([]string{"--system", "--identity", keyFile}, args...)...)
		t.Logf("%s\n%s", out, stderr)
		if code != 0 {
			t.Fatalf("code %d", code)
		}
	}
	compare := func(root string, skip func(p string) bool) {
		t.Helper()
		after := systemSnapshot(t, root, all)
		n := 0
		for _, p := range sortedKeys(before) {
			if skip(p) {
				continue
			}
			n++
			if after[p] != before[p] {
				t.Errorf("%s\navant %s\naprès %s", p, before[p], after[p])
			}
		}
		t.Logf("%d entrées comparées", n)
		for _, p := range []string{"/etc/ssh/sshd_config", "/etc/sudoers.d/bob", "/usr/local/bin/outil", "/usr/local/bin/ping", "/opt/appli/f",
			"/var/spool/cron/crontabs/alice", "/home/alice/deux", "/home/alice/vide", "/srv/projet/f"} {
			if before[p] == "" {
				t.Errorf("%s absent de l'état de départ", p)
			}
		}
	}
	identity := map[string]bool{"/etc/fstab": true, "/etc/hostname": true, "/etc/machine-id": true}
	accounts := map[string]bool{"/etc/passwd": true, "/etc/group": true, "/etc/shadow": true, "/etc/gshadow": true, "/etc/subuid": true, "/etc/subgid": true}

	// 1. Racine montée à part, numéros et comptes de l'archive.
	sh(`mkdir /cible; for d in bin sbin lib lib64 etc usr var root opt home srv; do [ ! -e /$d ] || cp -a --one-file-system /$d /cible/; done; mkdir -p /cible/dev /cible/run/sshd; mknod /cible/dev/null c 1 3`)
	run("--to", "/cible", "--yes", "--owners", "by-number")
	compare("/cible", func(p string) bool { return identity[p] })
	sh("chroot /cible /usr/sbin/sshd -t; chroot /cible visudo -c; chroot /cible su alice -c 'test -O ~/.ssh/authorized_keys'")

	// 2. La machine elle-même, où alice a un autre numéro ; par nom, sans l'avoir demandé.
	sh(`groupadd -g 1703 projet; useradd -m -u 1700 alice; useradd -m -u 1701 bob`)
	run("--in-place")
	compare("/", func(p string) bool {
		// « parti » n'existe pas ici : son fichier reste à root.
		return identity[p] || accounts[strings.TrimSuffix(p, "-")] || p == "/home/alice/parti"
	})
	if u, err := user.Lookup("alice"); err != nil || u.Uid != "1700" {
		t.Errorf("compte de la machine changé : %+v %v", u, err)
	}
	fi, err := os.Stat("/home/alice/parti")
	if err != nil || fi.Sys().(*syscall.Stat_t).Uid != 0 {
		t.Errorf("fichier d'un compte absent : %v %v", fi, err)
	}
	if s := reports[len(reports)-1].System; s == nil || s.Accounts == 0 {
		t.Errorf("comptes absents non signalés : %+v", s)
	}
	t.Log(sh("mkdir -p /run/sshd; /usr/sbin/sshd -t; visudo -c; service ssh start; service ssh status; service cron start; su alice -c 'cat ~/.ssh/authorized_keys'"))
}

func sortedKeys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// systemSnapshot décrit chaque entrée des dossiers sous root, comptes par nom, ceux des fichiers
// de root : une autre machine les numérote autrement.
func systemSnapshot(t *testing.T, root string, dirs []string) map[string]string {
	t.Helper()
	names := func(file string) map[int]string {
		data, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		out := map[int]string{}
		for _, l := range strings.Split(string(data), "\n") {
			if f := strings.Split(l, ":"); len(f) > 2 {
				n, _ := strconv.Atoi(f[2])
				out[n] = f[0]
			}
		}
		return out
	}
	users, groups := names("etc/passwd"), names("etc/group")
	out := map[string]string{}
	inodes := map[uint64]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel := "/" + strings.TrimPrefix(strings.TrimPrefix(p, root), "/")
			if strings.HasPrefix(rel, "/root/.cache") {
				return fs.SkipDir
			}
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			st := fi.Sys().(*syscall.Stat_t)
			desc := fmt.Sprintf("%v %s:%s", fi.Mode(), users[int(st.Uid)], groups[int(st.Gid)])
			switch {
			case fi.Mode()&os.ModeSymlink != 0:
				target, _ := os.Readlink(p)
				out[rel] = desc + " -> " + target
				return nil
			case fi.Mode().IsRegular():
				var rootDev syscall.Stat_t
				if syscall.Stat(root, &rootDev); rootDev.Dev != st.Dev {
					return nil // monté par Docker (/etc/hosts…)
				}
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				desc += fmt.Sprintf(" %x", md5.Sum(data))
				if st.Nlink > 1 {
					if inodes[st.Ino] == "" {
						inodes[st.Ino] = rel
					}
					desc += " =" + inodes[st.Ino]
				}
			case !fi.IsDir():
				return nil
			}
			// Dans la racine : les ACL y nomment ses comptes.
			acl, err := exec.Command("chroot", root, "getfacl", "-cEp", rel).Output()
			caps, err2 := exec.Command("chroot", root, "/sbin/getcap", rel).Output()
			if err := errors.Join(err, err2); err != nil {
				return err
			}
			_, c, _ := strings.Cut(string(caps), " ")
			out[rel] = desc + " " + strings.ReplaceAll(strings.TrimSpace(string(acl)), "\n", ",") + " " + strings.TrimSpace(c)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

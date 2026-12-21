package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/procs"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/vss"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// fakeSnapshots est un faux preneur de clichés : chaque jeu copie le dossier du banc
// dans cliche<N> (un vrai instantané : ce qui change ensuite dans la source n'y est
// pas) et note chaque création et libération.
type fakeSnapshots struct {
	mu     sync.Mutex
	root   string // « volume » unique du banc
	err    error  // erreur de Create ; nil : succès
	after  func() // appelé après chaque création (la source change ensuite)
	n      int
	events []string
}

func (f *fakeSnapshots) note(e string) {
	f.mu.Lock()
	f.events = append(f.events, e)
	f.mu.Unlock()
}

func (f *fakeSnapshots) Events() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.events...)
}

func (f *fakeSnapshots) Create(_ context.Context, volumes []string, timeout time.Duration) (vss.Set, error) {
	if f.err != nil {
		f.note("échec")
		return nil, f.err
	}
	f.mu.Lock()
	f.n++
	n := f.n
	f.mu.Unlock()
	dev := filepath.Join(f.root, fmt.Sprintf("cliche%d", n))
	err := filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // fichier d'état temporaire déjà renommé
		}
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(f.root, p)
		// Les fichiers temporaires de state.WriteAtomic s'écrivent pendant la copie
		// (verrouillés sous Windows) : un vrai cliché les fige, la copie les ignore.
		if strings.HasPrefix(d.Name(), ".state-") {
			return nil
		}
		if strings.HasPrefix(rel, "cliche") || strings.HasPrefix(rel, "logs") || strings.HasPrefix(rel, "staging") {
			return fs.SkipDir
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dev, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dev, rel), b, 0o644)
	})
	if err != nil {
		return nil, err
	}
	f.note(fmt.Sprintf("création %d %v", n, volumes))
	if f.after != nil {
		f.after()
	}
	return &fakeSet{f: f, n: n, snap: vss.Snapshot{Volume: f.root + "/", Device: dev}}, nil
}

type fakeSet struct {
	f        *fakeSnapshots
	n        int
	snap     vss.Snapshot
	released bool
}

func (s *fakeSet) Snapshot(volume string) (vss.Snapshot, bool) {
	return s.snap, filepath.Clean(volume) == filepath.Clean(s.snap.Volume)
}

func (s *fakeSet) Release() error {
	if !s.released {
		s.released = true
		s.f.note(fmt.Sprintf("libération %d", s.n))
	}
	return nil
}

// vssBench : banc avec clichés activés, un seul volume (le dossier du banc).
func vssBench(t *testing.T) (*bench, *fakeSnapshots) {
	b := newBench(t)
	b.cfg.VSS = &config.VSS{Enabled: true}
	fs := &fakeSnapshots{root: b.dir}
	b.snaps = fs
	b.volumeOf = func(p string) (vss.Volume, error) {
		if !strings.HasPrefix(p, b.dir) {
			return vss.Volume{}, errors.New("hors du banc")
		}
		return vss.Volume{Mount: b.dir + "/", FileSystem: "NTFS"}, nil
	}
	return b, fs
}

func (b *bench) jobLog(st state.Status, id string) string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.dir, "logs", "runs", st.RunID, id+".log"))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

// La source est lue dans le cliché pour le garde-fou, la simulation et la
// synchronisation ; journal, failed_files et bilan gardent le chemin d'origine.
func TestSnapshotIsReadAndPathsAreMapped(t *testing.T) {
	b, fs := vssBench(t)
	read := filepath.Join(b.dir, "cliche1", "E")
	b.aws.behave["DATA"] = func(dry bool, n int) (string, int) {
		if dry {
			return "", 0
		}
		return "upload: " + filepath.Join(read, "Compta", "f1.txt") + " to s3://acme-srv01/DATA/Compta/f1.txt\n" +
			"upload failed: " + filepath.Join(read, "Compta", "f2.txt") + " to s3://acme-srv01/DATA/Compta/f2.txt [Errno 5] Input/output error\n", 1
	}
	st := b.run(context.Background(), Options{})

	for c, list := range b.aws.args {
		if c.dest == "DATA" {
			for _, a := range list {
				if a[2] != read {
					t.Errorf("aws doit lire le cliché %s, reçu %s", read, a[2])
				}
			}
		}
	}
	data := b.job(st, "data")
	if data.Snapshot != state.SnapshotVSS || data.SnapshotError != "" {
		t.Errorf("bilan du job : snapshot %q, erreur %q", data.Snapshot, data.SnapshotError)
	}
	want := filepath.Join(b.data, "Compta", "f2.txt")
	if !slices.Contains(data.FailedFiles, want) {
		t.Errorf("failed_files doit citer le chemin d'origine %s : %v", want, data.FailedFiles)
	}
	log := b.jobLog(st, "data")
	if !strings.Contains(log, "upload: "+filepath.Join(b.data, "Compta", "f1.txt")) {
		t.Errorf("journal du job : chemin d'origine attendu :\n%s", log)
	}
	if strings.Contains(log, filepath.Join(read, "Compta")) {
		t.Errorf("la sortie de aws doit être ramenée au chemin d'origine :\n%s", log)
	}
	if st.Phases == nil || st.Phases.SnapshotS < 0 {
		t.Errorf("phases.snapshot_s attendu : %+v", st.Phases)
	}
	ev := fs.Events()
	if len(ev) != 4 || !strings.HasPrefix(ev[0], "création 1") || ev[1] != "libération 1" ||
		!strings.HasPrefix(ev[2], "création 2") || ev[3] != "libération 2" {
		t.Errorf("un jeu pour data, libéré après lui, puis un jeu pour outlook (après la pré-tâche) : %v", ev)
	}
}

// Les jobs qui attendent une pré-tâche reçoivent un second jeu, pris une fois la
// pré-tâche finie : leur cliché est pris Outlook fermé.
func TestDependentJobsGetASecondSetAfterPreTask(t *testing.T) {
	b, fs := vssBench(t)
	b.procs.running = []procs.Process{{PID: 4242, Name: "OUTLOOK.EXE", Session: 2}}
	var atClose []string
	b.onSleep = func() { atClose = append(atClose, fs.Events()...) } // préavis avant fermeture
	st := b.run(context.Background(), Options{})
	if st.Result != state.ResultOK {
		t.Fatalf("résultat %s : %+v", st.Result, st)
	}
	ol := b.job(st, "outlook")
	if ol.Snapshot != state.SnapshotVSS {
		t.Errorf("outlook : snapshot %q", ol.Snapshot)
	}
	for _, e := range atClose {
		if strings.HasPrefix(e, "création 2") {
			t.Errorf("le second jeu ne doit pas précéder la pré-tâche : %v", atClose)
		}
	}
	for c, list := range b.aws.args {
		if c.dest == "C/alice/Outlook" && list[0][2] != filepath.Join(b.dir, "cliche2", "Users", "alice", "Outlook") {
			t.Errorf("outlook doit lire le second jeu : %s", list[0][2])
		}
	}
}

// Cliché impossible, read_live (défaut) : lecture directe, job en avertissement qui dit
// pourquoi.
func TestSnapshotFailureReadsLiveWithWarning(t *testing.T) {
	b, fs := vssBench(t)
	fs.err = errors.New("service VSS désactivé")
	st := b.run(context.Background(), Options{})
	data := b.job(st, "data")
	if data.Result != state.ResultWarning || !strings.Contains(data.Message, "cliché impossible : service VSS désactivé ; lecture directe") {
		t.Errorf("bilan : %+v", data)
	}
	if data.Snapshot != state.SnapshotLive || data.SnapshotError != "service VSS désactivé" {
		t.Errorf("snapshot %q, erreur %q", data.Snapshot, data.SnapshotError)
	}
	for c, list := range b.aws.args {
		if c.dest == "DATA" && list[0][2] != b.data {
			t.Errorf("lecture directe attendue : %s", list[0][2])
		}
	}
	if st.ExitCode != ExitWarning {
		t.Errorf("code %d", st.ExitCode)
	}
}

// Cliché impossible, on_failure: error : le job finit en erreur sans rien envoyer.
func TestSnapshotFailureIsAnErrorWhenAsked(t *testing.T) {
	b, fs := vssBench(t)
	b.cfg.VSS.OnFailure = config.VSSError
	fs.err = errors.New("délai dépassé")
	st := b.run(context.Background(), Options{})
	data := b.job(st, "data")
	if data.Result != state.ResultError || data.Message != "cliché impossible : délai dépassé" {
		t.Errorf("bilan : %+v", data)
	}
	if b.aws.dry("DATA")+b.aws.real("DATA") != 0 {
		t.Errorf("aws ne doit pas être lancé : %v", b.aws.calls)
	}
	if st.ExitCode != ExitError {
		t.Errorf("code %d", st.ExitCode)
	}
}

// Le jeu reste jusqu'à la dernière tentative du dernier job qui le lit.
func TestSnapshotReleasedAfterLastAttempt(t *testing.T) {
	b, fs := vssBench(t)
	var seen [][]string
	b.aws.behave["DATA"] = func(dry bool, n int) (string, int) {
		seen = append(seen, fs.Events())
		if !dry && n < 2 {
			return "upload failed: connection reset\n", 1
		}
		return "", 0
	}
	st := b.run(context.Background(), Options{})
	if b.aws.real("DATA") != 3 || b.job(st, "data").Result != state.ResultOK {
		t.Fatalf("3 tentatives attendues : %d, %+v", b.aws.real("DATA"), b.job(st, "data"))
	}
	for _, ev := range seen {
		if slices.Contains(ev, "libération 1") {
			t.Fatalf("jeu libéré avant la dernière tentative : %v", ev)
		}
	}
	if !slices.Contains(fs.Events(), "libération 1") {
		t.Errorf("jeu non libéré : %v", fs.Events())
	}
}

// vss: false : le job lit en direct, sans cliché ni avertissement.
func TestJobOptOutReadsLive(t *testing.T) {
	b, fs := vssBench(t)
	off := false
	b.cfg.Jobs[0].VSS = &off
	st := b.run(context.Background(), Options{})
	data := b.job(st, "data")
	if data.Snapshot != state.SnapshotLive || data.Result != state.ResultOK {
		t.Errorf("bilan : %+v", data)
	}
	ev := fs.Events()
	if len(ev) != 2 || !strings.HasPrefix(ev[0], "création 1") {
		t.Errorf("un seul jeu (outlook) attendu : %v", ev)
	}
}

// Partage réseau, clé USB : lecture directe sans avertissement.
func TestIneligibleVolumeReadsLiveSilently(t *testing.T) {
	b, fs := vssBench(t)
	b.volumeOf = func(p string) (vss.Volume, error) {
		return vss.Volume{Mount: b.dir + "/", FileSystem: "exFAT"}, nil
	}
	st := b.run(context.Background(), Options{})
	if st.Result != state.ResultOK || b.job(st, "data").Snapshot != state.SnapshotLive {
		t.Errorf("bilan : %s %+v", st.Result, b.job(st, "data"))
	}
	if len(fs.Events()) != 0 {
		t.Errorf("aucun cliché attendu : %v", fs.Events())
	}
}

// Sans section vss, rien ne change : ni cliché ni champ snapshot.
func TestNoVSSSectionChangesNothing(t *testing.T) {
	b := newBench(t)
	st := b.run(context.Background(), Options{})
	if j := b.job(st, "data"); j.Snapshot != "" || j.SnapshotError != "" {
		t.Errorf("bilan : %+v", j)
	}
	if st.Phases.SnapshotS != 0 {
		t.Errorf("snapshot_s : %v", st.Phases.SnapshotS)
	}
}

// Le garde-fou compte le cliché : la source vidée après le cliché ne bloque rien, et
// n'est pas propagée.
func TestGuardCountsTheSnapshot(t *testing.T) {
	b, fs := vssBench(t)
	b.aws.behave["DATA"] = func(dry bool, n int) (string, int) {
		if dry && n == 0 {
			// Le logiciel vide son dossier pendant la simulation.
			os.RemoveAll(filepath.Join(b.data, "Compta"))
		}
		return "", 0
	}
	st := b.run(context.Background(), Options{})
	if data := b.job(st, "data"); data.Result != state.ResultOK {
		t.Errorf("le cliché reste complet, le garde-fou ne doit pas bloquer : %+v (%v)", data, fs.Events())
	}
}

func TestLineMapperKeepsSplitLines(t *testing.T) {
	var out strings.Builder
	m := newLineMapper(&out, func(s string) string { return strings.ReplaceAll(s, "CLICHE", "E:") })
	m.Write([]byte("upload: CLI"))
	m.Write([]byte("CHE\\a to b\nfin sans retour CLICHE"))
	m.Flush()
	if got := out.String(); got != "upload: E:\\a to b\nfin sans retour E:" {
		t.Errorf("%q", got)
	}
}

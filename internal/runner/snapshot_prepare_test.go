package runner

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/E-C-G/kura-agent/internal/procs"
	"github.com/E-C-G/kura-agent/internal/state"
)

// zipNames liste l'archive de la préparation courrier au moment où aws l'envoie.
func zipNames(b *bench, names *[]string) {
	b.aws.behave["COURRIER"] = func(dry bool, n int) (string, int) {
		if dry {
			return "", 0
		}
		zr, err := zip.OpenReader(filepath.Join(b.dir, "staging", "courrier", "courrier.zip"))
		if err != nil {
			return "", 0
		}
		defer zr.Close()
		for _, f := range zr.File {
			*names = append(*names, f.Name)
		}
		return "", 0
	}
}

// Lot 2 : la préparation zip lit sa source dans le jeu pris avant les préparations,
// partagé avec les jobs qui démarrent en même temps : ce qui change après le cliché
// n'entre pas dans l'archive.
func TestPrepareReadsTheSnapshot(t *testing.T) {
	b, fs := vssBench(t)
	withPrepare(b, "")
	pst := filepath.Join(b.outlook, "alice.pst")
	fs.after = func() {
		if fs.n == 1 {
			os.Remove(pst) // le logiciel supprime son fichier juste après le cliché
		}
	}
	var names []string
	zipNames(b, &names)
	st := b.run(context.Background(), Options{})
	p := st.Prepares[0]
	if p.Result != state.ResultOK || p.Snapshot != state.SnapshotVSS {
		t.Fatalf("préparation : %+v", p)
	}
	if !slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, "alice.pst") }) {
		t.Errorf("l'archive doit venir du cliché (alice.pst présent) : %v", names)
	}
	ev := fs.Events()
	if len(ev) == 0 || !strings.HasPrefix(ev[0], "création 1") {
		t.Fatalf("événements : %v", ev)
	}
	// data et la préparation partagent le premier jeu ; outlook (pré-tâche) a le second.
	creations := 0
	for _, e := range ev {
		if strings.HasPrefix(e, "création") {
			creations++
		}
	}
	if creations != 2 {
		t.Errorf("deux jeux attendus (préparation et data, puis outlook) : %v", ev)
	}
	if b.job(st, "courrier").Snapshot != state.SnapshotLive {
		t.Errorf("le job qui envoie la préparation lit la zone de préparation en direct : %+v", b.job(st, "courrier"))
	}
}

// Une préparation qui attend une pré-tâche lit le second jeu, pris Outlook fermé.
func TestPrepareAfterPreTaskReadsSecondSet(t *testing.T) {
	b, fs := vssBench(t)
	withPrepare(b, "outlook.exe")
	b.procs.running = []procs.Process{{PID: 4242, Name: "OUTLOOK.EXE", Session: 2}}
	st := b.run(context.Background(), Options{JobIDs: []string{"courrier"}})
	if p := st.Prepares[0]; p.Result != state.ResultOK || p.Snapshot != state.SnapshotVSS {
		t.Fatalf("préparation : %+v (%v)", p, fs.Events())
	}
	if len(b.procs.killed) != 1 {
		t.Fatalf("Outlook doit être fermé avant : %v", b.procs.killed)
	}
	if ev := fs.Events(); len(ev) != 2 || !strings.HasPrefix(ev[0], "création 1") {
		t.Errorf("un seul jeu, après la pré-tâche : %v", ev)
	}
}

// Les dossiers de l'agent sous la source ne partent jamais dans l'archive, même lus
// dans le cliché (où leur identité de fichier diffère).
func TestPrepareSnapshotStillExcludesAgentDirs(t *testing.T) {
	b, _ := vssBench(t)
	withPrepare(b, "")
	agent := filepath.Join(b.outlook, "KuraData")
	mk(t, filepath.Join(agent, "vault", "secret.bin"))
	b.agentDirs = []string{agent}
	var names []string
	zipNames(b, &names)
	st := b.run(context.Background(), Options{})
	if st.Prepares[0].Result != state.ResultOK {
		t.Fatalf("préparation : %+v", st.Prepares[0])
	}
	for _, n := range names {
		if strings.Contains(n, "KuraData") {
			t.Fatalf("dossier de l'agent archivé depuis le cliché : %v", names)
		}
	}
	if len(names) == 0 {
		t.Fatal("archive vide")
	}
}

// Cliché impossible : la préparation lit en direct et finit en avertissement.
func TestPrepareSnapshotFailureReadsLive(t *testing.T) {
	b, fs := vssBench(t)
	withPrepare(b, "")
	fs.err = errors.New("espace des clichés insuffisant")
	st := b.run(context.Background(), Options{JobIDs: []string{"courrier"}})
	p := st.Prepares[0]
	if p.Result != state.ResultWarning || p.SnapshotError != "espace des clichés insuffisant" ||
		!strings.HasPrefix(p.Message, "cliché impossible : espace des clichés insuffisant ; lecture directe") {
		t.Errorf("préparation : %+v", p)
	}
}

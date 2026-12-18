package runner

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// lockedBench : job data avec locked_files sur Compta/base*, horloge réglable.
func lockedBench(t *testing.T) (*bench, *time.Time) {
	t.Helper()
	b := newBench(t)
	b.cfg.Jobs[0].LockedFiles = &config.LockedFiles{Tolerate: []string{"Compta/base*"}}
	b.cfg.ApplyDefaults()
	if err := b.cfg.Validate(config.ValidateOptions{}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 17, 22, 30, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	return b, &now
}

func (b *bench) lockedLine(rel string) string {
	local := filepath.Join(b.data, filepath.FromSlash(rel))
	return "upload failed: " + local + " to s3://acme-srv01/DATA/" + rel +
		" AWS_ERROR_NO_PERMISSION: User does not have permission to perform the requested action.\n"
}

func (b *bench) lockedState() map[string]*state.LockedEntry {
	b.t.Helper()
	l, err := state.ReadLocked(filepath.Join(b.dir, "locked.json"))
	if err != nil {
		b.t.Fatal(err)
	}
	return l.Jobs["data"]
}

// Logiciel de gestion ouvert : ses fichiers ne s'ouvrent pas, le reste part. Avec locked_files, le
// job est OK, sans nouvelle tentative, et les fichiers sont suivis.
func TestLockedFilesToleratedAndTracked(t *testing.T) {
	b, _ := lockedBench(t)
	b.aws.behave["DATA"] = func(dry bool, n int) (string, int) {
		if dry {
			return "", 0
		}
		return b.lockedLine("Compta/base1.db") + b.lockedLine("Compta/base1.idx"), 1
	}
	b.aws.list = func(prefix string) (string, int) {
		return `["DATA/Compta/base1.db", "DATA/Compta/base1.idx", "DATA/Compta/f1.txt"]`, 0
	}
	st := b.run(context.Background(), Options{})
	j := b.job(st, "data")
	if j.Result != state.ResultOK || st.ExitCode != ExitOK || j.Locked != 2 || !strings.Contains(j.Message, "toléré") {
		t.Fatalf("code %d, job %+v", st.ExitCode, j)
	}
	if n := b.aws.real("DATA"); n != 1 {
		t.Errorf("%d synchronisations : un fichier verrouillé ne justifie pas de nouvelle tentative", n)
	}
	if len(b.sleeps) != 0 {
		t.Errorf("attentes entre tentatives : %v", b.sleeps)
	}
	e := b.lockedState()
	if len(e) != 2 || e["Compta/base1.db"] == nil || e["Compta/base1.db"].InBucket == nil || !*e["Compta/base1.db"].InBucket {
		t.Fatalf("suivi : %+v", e)
	}
	if len(b.aws.listed) != 1 || b.aws.listed[0] != "DATA/Compta/" {
		t.Errorf("une liste par dossier attendue : %v", b.aws.listed)
	}
	// Déjà vérifiés : pas de nouvelle liste à l'exécution suivante.
	b.run(context.Background(), Options{})
	if len(b.aws.listed) != 1 {
		t.Errorf("présence revérifiée : %v", b.aws.listed)
	}
}

// Un fichier verrouillé qui n'a aucune copie dans le bucket : avertissement tout de suite.
func TestLockedFileNeverSavedWarnsAtOnce(t *testing.T) {
	b, _ := lockedBench(t)
	b.aws.behave["DATA"] = func(dry bool, n int) (string, int) {
		if dry {
			return "", 0
		}
		return b.lockedLine("Compta/base2.db"), 1
	}
	b.aws.list = func(string) (string, int) { return `["DATA/Compta/f1.txt"]`, 0 }
	st := b.run(context.Background(), Options{})
	j := b.job(st, "data")
	if j.Result != state.ResultWarning || st.ExitCode != ExitWarning ||
		!strings.Contains(j.Message, "sans aucune copie") || !strings.Contains(j.Message, "Compta/base2.db") {
		t.Fatalf("code %d, job %+v", st.ExitCode, j)
	}
}

// Liste du bucket en échec : la question reste ouverte, pas d'alerte inventée.
func TestLockedFileBucketCheckFailureIsRetriedLater(t *testing.T) {
	b, _ := lockedBench(t)
	b.aws.behave["DATA"] = func(dry bool, n int) (string, int) {
		if dry {
			return "", 0
		}
		return b.lockedLine("Compta/base1.db"), 1
	}
	b.aws.list = func(string) (string, int) { return "Could not connect to the endpoint URL\n", 255 }
	if j := b.job(b.run(context.Background(), Options{}), "data"); j.Result != state.ResultOK {
		t.Fatalf("job %+v", j)
	}
	if e := b.lockedState()["Compta/base1.db"]; e == nil || e.InBucket != nil {
		t.Fatalf("suivi : %+v", e)
	}
	b.aws.list = nil // « null » : aucune copie
	if j := b.job(b.run(context.Background(), Options{}), "data"); j.Result != state.ResultWarning {
		t.Fatalf("seconde exécution : %+v", j)
	}
}

// Rappel passé remind_after, puis fin du suivi quand le fichier part.
func TestLockedFileReminderThenCleared(t *testing.T) {
	b, now := lockedBench(t)
	locked := true
	b.aws.behave["DATA"] = func(dry bool, n int) (string, int) {
		if dry || !locked {
			return "", 0
		}
		return b.lockedLine("Compta/base1.db"), 1
	}
	b.aws.list = func(string) (string, int) { return `["DATA/Compta/base1.db"]`, 0 }
	first := *now
	for d := 0; d < 7; d++ {
		*now = first.Add(time.Duration(d) * 24 * time.Hour)
		if j := b.job(b.run(context.Background(), Options{}), "data"); j.Result != state.ResultOK {
			t.Fatalf("jour %d : %+v", d, j)
		}
	}
	*now = first.Add(7 * 24 * time.Hour)
	j := b.job(b.run(context.Background(), Options{}), "data")
	if j.Result != state.ResultWarning || !strings.Contains(j.Message, "depuis plus de 7 j") {
		t.Fatalf("rappel attendu : %+v", j)
	}
	if e := b.lockedState()["Compta/base1.db"]; e == nil || !e.Since.Equal(first) {
		t.Fatalf("date du premier échec perdue : %+v", e)
	}
	locked = false
	*now = first.Add(8 * 24 * time.Hour)
	j = b.job(b.run(context.Background(), Options{}), "data")
	if j.Result != state.ResultOK || j.Locked != 0 || len(b.lockedState()) != 0 {
		t.Fatalf("fichier parti, suivi attendu vide : %+v, %+v", j, b.lockedState())
	}
}

// Ce que locked_files ne tolère jamais : un fichier hors des motifs, un refus du bucket,
// trop de fichiers d'un coup.
func TestLockedFilesNeverHideRealFailures(t *testing.T) {
	cases := map[string]struct {
		out  func(b *bench) string
		max  int
		want string
	}{
		"hors des motifs": {out: func(b *bench) string { return b.lockedLine("Compta/autre.db") }, want: state.ResultError},
		"refus du bucket": {out: func(b *bench) string {
			return b.lockedLine("Compta/base1.db") + "upload failed: " + filepath.Join(b.data, "Compta", "f1.txt") +
				" to s3://acme-srv01/DATA/Compta/f1.txt An error occurred (AccessDenied) when calling the PutObject operation: Access Denied\n"
		}, want: state.ResultError},
		"trop de fichiers": {out: func(b *bench) string {
			return b.lockedLine("Compta/base1.db") + b.lockedLine("Compta/base2.db") + b.lockedLine("Compta/base3.db")
		}, max: 2, want: state.ResultError},
		"illisible hors des motifs": {out: func(b *bench) string {
			return b.lockedLine("Compta/base1.db") +
				"warning: Skipping file " + filepath.Join(b.data, "Compta", "~$x.xlsx") + ". File/Directory is not readable.\n"
		}, want: state.ResultWarning},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b, _ := lockedBench(t)
			if c.max > 0 {
				b.cfg.Jobs[0].LockedFiles.MaxFiles = c.max
			}
			code := 1
			if c.want == state.ResultWarning {
				code = 2
			}
			b.aws.behave["DATA"] = func(dry bool, n int) (string, int) {
				if dry {
					return "", 0
				}
				return c.out(b), code
			}
			b.aws.list = func(string) (string, int) { return `["DATA/Compta/base1.db"]`, 0 }
			j := b.job(b.run(context.Background(), Options{}), "data")
			if j.Result != c.want {
				t.Fatalf("résultat %s, attendu %s : %+v", j.Result, c.want, j)
			}
		})
	}
}

// Sans locked_files, rien ne change : un fichier verrouillé en code 1 est une erreur,
// retentée.
func TestLockedFilesWithoutConfigUnchanged(t *testing.T) {
	b := newBench(t)
	b.aws.behave["DATA"] = func(dry bool, n int) (string, int) {
		if dry {
			return "", 0
		}
		return b.lockedLine("Compta/base1.db"), 1
	}
	j := b.job(b.run(context.Background(), Options{}), "data")
	if j.Result != state.ResultError || b.aws.real("DATA") != 3 {
		t.Fatalf("job %+v, %d synchronisations", j, b.aws.real("DATA"))
	}
	if len(b.aws.listed) != 0 {
		t.Errorf("liste du bucket sans locked_files : %v", b.aws.listed)
	}
}

// La simulation ne touche pas au suivi.
func TestLockedFilesDryRunLeavesStateAlone(t *testing.T) {
	b, _ := lockedBench(t)
	b.run(context.Background(), Options{DryRun: true})
	if len(b.aws.listed) != 0 || len(b.lockedState()) != 0 {
		t.Fatalf("simulation : listes %v, suivi %+v", b.aws.listed, b.lockedState())
	}
}

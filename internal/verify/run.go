package verify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/internal/restore"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// download lit l'échantillon dans le dossier du test (8 fichiers à la fois, par le code
// de restore : fichier temporaire, écriture par os.Root, aucun écrasement, taille et
// empreinte du bucket contrôlées).
func (t *test) download(ctx context.Context, b Bucket, dest *restore.Dest) {
	var todo []restore.Item
	byOut := map[string]*item{}
	for _, it := range t.items {
		if it.cap {
			continue
		}
		todo = append(todo, restore.Item{File: it.file, Out: it.out})
		byOut[it.out] = it
	}
	restore.MarkConflicts(todo, t.d.FoldCase)
	restore.RestoreWith(ctx, b, dest, todo, restore.Options{Workers: t.d.Workers}, func(o restore.Outcome) {
		it := byOut[o.Item.Out]
		switch {
		case o.Refused:
			it.status, it.detail = fileNotTested, "nom refusé : "+o.Item.Problem
		case o.Err == nil:
			it.got = true
		case errors.Is(o.Err, restore.ErrAltered):
			it.status, it.detail = fileDifferent, o.Err.Error()
		case errors.Is(o.Err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded):
			it.status, it.detail = fileNotTested, "durée maximale du test atteinte"
		case ctx.Err() != nil:
			it.status, it.detail = fileNotTested, "test annulé"
		default:
			it.status, it.detail = fileBroken, o.Err.Error()
		}
	})
	for _, it := range t.items {
		if it.got {
			jr := &t.res.Jobs[it.job]
			jr.Files++
			jr.Bytes += it.file.Version.Size
			t.res.Files++
			t.res.Bytes += it.file.Version.Size
		}
	}
}

// checkFiles : empreinte de chaque copie comparée à l'ETag de sa version (une partie, ou
// parties de 8 Mio), puis, pour un job de fichiers, au fichier du poste s'il n'a pas
// changé depuis l'envoi.
func (t *test) checkFiles(ctx context.Context, dest *restore.Dest) {
	sources := map[int]*os.Root{}
	defer func() {
		for _, r := range sources {
			if r != nil {
				r.Close()
			}
		}
	}()
	for _, it := range t.items {
		if !it.got {
			continue
		}
		jr := &t.res.Jobs[it.job]
		same, comparable, err := dest.MatchETag(it.out, it.file.Version)
		switch {
		case err != nil:
			it.got, it.status, it.detail = false, fileBroken, "copie illisible : "+err.Error()
			continue
		case !comparable:
			jr.ETagUnchecked++
		case !same:
			it.got, it.status, it.detail = false, fileDifferent, "empreinte différente de l'ETag du bucket"
			continue
		default:
			jr.ETagOK++
		}
		it.status = fileOK
		j := t.jobs[it.job]
		if j.Prepare != "" || ctx.Err() != nil {
			continue
		}
		root, ok := sources[it.job]
		if !ok {
			root, _ = os.OpenRoot(j.Source)
			sources[it.job] = root
		}
		if root == nil {
			continue
		}
		switch compareSource(root, it.file) {
		case sourceSame:
			jr.SourceOK++
			it.detail = "identique à la source"
		case sourceChanged:
			jr.SourceChanged++
		case sourceDifferent:
			jr.SourceDifferent++
			it.detail = "différent de la source, à date et taille égales"
		}
	}
}

const (
	sourceSkipped = iota
	sourceSame
	sourceChanged
	sourceDifferent
)

// compareSource compare la version au fichier du poste quand il n'a pas changé depuis
// l'envoi (même taille, pas modifié après la version) : sinon la synchronisation suivante
// l'enverra, et il n'est pas comparé. Jamais de lien suivi.
func compareSource(root *os.Root, f restore.File) int {
	rel := filepath.FromSlash(f.Rel)
	fi, err := root.Lstat(rel)
	if err != nil || !fi.Mode().IsRegular() {
		return sourceSkipped
	}
	if fi.Size() != f.Version.Size || fi.ModTime().After(f.Version.LastModified) {
		return sourceChanged
	}
	h, err := root.Open(rel)
	if err != nil {
		return sourceSkipped
	}
	defer h.Close()
	if st, err := h.Stat(); err != nil || !os.SameFile(fi, st) {
		return sourceSkipped
	}
	same, comparable, err := restore.MatchETag(h, f.Version.Size, f.Version.ETag)
	switch {
	case err != nil || !comparable:
		return sourceSkipped
	case same:
		return sourceSame
	}
	return sourceDifferent
}

// checkKind : contrôle d'un résultat de préparation, selon son type.
type checkKind struct {
	typ  string // Check.Type
	name string // PrepareResult.Check
	ext  string // fichiers contrôlés
}

func kindOf(cfg *config.Config, p config.Prepare) checkKind {
	switch p.Type {
	case config.PrepareZip:
		return checkKind{"zip", "crc", ".zip"}
	case config.PrepareDocker:
		return checkKind{"docker_tar", "tar", ".tar.gz"}
	case config.PrepareGPG:
		return checkKind{"gpg", "list_packets", ".gpg"}
	case config.PrepareAge:
		return checkKind{"age", "header", ".age"}
	case config.PrepareDBExport:
		switch p.Engine {
		case config.EnginePostgreSQL:
			return checkKind{"pg_dump", "pg_restore_list", ".dump"}
		case config.EngineMySQL:
			return checkKind{"mysql_dump", "dump_completed", ".sql.gz"}
		case config.EngineSQLServer:
			return checkKind{"sqlserver_bak", "restore_verifyonly", ".bak"}
		}
	}
	return checkKind{}
}

// fileCheck : résultat du contrôle d'un fichier.
type fileCheck struct {
	result  string
	entries int
	msg     string
}

// checkPrepares contrôle chaque résultat de préparation relu, selon son type.
func (t *test) checkPrepares(ctx context.Context) {
	root, err := os.OpenRoot(t.dir)
	if err != nil {
		return
	}
	defer root.Close()
	for i, j := range t.jobs {
		if j.Prepare == "" {
			continue
		}
		p, ok := t.cfg.PrepareByID(j.Prepare)
		if !ok {
			continue
		}
		jr := &t.res.Jobs[i]
		k := kindOf(t.cfg, p)
		pr := PrepareResult{ID: p.ID, Type: p.Type, Engine: p.Engine, Input: p.Input, Result: ResultOK, Check: k.name}
		agg := Check{Type: k.typ, Result: CheckOK}
		if p.Type == config.PrepareGPG || p.Type == config.PrepareAge {
			agg.Result, pr.Check = CheckStructureOnly, CheckStructureOnly
		}
		var gv *prepare.GPGVerifier
		var gvErr error
		if p.Type == config.PrepareGPG {
			gv, gvErr = prepare.NewGPGVerifier(ctx, t.d.Exec, t.cfg, p, t.dir, t.toolLog())
			if gv != nil {
				defer gv.Close()
			}
		}
		globals := false
		for _, it := range t.items {
			if it.job != i {
				continue
			}
			if path.Base(it.file.Rel) == "globals.sql" {
				globals = true
			}
			if !it.got || !strings.HasSuffix(strings.ToLower(it.file.Rel), k.ext) {
				continue
			}
			fc := t.checkOne(ctx, root, p, k, it, gv, gvErr)
			agg.Files++
			agg.Entries += fc.entries
			pr.Files++
			switch fc.result {
			case CheckFailed:
				it.status, it.detail = fileBroken, fc.msg
				agg.Result, agg.Message = CheckFailed, fc.msg
			case CheckNotTested:
				it.detail = "contrôle impossible : " + fc.msg
				if agg.Result != CheckFailed {
					agg.Result, agg.Message = CheckNotTested, fc.msg
				}
			default:
				if fc.msg != "" {
					it.detail = fc.msg
				}
			}
		}
		if p.Type == config.PrepareDBExport && p.Engine == config.EnginePostgreSQL && !globals && jr.TotalFiles > 0 {
			agg.Result, agg.Message = CheckFailed, "globals.sql absent (rôles et tablespaces)"
		}
		if in, ok := t.cfg.PrepareByID(p.Input); ok && in.Type == config.PrepareSystem && jr.TotalFiles > 0 {
			want := []string{prepare.SystemArchive + k.ext, prepare.SystemInfoFile + k.ext}
			if len(in.Manifest) > 0 {
				want = append(want, prepare.SystemRightsFile+k.ext)
			}
			if gone := missingFiles(t.states[i], want...); len(gone) > 0 {
				agg.Result, agg.Message = CheckFailed, strings.Join(gone, ", ")+" absent (archive du système incomplète)"
			}
		}
		if agg.Files == 0 && agg.Result != CheckFailed {
			agg.Result, agg.Message = CheckNotTested, "aucun fichier "+k.ext+" relu"
		}
		switch agg.Result {
		case CheckFailed:
			pr.Result, pr.Message = ResultFailed, agg.Message
		case CheckNotTested:
			pr.Result, pr.Message = ResultPartial, agg.Message
		}
		jr.Checks = append(jr.Checks, agg)
		t.res.Prepares = append(t.res.Prepares, pr)
	}
}

// missingFiles : noms absents de l'état d'un job dans le bucket.
func missingFiles(files []restore.File, names ...string) []string {
	have := map[string]bool{}
	for _, f := range files {
		have[f.Rel] = true
	}
	var out []string
	for _, n := range names {
		if !have[n] {
			out = append(out, n)
		}
	}
	return out
}

// checkOne contrôle un fichier de résultat de préparation.
func (t *test) checkOne(ctx context.Context, root *os.Root, p config.Prepare, k checkKind, it *item,
	gv *prepare.GPGVerifier, gvErr error) fileCheck {
	rel := filepath.FromSlash(it.out)
	abs := filepath.Join(t.dir, rel)
	f, err := root.Open(rel)
	if err != nil {
		return fileCheck{result: CheckFailed, msg: "copie illisible : " + err.Error()}
	}
	defer f.Close()
	size := it.file.Version.Size
	failed := func(err error) fileCheck { return fileCheck{result: CheckFailed, msg: err.Error()} }
	tool := func(err error) fileCheck {
		switch {
		case err == nil:
			return fileCheck{result: CheckOK}
		case errors.Is(err, prepare.ErrToolMissing), ctx.Err() != nil:
			return fileCheck{result: CheckNotTested, msg: err.Error()}
		}
		return failed(err)
	}
	switch k.typ {
	case "zip":
		n, err := checkZip(f, size)
		if err != nil {
			return failed(err)
		}
		if _, err := prepare.Verify7Zip(ctx, t.d.Exec, t.cfg, abs, t.dir, t.toolLog()); err != nil {
			fc := tool(err)
			fc.entries = n
			return fc
		}
		return fileCheck{result: CheckOK, entries: n}
	case "docker_tar":
		n, err := checkTarGz(f)
		if err != nil {
			return failed(err)
		}
		return fileCheck{result: CheckOK, entries: n}
	case "mysql_dump":
		if err := checkSQLGz(f); err != nil {
			return failed(err)
		}
		return fileCheck{result: CheckOK}
	case "pg_dump":
		if err := checkPGDumpHeader(f); err != nil {
			return failed(err)
		}
		return tool(prepare.VerifyPGDump(ctx, t.d.Exec, t.cfg, abs, t.dir, t.toolLog()))
	case "sqlserver_bak":
		if runtime.GOOS != "windows" && !t.d.Windows {
			return fileCheck{result: CheckNotTested, msg: "RESTORE VERIFYONLY : Windows seulement"}
		}
		return tool(prepare.VerifySQLServer(ctx, t.d.Exec, t.cfg, p, abs, t.dir, t.d.Secret, t.toolLog()))
	case "age":
		if err := checkAge(f, size, len(t.cfg.RecipientsOf(p))); err != nil {
			return failed(err)
		}
		return fileCheck{result: CheckStructureOnly, msg: "structure seule, contenu non relu"}
	case "gpg":
		if err := checkGPGPackets(f, len(t.cfg.RecipientsOf(p))); err != nil {
			return failed(err)
		}
		switch {
		case gv != nil:
			if err := gv.Check(ctx, abs); err != nil {
				return tool(err)
			}
		case gvErr != nil:
			return fileCheck{result: CheckNotTested, msg: gvErr.Error()}
		}
		return fileCheck{result: CheckStructureOnly, msg: "structure seule, contenu non relu"}
	}
	return fileCheck{result: CheckOK}
}

// freshness : la version la plus récente d'un résultat de préparation doit dater
// d'après la dernière exécution réussie qui l'a envoyé (24 h de marge) ; sinon une
// préparation sautée plusieurs nuits passerait inaperçue.
func (t *test) freshness() {
	for i, j := range t.jobs {
		if j.Prepare == "" {
			continue
		}
		jr := &t.res.Jobs[i]
		var newest time.Time
		for _, f := range t.states[i] {
			if f.Version.LastModified.After(newest) {
				newest = f.Version.LastModified
			}
		}
		if newest.IsZero() {
			continue
		}
		n := newest
		jr.NewestVersion = &n
		if t.d.StatusErr != nil {
			msg := "fraîcheur non vérifiée : état de la sauvegarde illisible"
			jr.Message = joinMsg(jr.Message, msg)
			t.res.Warnings = append(t.res.Warnings, "job "+j.ID+" : "+msg)
			jr.stale = true
			continue
		}
		if t.d.Status == nil {
			continue
		}
		last, ok := t.d.Status.JobLastSuccess[j.ID]
		if ok && newest.Before(last.Add(-freshnessMargin)) {
			msg := fmt.Sprintf("résultat ancien : dernière version du %s, dernière exécution réussie le %s",
				newest.Local().Format("02/01/2006 15:04"), last.Local().Format("02/01/2006 15:04"))
			jr.Message = joinMsg(jr.Message, msg)
			t.res.Warnings = append(t.res.Warnings, "job "+j.ID+" : "+msg)
			jr.stale = true
		}
	}
}

func joinMsg(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + " ; " + b
}

// cancelled : test annulé (Ctrl+C, arrêt du service).
func (t *test) cancelled(ctx context.Context) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.fail(ExitPartial, "durée maximale du test atteinte ("+t.set.Timeout.String()+")")
		t.res.Result = ResultPartial
		return
	}
	t.fail(ExitCancelled, "test annulé")
	t.res.Result = ResultCancelled
}

// finish : résultat de chaque job, du test, fichiers sur le poste et bilan.
func (t *test) finish(ctx context.Context) {
	r := t.res
	for _, it := range t.items {
		v := it.file.Version
		line := fmt.Sprintf("%s %s version %s du %s, %s", it.status, it.out, v.VersionID,
			v.LastModified.Local().Format("2006-01-02 15:04"), sizeLabel(v.Size))
		if it.detail != "" {
			line += " : " + it.detail
		}
		t.logf("%s", line)
		jr := &r.Jobs[it.job]
		switch it.status {
		case fileDifferent:
			jr.Different++
		case fileBroken:
			jr.Unreadable++
		case fileNotTested:
			if !it.cap {
				jr.NotTested++
			}
		}
	}
	if r.ExitCode == 0 && r.Result == "" {
		worst := ResultOK
		for i := range r.Jobs {
			t.jobResult(&r.Jobs[i])
			worst = worse(worst, r.Jobs[i].Result)
		}
		r.Result = worst
		switch {
		case ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled):
			r.Result, r.ExitCode, r.Message = ResultCancelled, ExitCancelled, "test annulé"
		case worst == ResultFailed:
			r.ExitCode = ExitFailed
		case worst == ResultPartial:
			r.ExitCode = ExitPartial
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			r.Message = joinMsg(r.Message, "durée maximale du test atteinte ("+t.set.Timeout.String()+")")
		}
	}
	r.EndedAt = t.d.Now()
	r.DurationS = r.EndedAt.Sub(r.StartedAt).Seconds()
	if r.Phases.DownloadS > 0 {
		r.ThroughputBps = int64(float64(r.Bytes) / r.Phases.DownloadS)
	}
	t.logf("résultat : %s (code %d)", r.Result, r.ExitCode)
	signed := t.certify()

	if t.d.ResultFile != "" {
		if err := state.WriteAtomic(t.d.ResultFile, r); err != nil {
			t.logf("verify.json non écrit : %v", err)
		}
	}
	if t.d.HistoryFile != "" {
		if err := state.AppendCapped(t.d.HistoryFile, r, HistoryLines); err != nil {
			t.logf("verifications.jsonl non écrit : %v", err)
		}
	}
	if t.d.Reporter != nil && !r.Partial {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		sent := *r
		if r.Certificate != nil {
			c := *r.Certificate
			c.Signed = signed
			sent.Certificate = &c
		}
		if err := t.d.Reporter.Finish(rctx, sent); err != nil {
			t.logf("bilan du test non envoyé : %v", err)
		}
	}
}

// certify : certificat de PRA d'un test complet réussi ou partiel, s'il est demandé
// (EVO-22). Refusé, le test garde son résultat et finit en code ExitCertificate. Renvoie
// le fichier signé, pour le webhook.
func (t *test) certify() json.RawMessage {
	r := t.res
	if !t.opt.Certificate {
		return nil
	}
	if r.Result != ResultOK && r.Result != ResultPartial {
		t.logf("certificat de PRA : aucun, le test est %s", Label(r.Result))
		return nil
	}
	if r.Partial {
		t.logf("certificat de PRA : aucun pour un test limité à certains jobs (--job)")
		return nil
	}
	var ref *CertificateRef
	err := errors.New("clé de signature indisponible")
	if t.d.Certify != nil {
		ref, err = t.d.Certify(*r)
	}
	if err != nil {
		r.CertificateError = err.Error()
		r.ExitCode = ExitCertificate
		t.logf("certificat de PRA refusé : %v", err)
		return nil
	}
	signed := ref.Signed
	ref.Signed = nil
	r.Certificate = ref
	t.logf("certificat de PRA %s : %s (empreinte %s, clé %s)", ref.Number, ref.File, ref.Digest, ref.Key)
	return signed
}

// jobResult : résultat d'un job d'après ses fichiers et ses contrôles.
func (t *test) jobResult(jr *JobResult) {
	var msgs []string
	failed, partial := false, false
	if jr.Different > 0 {
		failed = true
		msgs = append(msgs, fmt.Sprintf("%d fichier(s) différent(s) de leur version", jr.Different))
	}
	if jr.Unreadable > 0 {
		failed = true
		msgs = append(msgs, fmt.Sprintf("%d fichier(s) illisible(s)", jr.Unreadable))
	}
	for _, c := range jr.Checks {
		switch c.Result {
		case CheckFailed:
			failed = true
			msgs = append(msgs, "contrôle "+c.Type+" en échec")
		case CheckNotTested:
			partial = true
			msgs = append(msgs, "contrôle "+c.Type+" impossible")
		}
	}
	if jr.NotTested > 0 {
		partial = true
		msgs = append(msgs, fmt.Sprintf("%d fichier(s) non testé(s)", jr.NotTested))
	}
	if jr.Quarantined > 0 {
		partial = true
		msgs = append(msgs, fmt.Sprintf("%d fichier(s) en quarantaine laissé(s) de côté", jr.Quarantined))
	}
	if jr.SourceDifferent > 0 {
		partial = true
		msgs = append(msgs, fmt.Sprintf("%d fichier(s) différent(s) de la source à date et taille égales", jr.SourceDifferent))
	}
	if jr.stale {
		partial = true
	}
	// Job de fichiers dont l'échantillon ne retient rien (sample_files: 0) : rien n'a été
	// relu, il ne peut pas être « ok ».
	if jr.Prepare == "" && jr.TotalFiles > 0 && jr.Sampled == 0 {
		partial = true
		msgs = append(msgs, fmt.Sprintf("aucun fichier relu sur %d (verify.sample_files: 0)", jr.TotalFiles))
	}
	// Fichiers relus sans qu'aucun soit contrôlé dans son contenu : le job reste ok, mais
	// le dit, pour que « ok » ne se lise pas comme une relecture du contenu.
	structOnly := 0
	for _, c := range jr.Checks {
		if c.Result == CheckStructureOnly {
			structOnly += c.Files
		}
	}
	if jr.Files > 0 && ((jr.ETagOK == 0 && jr.SourceOK == 0) || structOnly >= jr.Files) {
		jr.ContentUnchecked = true
		msgs = append(msgs, "contenu non relu : structure ou taille seule")
	}
	if jr.TotalFiles == 0 && jr.Quarantined == 0 {
		if jr.Prepare != "" {
			failed = true
		} else {
			partial = true
		}
		msgs = append(msgs, "aucun fichier dans le bucket")
	}
	switch {
	case failed:
		jr.Result = ResultFailed
	case partial:
		jr.Result = ResultPartial
	default:
		jr.Result = ResultOK
	}
	if len(msgs) > 0 {
		jr.Message = joinMsg(strings.Join(msgs, ", "), jr.Message)
	}
}

var severity = map[string]int{ResultOK: 0, ResultPartial: 1, ResultFailed: 2, ResultCancelled: 3}

func worse(a, b string) string {
	if severity[b] > severity[a] {
		return b
	}
	return a
}

// ReadLast lit verify.json ; nil, nil sans test enregistré.
func ReadLast(file string) (*Result, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Result
	if err := jsonUnmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%s illisible : %w", filepath.Base(file), err)
	}
	return &r, nil
}

// ReadHistory relit verifications.jsonl (lignes illisibles sautées) ; absent : vide.
func ReadHistory(file string) ([]Result, error) {
	lines, err := state.ReadLines(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Result
	for _, l := range lines {
		var r Result
		if jsonUnmarshal(l, &r) == nil && !r.StartedAt.IsZero() {
			out = append(out, r)
		}
	}
	return out, nil
}

// dueMargin : une sauvegarde planifiée ne finit pas chaque jour à la même minute ; à
// cette marge près, le test suit le même jour de la semaine.
const dueMargin = 2 * time.Hour

// Due : un test planifié est dû (le dernier date de plus de every, à dueMargin près,
// ou aucun).
func Due(last *Result, every time.Duration, now time.Time) bool {
	if every <= 0 {
		return false
	}
	return last == nil || now.Sub(last.StartedAt) >= every-dueMargin
}

func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }

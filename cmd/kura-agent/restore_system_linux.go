package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/E-C-G/kura-agent/internal/lock"
	"github.com/E-C-G/kura-agent/internal/machine"
	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/restore"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/sysrestore"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// restore --system (EVO-24) : remonte la machine depuis l'archive du système, puis les
// données de /home et /srv par leur job, puis leurs droits par le manifeste. Tout est
// téléchargé chiffré et contrôlé en entier avant la première écriture ; le parcours
// s'arrête avant chaque étape qui écrit.

// systemRun : une restauration du système en cours.
type systemRun struct {
	o              systemOptions
	d              restoreDeps
	cfg            *config.Config
	b              restoreBucket
	stdout, stderr io.Writer
	log            io.Writer

	info     prepare.SystemInfo
	archive  *sysrestore.Archive
	manifest *sysrestore.Manifest // nil : pas de manifeste dans cette sauvegarde
	target   *sysrestore.Target   // nil : --list seul, ou --to vers un dossier absent
	dir      string               // racine de la cible
}

// systemFiles : fichiers de la sauvegarde, avant .age.
var systemFiles = []string{prepare.SystemInfoFile, prepare.SystemArchive, prepare.SystemRightsFile}

// findSystem : préparation system demandée et job qui envoie son chiffré.
func findSystem(cfg *config.Config, id string) (config.Job, error) {
	var found []string
	var job config.Job
	for _, pr := range cfg.Prepare {
		if pr.Type != config.PrepareSystem || id != "" && pr.ID != id {
			continue
		}
		for _, enc := range cfg.Prepare {
			if enc.Type != config.PrepareAge || enc.Input != pr.ID {
				continue
			}
			for _, j := range cfg.Jobs {
				if j.Prepare == enc.ID {
					found, job = append(found, pr.ID), j
				}
			}
		}
	}
	switch {
	case len(found) == 1:
		return job, nil
	case len(found) > 1:
		return job, fmt.Errorf("plusieurs archives du système dans la configuration (%s) : indiquer laquelle, restore --system ID", strings.Join(found, ", "))
	case id != "":
		return job, fmt.Errorf("%s : aucune préparation system de ce nom, chiffrée et envoyée par un job", id)
	}
	return job, errors.New("la configuration n'a pas de préparation system : sur une machine neuve, installer d'abord la configuration de la machine à remonter")
}

func restoreSystem(stdout, stderr io.Writer, d restoreDeps, cfg *config.Config, o systemOptions) int {
	r := &systemRun{o: o, d: d, cfg: cfg, stdout: stdout, stderr: stderr, log: io.Discard}
	job, err := findSystem(cfg, o.id)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRestoreConfig
	}
	writes := !o.list
	switch {
	case writes && o.inPlace && !d.interactive:
		return r.refuse("--system --in-place demande un terminal : le nom de la machine doit y être retapé")
	case writes && !o.yes && !d.interactive:
		return r.refuse("pas de confirmation possible sans terminal : ajouter --yes")
	case o.identity == "" && !d.interactive:
		return r.refuse("clé privée age impossible à demander sans terminal : --identity FICHIER")
	}
	if code := r.openTarget(); code != 0 {
		return code
	}
	defer func() {
		if r.target != nil {
			r.target.Close()
		}
	}()
	if r.b, err = d.bucket(cfg); err != nil {
		fmt.Fprintln(stderr, err)
		return exitRestoreConfig
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	warnRetention(stderr, d.now(), o.at)
	if writes && o.inPlace {
		release, err := d.lock()
		if errors.Is(err, lock.ErrBusy) {
			return r.refuse("une sauvegarde est en cours : relancer la restauration quand elle sera finie")
		}
		if err != nil {
			return r.refuse("verrou de la sauvegarde : %v", err)
		}
		defer release()
	}

	// Contrôles : sauvegarde, clé, contenu, distribution.
	files, code := r.find(ctx, job)
	if code != 0 {
		return code
	}
	ids, err := r.identities()
	if err != nil {
		return r.refuse("%v", err)
	}
	work, err := os.MkdirTemp(existingDir(d.workDir), "restore-system-")
	if err != nil {
		return r.refuse("dossier de travail : %v", err)
	}
	defer os.RemoveAll(work)
	if code := r.load(ctx, work, files, ids); code != 0 {
		return code
	}
	plan, code := r.preview(ctx, job)
	if code != 0 || !writes {
		return code
	}

	// Écriture.
	if code := r.confirmSystem(plan); code != 0 {
		return code
	}
	return r.write(ctx, job)
}

func (r *systemRun) refuse(format string, a ...any) int {
	fmt.Fprintf(r.stderr, "Refusé : "+format+"\n", a...)
	return exitRestoreRefused
}

func existingDir(dir string) string {
	if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
		return dir
	}
	return "" // agent non installé : dossier temporaire du système
}

// openTarget ouvre la machine à remonter, si elle existe déjà.
func (r *systemRun) openTarget() int {
	switch {
	case r.o.inPlace:
		r.dir = r.d.systemRoot
	case r.o.to != "":
		r.dir = filepath.Clean(absLocal(r.o.to, false))
		if r.dir == "/" {
			return r.refuse("--to / est la machine elle-même : --in-place, qui garde les fichiers remplacés et demande le nom de la machine")
		}
		if t, err := restore.Resolve(r.cfg, r.dir, false); err == nil {
			return r.refuse("%s est dans la source du job %s : la copie partirait à la sauvegarde suivante", r.dir, t.Job.ID)
		}
		if _, err := os.Lstat(r.dir); errors.Is(err, fs.ErrNotExist) {
			return 0
		}
	default:
		return 0
	}
	t, err := sysrestore.OpenTarget(r.dir)
	if err != nil {
		return r.refuse("%v", err)
	}
	r.target = t
	return 0
}

// find : versions des fichiers de la sauvegarde à la date demandée.
func (r *systemRun) find(ctx context.Context, job config.Job) (map[string]restore.File, int) {
	t := restore.Target{Job: job, Local: "archive du système", Key: strings.Trim(job.Destination, "/"), Root: true}
	lctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	vs, err := r.b.ListVersions(lctx, t.Prefix())
	if err != nil {
		fmt.Fprintln(r.stderr, err)
		return nil, exitRestoreBucket
	}
	rep := []listReport{{target: t, files: restore.StateAt(vs, t, r.o.at, false)}}
	if code := markQuarantine(r.stderr, r.d, rep, r.o.quarantined); code != 0 {
		return nil, code
	}
	out := map[string]restore.File{}
	for _, f := range rep[0].files {
		name := strings.TrimSuffix(f.Rel, ".age")
		if name != f.Rel && f.Problem == "" && slices.Contains(systemFiles, name) {
			out[name] = f
		}
	}
	for _, name := range systemFiles[:2] {
		if _, ok := out[name]; !ok {
			return nil, r.refuse("aucune archive du système dans le bucket à la date demandée (%s) : %s.age absent sous %s", stateLabel(r.o.at), name, t.Key)
		}
	}
	return out, 0
}

// identities lit la clé privée age, dans un fichier ou à la saisie. Elle reste en mémoire
// et n'est écrite nulle part.
func (r *systemRun) identities() ([]age.Identity, error) {
	if r.o.identity != "" {
		data, err := os.ReadFile(r.o.identity)
		if err != nil {
			return nil, err
		}
		return sysrestore.ParseIdentities(data)
	}
	key, err := r.d.askKey("Clé privée age de la sauvegarde (AGE-SECRET-KEY-1…, non affichée, jamais gardée) : ")
	if err != nil {
		return nil, err
	}
	return sysrestore.ParseIdentities([]byte(strings.TrimSpace(key)))
}

// load télécharge les fichiers, encore chiffrés, dans work, et contrôle system.json et la
// distribution avant de prendre l'archive.
func (r *systemRun) load(ctx context.Context, work string, files map[string]restore.File, ids []age.Identity) int {
	dest, err := restore.OpenDest(work, restore.Owner{})
	if err != nil {
		return r.refuse("dossier de travail : %v", err)
	}
	defer dest.Close()
	get := func(name string) (string, int) {
		if err := dest.Write(ctx, r.b, name+".age", files[name].Version); err != nil {
			fmt.Fprintf(r.stderr, "Téléchargement de %s.age : %v. Rien n'a été écrit sur la machine.\n", name, err)
			return "", exitRestoreBucket
		}
		return filepath.Join(work, name+".age"), 0
	}
	p, code := get(prepare.SystemInfoFile)
	if code != 0 {
		return code
	}
	if r.info, err = sysrestore.ReadInfo(p, ids); err != nil {
		return r.refuse("%v", err)
	}
	if r.info.OS == "" {
		r.info.OS = "inconnue"
	}
	i := r.info
	fmt.Fprintf(r.stdout, "Archive du système de %s, faite le %s\n", printable(i.Host), i.CreatedAt.Local().Format("02/01/2006 15:04"))
	fmt.Fprintf(r.stdout, "  %s, noyau %s (%s)\n", printable(i.OSName), printable(i.Kernel), printable(i.Arch))
	fmt.Fprintf(r.stdout, "  dossiers : %s\n", printable(strings.Join(i.Paths, ", ")))
	if code := r.checkDistribution(); code != 0 {
		return code
	}

	var need int64
	for _, f := range files {
		need += f.Version.Size
	}
	free, err := r.d.freeSpace(work)
	if err != nil || float64(need)*spaceMargin > float64(free) {
		return r.refuse("%s à télécharger dans %s, %s libres (%v)", humanSize(need), filepath.Dir(work), humanSize(int64(free)), err)
	}
	fmt.Fprintf(r.stdout, "Téléchargement de l'archive (%s), gardée chiffrée le temps de la restauration…\n", humanSize(files[prepare.SystemArchive].Version.Size))
	if p, code = get(prepare.SystemArchive); code != 0 {
		return code
	}
	sum, err := fileSum(p)
	if err != nil {
		return r.refuse("%v", err)
	}
	fmt.Fprintf(r.stdout, "  envoyée le %s, empreinte SHA-256 %s\n", files[prepare.SystemArchive].Version.LastModified.Local().Format("02/01/2006 15:04"), sum)

	var passwd, group []byte
	if r.target != nil {
		passwd, _ = r.target.ReadFile("etc/passwd")
		group, _ = r.target.ReadFile("etc/group")
	}
	byName, code := r.ownersByName(passwd, group)
	if code != 0 {
		return code
	}
	owners := func() *sysrestore.Owners { return sysrestore.NewOwners(r.info, byName, passwd, group) }
	r.archive = &sysrestore.Archive{Info: r.info, Open: sysrestore.OpenGz(p, ids), Owners: owners(), Identity: r.o.includeIdentity}
	if len(r.info.Manifest) > 0 {
		if _, ok := files[prepare.SystemRightsFile]; !ok {
			return r.refuse("manifeste des droits absent du bucket à cette date (%s.age), alors que system.json l'annonce : choisir une autre date avec --at", prepare.SystemRightsFile)
		}
		if p, code = get(prepare.SystemRightsFile); code != 0 {
			return code
		}
		r.manifest = &sysrestore.Manifest{Info: r.info, Open: sysrestore.OpenGz(p, ids), Owners: owners()}
	}
	return 0
}

func fileSum(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkDistribution compare la distribution et sa version majeure à celles de la cible.
func (r *systemRun) checkDistribution() int {
	if r.target == nil {
		return 0
	}
	rel := map[string]string{}
	for _, p := range []string{"usr/lib/os-release", "etc/os-release"} {
		if data, err := r.target.ReadFile(p); err == nil {
			rel = machine.ParseOSRelease(data)
			break
		}
	}
	if len(rel) == 0 {
		if r.o.inPlace {
			return r.forced("distribution de cette machine illisible")
		}
		fmt.Fprintf(r.stdout, "  aucune distribution installée dans %s : les fichiers y seront remis, mais il ne démarrera pas seul\n", r.dir)
		return 0
	}
	if rel["ID"] == r.info.OS && majorVersion(rel["ID"], rel["VERSION_ID"]) == majorVersion(r.info.OS, r.info.OSVersion) {
		return 0
	}
	return r.forced(fmt.Sprintf("la machine à remonter est sous %s %s, l'archive vient de %s %s", rel["ID"], rel["VERSION_ID"],
		printable(r.info.OS), printable(r.info.OSVersion)))
}

func (r *systemRun) forced(why string) int {
	if r.o.forceDistribution {
		fmt.Fprintf(r.stderr, "Attention : %s ; on continue (--force-distribution).\n", why)
		return 0
	}
	return r.refuse("%s : réinstaller la même distribution, ou --force-distribution en connaissance de cause", why)
}

// majorVersion : 12 pour Debian 12.7 ; Ubuntu a une version par semestre, 24.04 et 24.10
// sont deux distributions.
func majorVersion(id, v string) string {
	if id != "ubuntu" {
		v, _, _ = strings.Cut(v, ".")
	}
	return v
}

// ownersByName : propriétaires par nom, sauf sur la même machine ou dans un dossier sans
// comptes.
func (r *systemRun) ownersByName(passwd, group []byte) (bool, int) {
	switch {
	case r.o.owners == ownersByNumber:
		return false, 0
	case r.o.owners == ownersByName && len(passwd) == 0 && !r.o.list:
		return false, r.refuse("--owners by-name : pas de comptes dans %s (etc/passwd absent)", r.dir)
	case len(passwd) == 0:
		return false, 0
	case r.o.owners == ownersByName:
		return true, 0
	}
	id, err := r.target.ReadFile("etc/machine-id")
	same := err == nil && r.info.MachineID != "" && strings.TrimSpace(string(id)) == r.info.MachineID
	return !same || !sysrestore.SameNumbers(r.info, passwd, group), 0
}

// preview lit toute l'archive et dit ce qui serait fait.
func (r *systemRun) preview(ctx context.Context, job config.Job) (sysrestore.Stats, int) {
	w := r.stdout
	var lines []string
	st, err := r.archive.Scan(ctx, r.target, func(e sysrestore.Entry) {
		if r.o.list {
			lines = append(lines, entryLine(e))
		}
	})
	if err == nil && r.manifest != nil {
		err = r.manifest.Scan(ctx)
	}
	if err != nil {
		return st, r.refuse("%v. Rien n'a été écrit.", err)
	}
	for _, l := range lines {
		fmt.Fprintln(w, "  "+l)
	}
	n := st.Actions
	fmt.Fprintf(w, "\nSystème : %d entrées, dont %d fichiers (%s)\n", st.Entries, st.Files, humanSize(r.info.Size))
	count := func(n int, label string) {
		if n > 0 {
			fmt.Fprintf(w, "  %-28s: %d\n", label, n)
		}
	}
	if r.target != nil {
		count(n[sysrestore.Created], "à créer")
		count(n[sysrestore.Replaced], "à remplacer")
		count(n[sysrestore.Rights], "droits seuls à remettre")
		count(n[sysrestore.Same], "déjà identiques")
		count(n[sysrestore.Kept], "laissés à cette machine")
		count(st.Failed, "illisibles sur la machine")
	}
	count(n[sysrestore.Refused], "liens refusés")
	if n[sysrestore.Replaced] > 0 {
		fmt.Fprintf(w, "  Chaque fichier remplacé est gardé à côté (%s).\n", sysrestore.BackupSuffix)
	}
	if n[sysrestore.Refused] > 0 {
		fmt.Fprintf(w, "  Un lien relatif qui remonterait au-dessus de %s n'est jamais créé (détail au journal).\n", r.dir)
	}
	if r.target != nil && !r.o.includeIdentity {
		fmt.Fprintln(w, "  /etc/fstab, /etc/hostname et /etc/machine-id présents : laissés (--include-identity pour les remplacer).")
	}
	if r.archive.Owners.ByName {
		fmt.Fprintln(w, "Propriétaires repris par nom : les comptes de la machine (/etc/passwd, group, shadow…) sont laissés.")
	} else if r.target != nil {
		fmt.Fprintln(w, "Propriétaires repris par numéro, avec les comptes de l'archive.")
	}
	r.printMissing(st.Stripped)
	if r.manifest != nil {
		fmt.Fprintf(w, "Données : %s, à restaurer par leur job, puis %d droits à remettre.\n", printable(strings.Join(r.info.Manifest, ", ")), r.info.ManifestEntries)
	}
	if len(r.info.Mounts) > 0 {
		fmt.Fprintf(w, "Points de montage non archivés, à remonter soi-même : %s\n", printable(strings.Join(r.info.Mounts, ", ")))
	}
	return st, 0
}

// printMissing liste les comptes et groupes absents de la machine.
func (r *systemRun) printMissing(stripped int) {
	list := func(what string, maps_ ...map[string]int) {
		all := map[string]int{}
		for _, m := range maps_ {
			for k, v := range m {
				all[k] += v
			}
		}
		if len(all) == 0 {
			return
		}
		fmt.Fprintf(r.stdout, "%s :\n", what)
		for i, k := range slices.Sorted(maps.Keys(all)) {
			if i == 50 {
				fmt.Fprintf(r.stdout, "  … et %d autre(s)\n", len(all)-50)
				break
			}
			fmt.Fprintf(r.stdout, "  %s (%d entrée(s))\n", printable(k), all[k])
		}
	}
	users, groups := r.missing()
	list("Comptes absents de cette machine, leurs fichiers resteraient à root", users...)
	list("Groupes absents de cette machine", groups...)
	if len(users[0])+len(groups[0]) > 0 || len(users) > 1 && len(users[1])+len(groups[1]) > 0 {
		fmt.Fprintln(r.stdout, "  Les créer d'abord (useradd, groupadd), puis relancer la même commande, rend leurs fichiers à ces comptes.")
	}
	if stripped > 0 {
		fmt.Fprintf(r.stdout, "  %d fichier(s) perdraient leur bit setuid ou setgid, faute de propriétaire.\n", stripped)
	}
}

func (r *systemRun) missing() (users, groups []map[string]int) {
	users, groups = []map[string]int{r.archive.Owners.MissingUsers}, []map[string]int{r.archive.Owners.MissingGroups}
	if r.manifest != nil {
		users, groups = append(users, r.manifest.Owners.MissingUsers), append(groups, r.manifest.Owners.MissingGroups)
	}
	return users, groups
}

func (r *systemRun) missingCount() int {
	users, groups := r.missing()
	n := 0
	for _, list := range [][]map[string]int{users, groups} {
		names := map[string]bool{}
		for _, m := range list {
			for k := range m {
				names[k] = true
			}
		}
		n += len(names)
	}
	return n
}

// confirmSystem : espace libre, puis accord avant la première écriture. En place, le nom
// de la machine est toujours à retaper.
func (r *systemRun) confirmSystem(st sysrestore.Stats) int {
	free, err := r.d.freeSpace(nearestExisting(r.dir))
	if err != nil {
		return r.refuse("espace libre de %s inconnu : %v", r.dir, err)
	}
	if float64(st.Bytes)*spaceMargin > float64(free) {
		return r.refuse("%s à écrire, %s libres sur le volume de %s (marge de 10 %% comprise)", humanSize(st.Bytes), humanSize(int64(free)), r.dir)
	}
	fmt.Fprintln(r.stdout, "\nComparer la date et l'empreinte de l'archive avec l'historique de la machine avant d'écrire.")
	if !r.o.inPlace {
		fmt.Fprintf(r.stdout, "Étape 1, système : écriture dans %s\n", r.dir)
		return confirmRestore(r.stderr, r.d, r.o.yes)
	}
	host, err := r.d.hostname()
	if err != nil || host == "" {
		return r.refuse("nom de cette machine inconnu : %v", err)
	}
	fmt.Fprintf(r.stdout, "Étape 1, système : écriture sur cette machine, %s\n", host)
	typed, err := r.d.askLine("Retaper le nom de cette machine pour continuer : ")
	if err != nil || strings.TrimSpace(typed) != host {
		return r.refuse("nom de la machine non confirmé, rien n'a été écrit")
	}
	return 0
}

// write : système, données, droits, puis bilan.
func (r *systemRun) write(ctx context.Context, job config.Job) int {
	d, started := r.d, r.d.now()
	logw, logPath := openRestoreLog(d, started)
	defer logw.Close()
	r.log = logw
	where := r.dir
	if r.o.inPlace {
		where = "en place"
	}
	fmt.Fprintf(logw, "kura-agent %s restore — %s\nCommande : kura-agent restore %s\nCompte : %s\nÉtat : %s\nDestination : %s\n",
		d.version, started.Local().Format("02/01/2006 15:04:05"), quoteArgs(r.o.args), d.account(), stateLabel(r.o.at), where)
	fmt.Fprintf(logw, "Archive du système du %s (job %s)\n", r.info.CreatedAt.Local().Format("02/01/2006 15:04:05"), job.ID)

	if r.target == nil {
		owner := restore.Owner{Set: os.Geteuid() == 0}
		err := mkdirOwned(r.dir, owner)
		if err == nil {
			r.target, err = sysrestore.OpenTarget(r.dir)
		}
		if err != nil {
			return r.refuse("création de %s : %v", r.dir, err)
		}
	}
	var failures []string
	fail := func(path string, err error) {
		if len(failures) < 20 {
			failures = append(failures, fmt.Sprintf("  %s : %v", printable(path), err))
		}
	}
	last := time.Now()
	n := 0
	st, err := r.archive.Extract(ctx, r.target, func(e sysrestore.Entry) {
		n++
		fmt.Fprintln(logw, entryLine(e))
		if e.Err != nil {
			fail(e.Path, e.Err)
		}
		if time.Since(last) >= 10*time.Second {
			last = time.Now()
			fmt.Fprintf(r.stdout, "  … %d/%d entrées\n", n, r.info.Entries)
		}
	})
	a := st.Actions
	sys := &report.RestoreSystem{ArchivedAt: r.info.CreatedAt, Entries: st.Entries, Created: a[sysrestore.Created], Replaced: a[sysrestore.Replaced],
		Rights: a[sysrestore.Rights], Same: a[sysrestore.Same], Kept: a[sysrestore.Kept], Stripped: st.Stripped}
	info := report.RestoreInfo{Account: d.account(), Mode: "to", Paths: []string{"archive du système (job " + job.ID + ")"}, To: where,
		Files: sys.Created + sys.Replaced, Replaced: sys.Replaced, Bytes: st.Bytes, Skipped: sys.Same + sys.Rights + sys.Kept + a[sysrestore.Left],
		Ignored: a[sysrestore.Refused], Failed: st.Failed, Result: "ok", Log: logPath, Started: started, System: sys}
	if r.o.inPlace {
		info.Mode = "in_place"
	}
	if !r.o.at.IsZero() {
		info.At = &r.o.at
	}
	fmt.Fprintf(r.stdout, "Système : %d créés, %d remplacés, %d droits remis, %d déjà identiques, %d laissés, %d en échec\n",
		sys.Created, sys.Replaced, sys.Rights, sys.Same, sys.Kept, st.Failed)

	dataOK := true
	switch {
	case ctx.Err() != nil:
	case err != nil:
		info.Failed++
		fail("archive", err)
	case r.manifest != nil:
		dataOK = r.data(ctx, sys, &info, fail)
	}
	sys.Accounts = r.missingCount()

	switch {
	case ctx.Err() != nil:
		info.Result, info.ExitCode = "interrupted", exitRestorePartial
		info.Message = "Restauration interrompue : relancer la même commande, ce qui est fait ne le sera pas deux fois."
	case info.Failed > 0 || !dataOK:
		info.Result, info.ExitCode = "partial", exitRestorePartial
		info.Message = "Restauration du système incomplète (détail au journal) : relancer la même commande ne refait que ce qui manque."
	case sys.Accounts > 0:
		info.Message = fmt.Sprintf("%d compte(s) ou groupe(s) absents de la machine : leurs fichiers sont restés à root.", sys.Accounts)
	}
	info.Ended = d.now()
	fmt.Fprintf(logw, "Résumé : %+v — %s\n", *sys, info.Result)
	if err := state.WriteAtomic(d.statusFile, info); err != nil {
		fmt.Fprintf(r.stderr, "État de la restauration non enregistré : %v\n", err)
	}
	rctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := d.report(rctx, r.cfg, info); err != nil {
		fmt.Fprintf(r.stderr, "Bilan de la restauration non envoyé : %v\n", err)
	}

	for _, f := range failures {
		fmt.Fprintln(r.stdout, f)
	}
	if info.Failed > len(failures) {
		fmt.Fprintf(r.stdout, "  … et %d autre(s)\n", info.Failed-len(failures))
	}
	if sys.Accounts > 0 {
		r.printMissing(0)
	}
	if info.Message != "" {
		fmt.Fprintln(r.stdout, info.Message)
	}
	if logPath != "" {
		fmt.Fprintf(r.stdout, "Journal : %s\n", logPath)
	}
	if info.Result != "interrupted" {
		r.printChecks(sys)
	}
	return info.ExitCode
}

// data restaure les dossiers du manifeste par leur job, puis remet leurs droits ; faux si
// quelque chose a manqué.
func (r *systemRun) data(ctx context.Context, sys *report.RestoreSystem, info *report.RestoreInfo, fail func(string, error)) bool {
	ok := true
	problem := func(dir string, err error) {
		ok = false
		fmt.Fprintf(r.log, "ÉCHEC\t%s\t%v\n", printable(dir), err)
		fail(dir, err)
		info.Failed++
	}
	plan := &restorePlan{mode: info.Mode, where: info.To, at: r.o.at, system: true}
	if r.o.replace {
		plan.mode = "replace"
	}
	var count, kept int
	var need int64
	defer func() {
		for _, b := range plan.batches {
			b.dest.Close()
		}
	}()
	fmt.Fprintln(r.stdout, "\nÉtape 2, données et droits")
	for _, dir := range r.info.Manifest {
		t, err := restore.Resolve(r.cfg, dir, false)
		if err != nil {
			problem(dir, err)
			continue
		}
		vs, err := listTarget(ctx, r.b, t, false)
		if err != nil {
			problem(dir, err)
			continue
		}
		rep := listReport{target: t, files: restore.StateAt(vs, t, r.o.at, false)}
		if markQuarantine(r.stderr, r.d, []listReport{rep}, r.o.quarantined) != 0 {
			problem(dir, errors.New("quarantaine illisible"))
			continue
		}
		base := filepath.Join(r.dir, dir)
		err = r.target.MkdirAll(strings.TrimPrefix(dir, "/"))
		var dest *restore.Dest
		if err == nil {
			// Propriétaire du dossier qui reçoit, jusqu'à ce que le manifeste passe.
			dest, err = restore.OpenDest(base, r.d.inPlaceOwner())
		}
		if err != nil {
			problem(dir, err)
			continue
		}
		b := batch{dest: dest, show: func(out string) string { return underSource(base, out) }}
		var items []restore.Item
		for _, f := range rep.files {
			items = append(items, restore.Item{File: f, Out: f.Rel})
		}
		restore.MarkConflicts(items, r.d.foldCase)
		for _, it := range items {
			if it.Problem != "" {
				b.items = append(b.items, it)
				continue
			}
			act, err := dest.Classify(it, r.o.replace)
			switch {
			case err != nil:
				plan.preFailed = append(plan.preFailed, keptItem{show: b.show(it.Out), label: "ÉCHEC", item: it, err: err})
			case act == restore.ActWrite || act == restore.ActReplace:
				it.Replace = act == restore.ActReplace
				b.items = append(b.items, it)
				count++
				need += it.Version.Size
			default:
				kept++
				plan.kept = append(plan.kept, keptItem{show: b.show(it.Out), label: "PRÉSENT", item: it})
			}
		}
		plan.batches, plan.reports = append(plan.batches, b), append(plan.reports, rep)
	}
	fmt.Fprintf(r.stdout, "  à restaurer par leur job    : %d fichier(s), %s\n", count, humanSize(need))
	if kept > 0 {
		fmt.Fprintf(r.stdout, "  déjà présents, laissés      : %d%s\n", kept, map[bool]string{false: " (--replace pour remplacer ceux qui diffèrent)"}[r.o.replace])
	}
	fmt.Fprintf(r.stdout, "  droits à remettre           : %d\n", r.info.ManifestEntries)
	if free, err := r.d.freeSpace(r.dir); err != nil || float64(need)*spaceMargin > float64(free) {
		problem("données", fmt.Errorf("%s à restaurer, %s libres (%v) : étape non faite", humanSize(need), humanSize(int64(free)), err))
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if confirmRestore(r.stderr, r.d, r.o.yes) != 0 {
		fmt.Fprintln(r.log, "Données et droits : étape refusée à la confirmation")
		fmt.Fprintln(r.stdout, "Étape 2 non faite : relancer la même commande pour la reprendre.")
		return false
	}
	if count > 0 || len(plan.preFailed) > 0 {
		if execute(ctx, r.stdout, r.stderr, r.d, r.cfg, r.b, plan, false, r.o.args) != exitRestoreOK {
			ok = false // détaillé par son propre journal et son propre bilan
		}
	}
	if ctx.Err() != nil {
		return false
	}
	st, err := r.manifest.Apply(ctx, r.target, func(path, what string, err error) {
		if err != nil {
			fmt.Fprintf(r.log, "%s\t%s\t%v\n", what, printable(path), err)
			fail(path, err)
			return
		}
		fmt.Fprintf(r.log, "%s\t%s\tdroits\n", what, printable(path))
	})
	if err != nil {
		problem("droits", err)
	}
	sys.Manifest, sys.ManifestApplied, sys.ManifestMissing = st.Entries, st.Applied+st.Dirs+st.Links+st.Relinked, st.Missing
	sys.Stripped += st.Stripped
	info.Failed += st.Failed
	info.Ignored += st.Refused
	fmt.Fprintf(r.stdout, "Droits : %d remis, %d déjà bons, %d dossiers et %d liens recréés, %d liens physiques refaits, %d fichiers absents, %d laissés, %d en échec\n",
		st.Applied, st.Same, st.Dirs, st.Links, st.Relinked, st.Missing, st.Left, st.Failed)
	return ok
}

// printChecks : vérifications à faire avant de redémarrer.
func (r *systemRun) printChecks(sys *report.RestoreSystem) {
	w, pre := r.stdout, ""
	root := strings.TrimSuffix(r.dir, "/")
	if !r.o.inPlace {
		pre = "chroot " + r.dir + " "
	}
	fmt.Fprintln(w, "\nÀ vérifier avant de redémarrer :")
	fmt.Fprintf(w, "  - disques : les UUID de %s/etc/fstab existent (blkid)", root)
	if !r.o.includeIdentity {
		fmt.Fprintf(w, " ; version de l'archive, si elle diffère : fstab%s", sysrestore.ArchiveSuffix)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  - réseau : noms des cartes et adresses (ip a ; %s/etc/netplan, %s/etc/network)\n", root, root)
	fmt.Fprintf(w, "  - SSH : %ssshd -t, et garder cette session ouverte jusqu'à une connexion réussie\n", pre)
	fmt.Fprintf(w, "  - sudo : %svisudo -c\n", pre)
	fmt.Fprintln(w, "  - services : systemctl daemon-reload, puis systemctl --failed après le redémarrage")
	if sys.Replaced > 0 {
		fmt.Fprintf(w, "  - fichiers remplacés : gardés en %s ; les effacer une fois la machine vérifiée, certains services lisent\n"+
			"    tous les fichiers d'un dossier (sites-enabled de nginx, interfaces.d) :\n    find %s -xdev -name '*%s*'\n", sysrestore.BackupSuffix, r.dir, sysrestore.BackupSuffix)
	}
	if sys.Kept > 0 {
		fmt.Fprintf(w, "  - fichiers laissés à la machine : version de l'archive à côté en %s, réservée à root ; l'effacer ensuite\n", sysrestore.ArchiveSuffix)
	}
}

// entryLine : une entrée, pour le journal et --list.
func entryLine(e sysrestore.Entry) string {
	what := e.Action.String()
	if e.Err != nil {
		what = "ÉCHEC"
	}
	s := fmt.Sprintf("%s\t%04o %s:%s\t%d\t%s", what, e.Mode, printable(e.User), printable(e.Group), e.Size, printable(e.Path))
	if e.Link != "" {
		s += " -> " + printable(e.Link)
	}
	if e.Backup != "" {
		s += "\tactuel gardé : " + printable(e.Backup)
	}
	if e.Stripped {
		s += "\tbit setuid ou setgid retiré"
	}
	if e.Err != nil {
		s += fmt.Sprintf("\t%v", e.Err)
	}
	return s
}

// printable : un nom venu de l'archive, sans séquence que le terminal interpréterait.
func printable(s string) string {
	for _, c := range s {
		if !strconv.IsPrint(c) {
			return strconv.Quote(s)
		}
	}
	return s
}

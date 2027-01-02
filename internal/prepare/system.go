package prepare

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/E-C-G/kura-agent/internal/machine"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Préparation system (Linux, EVO-24) : /etc, /root, /usr/local… dans une seule archive
// tar qui garde propriétaires, modes, ACL, attributs étendus et liens, perdus par la
// synchronisation. Elle contient les mots de passe et les clés de la machine : elle
// n'est écrite que chiffrée, au fil de la lecture, par la préparation age dont elle est
// l'entrée. Le bilan n'en dit que des nombres ; les noms vont au journal du poste et
// dans system.json, chiffré lui aussi.

// Fichiers produits, avant l'extension du chiffrement.
const (
	SystemArchive  = "system.tar.gz"
	SystemInfoFile = "system.json"
	// SystemRightsFile : manifeste des droits, une ligne Right par entrée.
	SystemRightsFile = "rights.jsonl.gz"
)

// systemListMax : noms gardés par liste dans system.json.
const systemListMax = 1000

// SystemInfo : contenu de system.json, relu par la restauration.
type SystemInfo struct {
	Version   int       `json:"version"` // 1
	CreatedAt time.Time `json:"created_at"`
	Host      string    `json:"host"`
	// OS, OSVersion : ID et VERSION_ID de os-release (debian, 12).
	OS        string `json:"os"`
	OSVersion string `json:"os_version"`
	OSName    string `json:"os_name"`
	Kernel    string `json:"kernel"`
	Arch      string `json:"arch"`
	// MachineID : /etc/machine-id, pour reconnaître la même machine à la restauration.
	MachineID string `json:"machine_id,omitempty"`

	Paths []string `json:"paths"` // dossiers archivés
	// Absent : dossiers par défaut qui n'existent pas sur la machine.
	Absent  []string `json:"absent,omitempty"`
	Exclude []string `json:"exclude"`
	Entries int      `json:"entries"`
	Size    int64    `json:"size"`
	// Skipped : tubes, sockets et périphériques laissés de côté.
	Skipped int `json:"skipped,omitempty"`
	// Mounts : points de montage non traversés ; Changed : fichiers modifiés ou disparus
	// pendant la lecture, ChangedTotal au total.
	Mounts       []string `json:"mounts,omitempty"`
	Changed      []string `json:"changed,omitempty"`
	ChangedTotal int      `json:"changed_total,omitempty"`
	// Manifest : dossiers dont rights.jsonl.gz donne les droits, ManifestEntries lignes ;
	// Unreadable : entrées dont les droits n'ont pas pu être lus.
	Manifest        []string `json:"manifest,omitempty"`
	ManifestEntries int      `json:"manifest_entries,omitempty"`
	Unreadable      []string `json:"unreadable,omitempty"`
	// Users, Groups : nom de chaque numéro cité, propriétaires et ACL.
	Users  map[int]string `json:"users"`
	Groups map[int]string `json:"groups"`
}

// Types d'entrée du manifeste des droits.
const (
	RightDir  = "dir"
	RightFile = "file"
	RightLink = "link"
)

// Right : une ligne du manifeste des droits. Le contenu des fichiers n'y est jamais.
type Right struct {
	// Path : chemin absolu. PathRaw le remplace quand il n'est pas en UTF-8 (JSON ne
	// saurait pas l'écrire) ; de même TargetRaw. Lire par FullPath et LinkTarget.
	Path    string `json:"path,omitempty"`
	PathRaw []byte `json:"path_raw,omitempty"`
	Type    string `json:"type"`
	UID     int    `json:"uid"`
	GID     int    `json:"gid"`
	User    string `json:"user,omitempty"`
	Group   string `json:"group,omitempty"`
	Mode    string `json:"mode"` // octal, bits spéciaux compris : « 2775 »
	// Xattrs : ACL POSIX (system.posix_acl_*) et security.*, valeurs brutes.
	Xattrs map[string][]byte `json:"xattrs,omitempty"`
	// Target : cible d'un lien symbolique, telle quelle.
	Target    string `json:"target,omitempty"`
	TargetRaw []byte `json:"target_raw,omitempty"`
	// HardLink : numéro commun aux entrées qui sont le même fichier (liens physiques).
	HardLink int `json:"hard_link,omitempty"`
}

// FullPath : chemin absolu de l'entrée.
func (r Right) FullPath() string { return rawOr(r.PathRaw, r.Path) }

// LinkTarget : cible du lien symbolique.
func (r Right) LinkTarget() string { return rawOr(r.TargetRaw, r.Target) }

func rawOr(raw []byte, s string) string {
	if len(raw) > 0 {
		return string(raw)
	}
	return s
}

// jsonText range s dans text s'il est en UTF-8, sinon dans raw.
func jsonText(s string) (text string, raw []byte) {
	if utf8.ValidString(s) {
		return s, nil
	}
	return "", []byte(s)
}

// rightsStats : ce que le manifeste des droits contient.
type rightsStats struct {
	entries    int
	changed    []string
	unreadable []string
}

// systemOwners : comptes et groupes cités par l'archive (nom vide : numéro sans compte).
type systemOwners struct {
	users, groups map[int]string
	owning        int // comptes propriétaires d'au moins une entrée
}

// runSystem archive les dossiers de p dans tmp, chiffrés par seal au fil de la lecture.
func runSystem(ctx context.Context, p config.Prepare, d Deps, tmp string, ps *state.PrepareStatus, log *slog.Logger,
	seal func(io.Writer) (io.WriteCloser, error)) error {
	if seal == nil {
		return errors.New("system : chiffrement age obligatoire")
	}
	if err := checkLastSize(d); err != nil {
		return err
	}
	info := SystemInfo{Version: 1, CreatedAt: d.Now(), Exclude: append(config.SystemExclusions(), p.Exclude...)}
	protected, _ := agentFiles(append(config.SystemProtected(), d.AgentDirs...))
	paths, declared := p.SystemPaths()
	for _, dir := range paths {
		fi, err := os.Lstat(dir)
		switch {
		case errors.Is(err, os.ErrNotExist) && !declared:
			log.Info("dossier par défaut absent de cette machine", "dossier", dir)
			info.Absent = append(info.Absent, dir)
			continue
		case err != nil:
			return fmt.Errorf("paths : %w", err)
		case !fi.IsDir():
			return fmt.Errorf("paths : %s n'est pas un dossier (lien refusé : indiquer le dossier réel)", dir)
		}
		if err := refuseAgentSource(dir, protected); err != nil {
			return fmt.Errorf("paths : %w", err)
		}
		info.Paths = append(info.Paths, dir)
	}
	if len(info.Paths) == 0 {
		return errors.New("aucun dossier à archiver")
	}

	skip := systemSkip(info.Exclude, d.AgentDirs, protected)
	var st tarStats
	var own systemOwners
	err := writeTarGz(filepath.Join(tmp, SystemArchive+sealExt), seal, func(tw *tar.Writer) (err error) {
		st, own, err = tarSystem(ctx, info.Paths, skip, tw)
		return err
	})
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) || ctx.Err() != nil {
			return err
		}
		// Le message part au bilan : sans le chemin, qui reste au journal.
		log.Error("archive du système : lecture impossible", "chemin", e.rel, "err", e.err)
		why := "erreur de lecture"
		var errno syscall.Errno
		if errors.As(e.err, &errno) {
			why = errno.Error()
		}
		return fmt.Errorf("lecture impossible (%s) : chemin dans le journal de l'exécution", why)
	}

	var notes []string
	var rs rightsStats
	files := []string{SystemArchive, SystemInfoFile}
	if len(p.Manifest) > 0 {
		files = append(files, SystemRightsFile)
		for _, dir := range p.Manifest {
			if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
				// L'archive compte plus que ces droits : elle part quand même.
				log.Warn("manifeste des droits : dossier absent, ou qui n'en est pas un", "dossier", dir, "err", err)
				notes = append(notes, "droits de "+dir+" non relevés (dossier absent, ou lien)")
				continue
			}
			info.Manifest = append(info.Manifest, dir)
		}
		err := writeGz(filepath.Join(tmp, SystemRightsFile+sealExt), seal, func(w io.Writer) (err error) {
			rs, err = systemRights(ctx, info.Manifest, skip, w, own)
			return err
		})
		if err != nil {
			return fmt.Errorf("manifeste des droits : %w", err)
		}
		info.ManifestEntries, info.Unreadable = rs.entries, rs.unreadable[:min(len(rs.unreadable), systemListMax)]
		st.changed = append(st.changed, rs.changed...)
		log.Info("droits relevés", "dossiers", info.Manifest, "entrées", rs.entries)
	}

	info.Host, _ = os.Hostname()
	rel, m := machine.OSRelease(), machine.Collect("")
	info.OS, info.OSVersion, info.OSName, info.Kernel, info.Arch = rel["ID"], rel["VERSION_ID"], m.OSName, m.Kernel, runtime.GOARCH
	if id, err := os.ReadFile("/etc/machine-id"); err == nil {
		info.MachineID = strings.TrimSpace(string(id))
	}
	info.Entries, info.Size, info.Skipped = st.entries, st.bytes, st.skipped
	info.Mounts = st.mounts[:min(len(st.mounts), systemListMax)]
	info.Changed, info.ChangedTotal = st.changed[:min(len(st.changed), systemListMax)], len(st.changed)
	info.Users, info.Groups = own.users, own.groups
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	s := &ageSealer{seal: seal}
	if err := s.file(ctx, bytes.NewReader(data), filepath.Join(tmp, SystemInfoFile+sealExt), SystemInfoFile); err != nil {
		return err
	}
	for _, name := range files {
		fi, err := os.Stat(filepath.Join(tmp, name+sealExt))
		if err != nil {
			return err
		}
		ps.Files++
		ps.Size += fi.Size()
	}
	ps.System = &state.SystemStatus{Entries: st.entries, Size: st.bytes, Changed: len(st.changed), Accounts: own.owning, Mounts: len(st.mounts),
		Manifest: rs.entries, Unreadable: len(rs.unreadable)}
	log.Info("système archivé", "dossiers", info.Paths, "entrées", st.entries, "octets lus", st.bytes, "liens", st.links,
		"tubes, sockets et périphériques", st.skipped, "comptes", own.owning)
	if len(st.mounts) > 0 {
		log.Info("points de montage non traversés", "chemins", sample(st.mounts))
	}
	if n := len(st.changed); n > 0 {
		log.Warn("fichiers modifiés pendant la lecture", "nombre", n, "chemins", sample(st.changed))
		notes = append(notes, fmt.Sprintf("%d fichier(s) modifié(s) ou disparu(s) pendant la lecture (noms dans le journal)", n))
	}
	if n := len(rs.unreadable); n > 0 {
		log.Warn("droits illisibles", "nombre", n, "chemins", sample(rs.unreadable))
		notes = append(notes, fmt.Sprintf("droits de %d entrée(s) illisibles (noms dans le journal)", n))
	}
	if len(notes) > 0 {
		ps.Result, ps.Message = state.ResultWarning, strings.Join(notes, " ; ")
	}
	return nil
}

// systemSkip : entrées laissées hors de l'archive. Les chemins protégés se reconnaissent
// à leur chemin et à leur identité de fichier (montage lié, lien physique).
func systemSkip(patterns, agentDirs []string, protected []os.FileInfo) func(full string, fi os.FileInfo) bool {
	excluded := systemExcluder(patterns)
	dirs := map[string]bool{}
	for _, a := range agentDirs {
		if a != "" {
			dirs[path.Clean(a)] = true
		}
	}
	return func(full string, fi os.FileInfo) bool {
		return dirs[full] || excluded(full, fi.IsDir()) || sameAny(fi, protected)
	}
}

// systemExcluder : motifs appliqués aux chemins absolus. * prend n'importe quoi, comme
// dans le reste de l'agent ; **/ prend aussi zéro dossier (/opt/**/cache : /opt/cache).
// Un motif qui désigne un dossier, ou tout son contenu, l'exclut en entier.
func systemExcluder(patterns []string) func(full string, dir bool) bool {
	var res []*regexp.Regexp
	for _, p := range patterns {
		parts := strings.Split(strings.TrimSuffix(p, "/"), "**/")
		for i := range parts {
			parts[i] = globRegexp(parts[i])
		}
		res = append(res, regexp.MustCompile("^"+strings.Join(parts, "(?:.*/)?")+"$"))
	}
	return func(full string, dir bool) bool {
		for _, re := range res {
			if re.MatchString(full) || dir && re.MatchString(full+"/") {
				return true
			}
		}
		return false
	}
}

//go:build linux

package sysrestore

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Action : ce qui est fait d'une entrée.
type Action int

const (
	Created  Action = iota // absente : créée
	Replaced               // différente : remplacée, l'actuelle gardée à côté
	Rights                 // même contenu : droits remis
	Same                   // identique : laissée
	Kept                   // identité ou comptes de la cible : laissée, version de l'archive à côté
	Left                   // dossier de passage (/usr, /var) déjà là : laissé
	Refused                // lien qui sort de la cible : jamais créé
)

func (a Action) String() string {
	return [...]string{"CRÉÉ", "REMPLACÉ", "DROITS", "IDENTIQUE", "GARDÉ", "LAISSÉ", "REFUSÉ"}[a]
}

// Entry : une entrée traitée, pour le journal et l'aperçu.
type Entry struct {
	Path     string // chemin absolu sur la machine d'origine
	Type     byte   // type tar
	Mode     uint32
	User     string
	Group    string
	Size     int64
	Link     string
	Action   Action
	Backup   string // nom de l'actuelle, gardée à côté
	Stripped bool   // bit setuid ou setgid retiré
	Err      error
}

// Stats : nombres d'une lecture.
type Stats struct {
	Entries  int
	Files    int // fichiers ordinaires
	Actions  [Refused + 1]int
	Bytes    int64 // volume des fichiers créés ou remplacés
	Stripped int
	Failed   int
}

func (s *Stats) add(e Entry) {
	s.Entries++
	if e.Type == tar.TypeReg {
		s.Files++
	}
	if e.Err != nil {
		s.Failed++
		return
	}
	s.Actions[e.Action]++
	if e.Type == tar.TypeReg && (e.Action == Created || e.Action == Replaced) {
		s.Bytes += e.Size
	}
	if e.Stripped {
		s.Stripped++
	}
}

// identityFiles : ce qui fait d'une machine elle-même et la laisse démarrer sur ses disques.
var identityFiles = map[string]bool{"etc/fstab": true, "etc/hostname": true, "etc/machine-id": true}

// accountFiles : comptes de la cible. Propriétaires repris par nom, ils restent ceux de
// la cible : ses autres fichiers (/var, /usr) portent ses numéros.
var accountFiles = map[string]bool{"etc/passwd": true, "etc/group": true, "etc/shadow": true, "etc/gshadow": true,
	"etc/subuid": true, "etc/subgid": true}

// Archive : archive du système à remettre sur une cible.
type Archive struct {
	Info   prepare.SystemInfo
	Open   Opener
	Owners *Owners
	// Identity remplace aussi fstab, hostname et machine-id.
	Identity bool

	// seen : fichiers identiques à la lecture à blanc, non réécrits s'ils n'ont pas bougé.
	seen map[string]checked
}

type checked struct {
	fi      os.FileInfo
	content bool // même contenu
}

// ErrMismatch : system.json et l'archive ne sont pas de la même sauvegarde.
var ErrMismatch = errors.New("l'archive ne correspond pas à system.json : pas de la même sauvegarde, ou modifiée (choisir une autre date avec --at)")

// Scan lit l'archive en entier sans rien écrire : tout est contrôlé (déchiffrement jusqu'au
// bout, noms, nombre d'entrées) et chaque entrée comparée à la cible. t nil : cible absente.
func (a *Archive) Scan(ctx context.Context, t *Target, each func(Entry)) (Stats, error) {
	a.seen = map[string]checked{}
	return a.walk(ctx, t, false, each)
}

// Extract écrit l'archive dans la cible, après Scan. Une entrée en échec n'arrête pas les
// autres.
func (a *Archive) Extract(ctx context.Context, t *Target, each func(Entry)) (Stats, error) {
	if a.seen == nil {
		return Stats{}, errors.New("archive non contrôlée")
	}
	return a.walk(ctx, t, true, each)
}

func (a *Archive) walk(ctx context.Context, t *Target, write bool, each func(Entry)) (st Stats, err error) {
	a.Owners.reset()
	in, err := a.Open()
	if err != nil {
		return st, err
	}
	defer in.Close()
	r := ctxReader{ctx, in}
	tr := tar.NewReader(r)
	types := map[string]byte{} // entrées déjà lues
	type dirTime struct {
		name string
		at   time.Time
	}
	var dirs []dirTime
	var size int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return st, fmt.Errorf("archive illisible : %w", err)
		}
		name, err := a.check(hdr, types)
		if err != nil {
			return st, err
		}
		types[name] = hdr.Typeflag
		if size += hdr.Size; size > a.Info.Size || len(types) > a.Info.Entries {
			return st, ErrMismatch
		}
		e := Entry{Path: "/" + name, Type: hdr.Typeflag, Mode: uint32(hdr.Mode) & 0o7777, User: hdr.Uname, Group: hdr.Gname, Size: hdr.Size, Link: hdr.Linkname}
		a.entry(t, hdr, name, tr, write, &e)
		if ctx.Err() != nil {
			return st, ctx.Err()
		}
		if write && e.Err == nil && e.Action == Created && hdr.Typeflag == tar.TypeDir {
			dirs = append(dirs, dirTime{name, hdr.ModTime})
		}
		st.add(e)
		if each != nil {
			each(e)
		}
	}
	// Jusqu'au dernier octet : l'authentification d'age couvre la fin du fichier.
	if _, err := io.Copy(io.Discard, r); err != nil {
		return st, fmt.Errorf("archive illisible : %w", err)
	}
	if len(types) != a.Info.Entries || size != a.Info.Size {
		return st, ErrMismatch
	}
	for i := len(dirs) - 1; i >= 0; i-- { // dates, une fois les dossiers remplis
		if r, base, err := t.parent(dirs[i].name); err == nil {
			_ = r.Chtimes(base, dirs[i].at, dirs[i].at)
		}
	}
	return st, nil
}

// check refuse l'archive entière pour une entrée que l'agent n'écrit jamais.
func (a *Archive) check(hdr *tar.Header, types map[string]byte) (string, error) {
	bad := func(why string) error { return fmt.Errorf("archive refusée, entrée %q : %s", hdr.Name, why) }
	name := hdr.Name
	if hdr.Typeflag == tar.TypeDir {
		name = strings.TrimSuffix(name, "/")
	}
	if !cleanName(name) {
		return "", bad("chemin absolu, « .. » ou nom inattendu")
	}
	if _, dup := types[name]; dup {
		return "", bad("présente deux fois")
	}
	if !a.passage(name) && !inside("/"+name, a.Info.Paths) {
		return "", bad("hors des dossiers annoncés par system.json")
	}
	if inside("/"+name, config.SystemProtected()) {
		return "", bad("coffre ou dossier de l'agent, jamais archivé")
	}
	switch hdr.Typeflag {
	case tar.TypeDir, tar.TypeReg, tar.TypeSymlink:
	case tar.TypeLink:
		if types[hdr.Linkname] != tar.TypeReg {
			return "", bad("lien physique vers un fichier qui ne le précède pas")
		}
	default:
		return "", bad("type inattendu")
	}
	return name, nil
}

// passage : dossier qui mène à un dossier archivé (/usr pour /usr/local).
func (a *Archive) passage(name string) bool {
	for _, p := range a.Info.Paths {
		if strings.HasPrefix(p, "/"+name+"/") {
			return true
		}
	}
	return false
}

func cleanName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "../") &&
		path.Clean(name) == name && !strings.ContainsRune(name, 0)
}

// inside : p est l'un des dossiers, ou dessous.
func inside(p string, dirs []string) bool {
	for _, d := range dirs {
		if p == d || strings.HasPrefix(p, strings.TrimSuffix(d, "/")+"/") {
			return true
		}
	}
	return false
}

// escapes : un lien relatif posé en name remonte au-dessus de la racine. Sur la machine
// elle-même il s'arrête à / ; sous une racine montée à part, il en sortirait. Un lien
// absolu (/etc/localtime) vaut pour la machine remontée et n'est jamais suivi ici.
func escapes(name, target string) bool {
	if strings.HasPrefix(target, "/") {
		return false
	}
	depth := strings.Count(name, "/")
	for _, seg := range strings.Split(target, "/") {
		switch seg {
		case "", ".":
		case "..":
			if depth--; depth < 0 {
				return true
			}
		default:
			depth++
		}
	}
	return false
}

// kept : fichier de la cible à laisser en place.
func (a *Archive) kept(name string) bool {
	return !a.Identity && identityFiles[name] || a.Owners.ByName && accountFiles[strings.TrimSuffix(name, "-")]
}

// entry traite une entrée, ou dit ce qui en serait fait.
func (a *Archive) entry(t *Target, hdr *tar.Header, name string, body io.Reader, write bool, e *Entry) {
	attrs := map[string]string{}
	for k, v := range hdr.PAXRecords {
		if x, ok := strings.CutPrefix(k, "SCHILY.xattr."); ok {
			attrs[x] = v
		}
	}
	m := a.Owners.meta(hdr.Uid, hdr.Gid, uint32(hdr.Mode), attrs)
	e.Stripped = m.stripped
	if t == nil {
		e.Action = Created
		if hdr.Typeflag == tar.TypeSymlink && escapes(name, hdr.Linkname) {
			e.Action = Refused
		}
		return
	}
	if hdr.Typeflag == tar.TypeSymlink && t.Dir != "/" && escapes(name, hdr.Linkname) {
		e.Action = Refused
		return
	}
	r, base, err := t.parent(name)
	if err != nil {
		// À blanc, le dossier n'est pas encore créé (ou sera mis de côté).
		if !write && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNotDir)) {
			e.Action = Created
			return
		}
		e.Err = err
		return
	}
	fi, err := r.Lstat(base)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		e.Err = err
		return
	}
	if err != nil {
		fi = nil
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		e.Action, e.Backup, e.Err = a.dir(t, r, base, fi, m, a.passage(name), write)
	case tar.TypeSymlink:
		e.Action, e.Backup, e.Err = symlink(t, r, base, fi, m, hdr.Linkname, write)
	case tar.TypeLink:
		e.Action, e.Backup, e.Err = hardlink(t, name, hdr.Linkname, fi, write)
	case tar.TypeReg:
		e.Action, e.Backup, e.Err = a.file(t, r, name, base, fi, m, hdr, body, write)
	}
}

func (a *Archive) dir(t *Target, r *os.Root, base string, fi os.FileInfo, m meta, passage, write bool) (act Action, backup string, err error) {
	if fi != nil && fi.IsDir() {
		if passage {
			return Left, "", nil
		}
		return entryRights(r, base, fi, m, write)
	}
	act = Created
	if fi != nil {
		act = Replaced
	}
	if !write {
		return act, "", nil
	}
	if fi != nil {
		if backup, err = t.setAside(r, base, fi); err != nil {
			return act, "", err
		}
		if err := r.Remove(base); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return act, backup, err
		}
	}
	return act, backup, makeDir(r, base, m)
}

// makeDir crée un dossier, privé jusqu'à ce qu'il ait ses droits.
func makeDir(r *os.Root, base string, m meta) error {
	if err := r.Mkdir(base, 0o700); err != nil {
		return err
	}
	fi, err := r.Lstat(base)
	if err != nil {
		return err
	}
	f, err := openEntry(r, base, fi)
	if err != nil {
		return err
	}
	defer f.Close()
	return m.apply(f)
}

// entryRights remet les droits d'un fichier ou dossier présent, s'ils diffèrent.
func entryRights(r *os.Root, base string, fi os.FileInfo, m meta, write bool) (Action, string, error) {
	f, err := openEntry(r, base, fi)
	if err != nil {
		return Same, "", err
	}
	defer f.Close()
	same, err := m.same(f)
	if same || err != nil {
		return Same, "", err
	}
	if write {
		err = m.apply(f)
	}
	return Rights, "", err
}

func symlink(t *Target, r *os.Root, base string, fi os.FileInfo, m meta, target string, write bool) (act Action, backup string, err error) {
	act = Created
	if fi != nil {
		act = Replaced
		if fi.Mode()&os.ModeSymlink != 0 {
			cur, err := r.Readlink(base)
			if err != nil {
				return act, "", err
			}
			if cur == target {
				if st := sysStat(fi); int(st.Uid) == m.uid && int(st.Gid) == m.gid {
					return Same, "", nil
				}
				if write {
					err = r.Lchown(base, m.uid, m.gid)
				}
				return Rights, "", err
			}
		}
	}
	if !write {
		return act, "", nil
	}
	tmp := tempName()
	if err := r.Symlink(target, tmp); err != nil {
		return act, "", err
	}
	if err := r.Lchown(tmp, m.uid, m.gid); err != nil {
		r.Remove(tmp)
		return act, "", err
	}
	backup, err = t.place(r, base, tmp)
	return act, backup, err
}

func (a *Archive) file(t *Target, r *os.Root, name, base string, fi os.FileInfo, m meta, hdr *tar.Header, body io.Reader, write bool) (act Action, backup string, err error) {
	act = Created
	if fi != nil {
		act = Replaced
	}
	kept := fi != nil && a.kept(name)
	regular := fi != nil && fi.Mode().IsRegular()
	if !write {
		if regular && fi.Size() == hdr.Size {
			same, err := sameContent(r, base, fi, body)
			if err != nil {
				return act, "", err
			}
			a.seen[name] = checked{fi, same}
			switch {
			case same && kept:
				return Same, "", nil
			case same:
				return a.sameFile(r, base, fi, m, false)
			}
		}
		if kept {
			return Kept, "", nil
		}
		return act, "", nil
	}
	if c, ok := a.seen[name]; ok && c.content && fi != nil && os.SameFile(c.fi, fi) && c.fi.Size() == fi.Size() && c.fi.ModTime().Equal(fi.ModTime()) {
		if kept {
			return Same, "", nil
		}
		// Un second nom ailleurs (lien physique) ne doit pas recevoir ces droits : le
		// fichier est alors remplacé.
		if act, _, err := a.sameFile(r, base, fi, m, true); act != Replaced {
			return act, "", err
		}
	}
	if kept {
		// La version de l'archive à côté, pour root seul : mots de passe, UUID des disques.
		tmp, err := writeTemp(r, body, hdr, meta{uid: os.Geteuid(), gid: os.Getegid(), mode: 0o600})
		if err != nil {
			return Kept, "", err
		}
		return Kept, "", r.Rename(tmp, base+ArchiveSuffix)
	}
	tmp, err := writeTemp(r, body, hdr, m)
	if err != nil {
		return act, "", err
	}
	backup, err = t.place(r, base, tmp)
	return act, backup, err
}

// sameFile : même contenu ; seuls les droits sont remis, s'ils diffèrent.
func (a *Archive) sameFile(r *os.Root, base string, fi os.FileInfo, m meta, write bool) (Action, string, error) {
	linked := sysStat(fi).Nlink > 1
	act, _, err := entryRights(r, base, fi, m, write && !linked)
	if act == Rights && linked {
		act = Replaced
	}
	return act, "", err
}

// writeTemp écrit le contenu dans un fichier provisoire privé, puis lui donne ses droits.
func writeTemp(r *os.Root, body io.Reader, hdr *tar.Header, m meta) (tmp string, err error) {
	tmp = tempName()
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		if err = errors.Join(err, f.Close()); err != nil {
			r.Remove(tmp)
			return
		}
		if err = r.Chtimes(tmp, hdr.ModTime, hdr.ModTime); err != nil {
			r.Remove(tmp)
		}
	}()
	n, err := io.Copy(f, body)
	if err == nil && n != hdr.Size {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return tmp, err
	}
	if err = m.apply(f); err != nil {
		return tmp, err
	}
	return tmp, f.Sync()
}

func sameContent(r *os.Root, base string, fi os.FileInfo, body io.Reader) (bool, error) {
	f, err := openEntry(r, base, fi)
	if err != nil {
		return false, err
	}
	defer f.Close()
	return equal(f, body)
}

// equal compare deux contenus.
func equal(a, b io.Reader) (bool, error) {
	x, y := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, err := io.ReadFull(a, x)
		k, err2 := io.ReadFull(b, y)
		if !bytes.Equal(x[:n], y[:k]) {
			return false, nil
		}
		end := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		end2 := errors.Is(err2, io.EOF) || errors.Is(err2, io.ErrUnexpectedEOF)
		switch {
		case err != nil && !end:
			return false, err
		case err2 != nil && !end2:
			return false, err2
		case end || end2:
			return end == end2, nil
		}
	}
}

// hardlink : name devient un second nom de first, déjà traité.
func hardlink(t *Target, name, first string, fi os.FileInfo, write bool) (act Action, backup string, err error) {
	act = Created
	if fi != nil {
		act = Replaced
	}
	fr, fbase, err := t.parent(first)
	var ffi os.FileInfo
	if err == nil {
		ffi, err = fr.Lstat(fbase)
	}
	if err == nil && fi != nil && os.SameFile(ffi, fi) {
		return Same, "", nil
	}
	if !write {
		return act, "", nil // le premier nom sera remplacé, ou n'existe pas encore
	}
	if err != nil {
		return act, "", err
	}
	if !ffi.Mode().IsRegular() {
		return act, "", errors.New("le fichier auquel il est lié n'a pas été remis")
	}
	from, err := fr.Open(".") // reste ouvert quand le chemin courant change
	if err != nil {
		return act, "", err
	}
	defer from.Close()
	r, base, err := t.parent(name)
	if err != nil {
		return act, "", err
	}
	tmp := tempName()
	if err := linkAt(from, fbase, r, tmp); err != nil {
		return act, "", err
	}
	// Deux noms d'un même fichier : rename ne ferait rien, mais ce cas est déjà écarté.
	backup, err = t.place(r, base, tmp)
	return act, backup, err
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

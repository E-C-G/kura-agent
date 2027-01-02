//go:build linux

package sysrestore

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Suffixes des fichiers gardés à côté.
const (
	// BackupSuffix : fichier de la machine remplacé par celui de l'archive.
	BackupSuffix = ".kura-avant"
	// ArchiveSuffix : version de l'archive d'un fichier laissé en place (identité, comptes).
	ArchiveSuffix = ".kura-archive"
)

// ErrNotDir : un lien, ou autre chose qu'un dossier, sur le chemin d'une entrée.
var ErrNotDir = errors.New("lien ou fichier à la place d'un dossier sur le chemin")

// Target : racine de la machine à remonter. Non partageable entre goroutines.
type Target struct {
	Dir  string
	root *os.Root
	// open : dossiers ouverts du chemin courant, chacun depuis le précédent.
	open []level
}

type level struct {
	name string
	root *os.Root
}

// OpenTarget ouvre la racine, qui doit être un vrai dossier.
func OpenTarget(dir string) (*Target, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s n'est pas un dossier (lien refusé)", dir)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if now, err := r.Stat("."); err != nil || !os.SameFile(fi, now) {
		r.Close()
		return nil, fmt.Errorf("%s a changé pendant l'ouverture", dir)
	}
	return &Target{Dir: dir, root: r}, nil
}

// Close ferme la racine.
func (t *Target) Close() error {
	t.truncate(0)
	return t.root.Close()
}

// truncate ne garde ouverts que les n premiers dossiers du chemin courant.
func (t *Target) truncate(n int) {
	for i := n; i < len(t.open); i++ {
		t.open[i].root.Close()
	}
	t.open = t.open[:min(n, len(t.open))]
}

// parent ouvre le dossier qui contient name (chemin relatif à la racine), sans suivre
// aucun lien, et rend le nom simple de l'entrée.
func (t *Target) parent(name string) (*os.Root, string, error) {
	segs := strings.Split(name, "/")
	dirs, base := segs[:len(segs)-1], segs[len(segs)-1]
	cur := t.root
	for i, seg := range dirs {
		if i < len(t.open) && t.open[i].name == seg {
			cur = t.open[i].root
			continue
		}
		t.truncate(i)
		sub, err := openDir(cur, seg)
		if err != nil {
			return nil, "", err
		}
		t.open = append(t.open, level{seg, sub})
		cur = sub
	}
	return cur, base, nil
}

// openDir ouvre le dossier name de r ; un lien est refusé.
func openDir(r *os.Root, name string) (*os.Root, error) {
	fi, err := r.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, ErrNotDir
	}
	sub, err := r.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if now, err := sub.Stat("."); err != nil || !os.SameFile(fi, now) {
		sub.Close()
		return nil, ErrNotDir
	}
	return sub, nil
}

// openEntry ouvre en lecture le fichier ou dossier name de r, celui que fi décrit.
func openEntry(r *os.Root, name string, fi os.FileInfo) (*os.File, error) {
	f, err := r.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if now, err := f.Stat(); err != nil || !os.SameFile(fi, now) {
		f.Close()
		return nil, errors.New("remplacé pendant la restauration")
	}
	return f, nil
}

// ReadFile lit un petit fichier de la cible, sans suivre de lien.
func (t *Target) ReadFile(name string) ([]byte, error) {
	r, base, err := t.parent(name)
	if err != nil {
		return nil, err
	}
	fi, err := r.Lstat(base)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s : fichier ordinaire attendu", name)
	}
	f, err := openEntry(r, base, fi)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 16<<20))
}

// MkdirAll crée les dossiers manquants de name (root, 0755), sans suivre de lien.
func (t *Target) MkdirAll(name string) error {
	segs := strings.Split(name, "/")
	for i := range segs {
		r, base, err := t.parent(path.Join(segs[:i+1]...))
		if err != nil {
			return err
		}
		switch fi, err := r.Lstat(base); {
		case err == nil && !fi.IsDir():
			return ErrNotDir
		case errors.Is(err, fs.ErrNotExist):
			if err := r.Mkdir(base, 0o755); err != nil {
				return err
			}
		case err != nil:
			return err
		}
	}
	return nil
}

// tempName : nom provisoire ; le point initial l'écarte des dossiers lus en entier
// (cron.d, sudoers.d).
func tempName() string {
	b := make([]byte, 8)
	rand.Read(b)
	return ".kura-" + hex.EncodeToString(b)
}

// place donne au provisoire tmp le nom base. Ce qui s'y trouvait est gardé à côté, sous le
// nom rendu ; un fichier est remplacé d'un coup, sans instant où il manque.
func (t *Target) place(r *os.Root, base, tmp string) (backup string, err error) {
	defer func() {
		if err != nil {
			r.Remove(tmp)
		}
	}()
	for range 5 {
		fi, err := r.Lstat(base)
		if errors.Is(err, fs.ErrNotExist) {
			// Lien physique : échoue si un fichier est apparu entre-temps.
			switch err := r.Link(tmp, base); {
			case err == nil:
				return backup, r.Remove(tmp)
			case errors.Is(err, fs.ErrExist):
				continue
			default:
				return backup, r.Rename(tmp, base) // système de fichiers sans liens physiques
			}
		}
		if err != nil {
			return backup, err
		}
		if backup, err = t.setAside(r, base, fi); err != nil {
			return "", err
		}
		if fi.IsDir() {
			continue
		}
		return backup, r.Rename(tmp, base)
	}
	return backup, errors.New("recréé sans cesse pendant la restauration")
}

// setAside garde l'entrée base sous le premier nom .kura-avant libre : un dossier est
// renommé, le reste reçoit un second nom (le premier sera repris par le remplaçant).
// Une copie d'une restauration précédente n'est jamais écrasée.
func (t *Target) setAside(r *os.Root, base string, fi os.FileInfo) (string, error) {
	for i := 1; i < 100; i++ {
		name := base + BackupSuffix
		if i > 1 {
			name += fmt.Sprintf(".%d", i)
		}
		if _, err := r.Lstat(name); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if fi.IsDir() {
			t.truncate(t.depth(r)) // ce qui est ouvert dessous change de nom
			return name, r.Rename(base, name)
		}
		err := r.Link(base, name)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.ENOTSUP) {
			err = r.Rename(base, name) // sans liens physiques
		}
		return name, err
	}
	return "", errors.New("trop de copies " + BackupSuffix + " à côté")
}

// depth : nombre de dossiers ouverts jusqu'à r compris.
func (t *Target) depth(r *os.Root) int {
	for i, l := range t.open {
		if l.root == r {
			return i + 1
		}
	}
	return 0
}

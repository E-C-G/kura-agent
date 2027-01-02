//go:build linux

package sysrestore

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"

	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Manifest : droits des dossiers restaurés par un job ordinaire (rights.jsonl.gz).
type Manifest struct {
	Info   prepare.SystemInfo
	Open   Opener
	Owners *Owners

	// hard : nombre d'entrées de chaque groupe de liens physiques.
	hard map[int]int
}

// RightsStats : nombres d'une application du manifeste.
type RightsStats struct {
	Entries  int
	Applied  int // droits remis
	Same     int // déjà bons
	Dirs     int // dossiers vides recréés
	Links    int // liens symboliques recréés
	Relinked int // liens physiques refaits
	Missing  int // fichiers absents de la cible, non restaurés
	Left     int // laissés : autre chose à cette place, ou fichier à plusieurs noms
	Refused  int // liens qui sortent de la cible
	Stripped int
	Failed   int
}

// Scan lit et contrôle tout le manifeste sans rien écrire.
func (m *Manifest) Scan(ctx context.Context) error {
	m.hard = map[int]int{}
	m.Owners.reset()
	n := 0
	err := m.read(ctx, func(r prepare.Right, name string, mode uint32) error {
		n++
		if r.HardLink != 0 {
			m.hard[r.HardLink]++
		}
		m.Owners.meta(r.UID, r.GID, mode, rightAttrs(r)) // compte les comptes absents
		return nil
	})
	if err == nil && n != m.Info.ManifestEntries {
		err = errors.New("le manifeste des droits ne correspond pas à system.json : pas de la même sauvegarde, ou modifié")
	}
	return err
}

// read appelle f pour chaque ligne, contrôlée.
func (m *Manifest) read(ctx context.Context, f func(r prepare.Right, name string, mode uint32) error) error {
	in, err := m.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	dec := json.NewDecoder(bufio.NewReader(ctxReader{ctx, in}))
	for {
		var r prepare.Right
		if err := dec.Decode(&r); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("manifeste des droits illisible : %w", err)
		}
		p := r.FullPath()
		mode, err := strconv.ParseUint(r.Mode, 8, 12)
		if err != nil || len(p) < 2 || p[0] != '/' || !cleanName(p[1:]) || !inside(p, m.Info.Manifest) || inside(p, config.SystemProtected()) ||
			r.UID < 0 || r.GID < 0 || r.Type != prepare.RightDir && r.Type != prepare.RightFile && r.Type != prepare.RightLink {
			return fmt.Errorf("manifeste des droits refusé, entrée %q", p)
		}
		if err := f(r, p[1:], uint32(mode)); err != nil {
			return err
		}
	}
}

func rightAttrs(r prepare.Right) map[string]string {
	out := map[string]string{}
	for k, v := range r.Xattrs {
		out[k] = string(v)
	}
	return out
}

// Apply remet les droits sous la cible, recrée les dossiers vides et les liens. Le contenu
// d'un fichier n'est jamais touché, et rien de ce qui existe n'est remplacé. each reçoit
// chaque entrée qui n'a pas pu l'être.
func (m *Manifest) Apply(ctx context.Context, t *Target, each func(path, what string, err error)) (RightsStats, error) {
	var st RightsStats
	if m.hard == nil {
		return st, errors.New("manifeste non contrôlé")
	}
	m.Owners.reset()
	firsts := map[int]string{}
	err := m.read(ctx, func(r prepare.Right, name string, mode uint32) error {
		st.Entries++
		want := m.Owners.meta(r.UID, r.GID, mode, rightAttrs(r))
		what, err := m.one(t, r, name, want, firsts, &st)
		switch {
		case err != nil:
			st.Failed++
			each("/"+name, "ÉCHEC", err)
		case what != "":
			each("/"+name, what, nil)
		}
		if err == nil && want.stripped {
			st.Stripped++
		}
		return nil
	})
	return st, err
}

func (m *Manifest) one(t *Target, r prepare.Right, name string, want meta, firsts map[int]string, st *RightsStats) (what string, err error) {
	dir, base, err := t.parent(name)
	if errors.Is(err, fs.ErrNotExist) {
		st.Missing++
		return "ABSENT", nil
	}
	if errors.Is(err, ErrNotDir) {
		st.Left++
		return "LAISSÉ", nil
	}
	if err != nil {
		return "", err
	}
	fi, err := dir.Lstat(base)
	absent := errors.Is(err, fs.ErrNotExist)
	if err != nil && !absent {
		return "", err
	}
	switch r.Type {
	case prepare.RightLink:
		target := r.LinkTarget()
		switch {
		case t.Dir != "/" && escapes(name, target):
			st.Refused++
			return "REFUSÉ", nil
		case absent:
			if err := dir.Symlink(target, base); err != nil {
				return "", err
			}
			st.Links++
			return "", dir.Lchown(base, want.uid, want.gid)
		case fi.Mode()&os.ModeSymlink == 0:
			st.Left++
			return "LAISSÉ", nil
		}
		cur, err := dir.Readlink(base)
		if err != nil {
			return "", err
		}
		if cur != target {
			st.Left++
			return "LAISSÉ", nil
		}
		if s := sysStat(fi); int(s.Uid) == want.uid && int(s.Gid) == want.gid {
			st.Same++
			return "", nil
		}
		st.Applied++
		return "", dir.Lchown(base, want.uid, want.gid)
	case prepare.RightDir:
		if absent {
			st.Dirs++
			return "", makeDir(dir, base, want)
		}
		if !fi.IsDir() {
			st.Left++
			return "LAISSÉ", nil
		}
	case prepare.RightFile:
		if absent {
			st.Missing++
			return "ABSENT", nil
		}
		// Un fichier à plusieurs noms que le manifeste ne connaît pas : l'autre nom est
		// peut-être hors de ces dossiers (un lien vers /etc/shadow posé par un compte).
		if n := uint64(sysStat(fi).Nlink); !fi.Mode().IsRegular() || n > 1 && n > uint64(m.hard[r.HardLink]) {
			st.Left++
			return "LAISSÉ", nil
		}
		if first := firsts[r.HardLink]; r.HardLink != 0 && first != "" {
			done, err := relink(t, first, name)
			if err != nil {
				return "", err
			}
			if done {
				st.Relinked++
				return "", nil
			}
			if dir, base, err = t.parent(name); err != nil { // le chemin courant a changé
				return "", err
			}
		} else if r.HardLink != 0 {
			firsts[r.HardLink] = name
		}
	}
	act, _, err := entryRights(dir, base, fi, want, true)
	if err == nil && act == Rights {
		st.Applied++
	} else if err == nil {
		st.Same++
	}
	return "", err
}

// relink refait de name un second nom de first, si les deux ont le même contenu : la
// synchronisation en a envoyé deux copies.
func relink(t *Target, first, name string) (bool, error) {
	r, base, err := t.parent(first)
	if err != nil {
		return false, err
	}
	a, err := r.Lstat(base)
	if err != nil {
		return false, err
	}
	fa, err := openEntry(r, base, a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	from, err := r.Open(".")
	if err != nil {
		return false, err
	}
	defer from.Close()
	r2, base2, err := t.parent(name)
	if err != nil {
		return false, err
	}
	b, err := r2.Lstat(base2)
	if err != nil {
		return false, err
	}
	if os.SameFile(a, b) {
		return true, nil
	}
	if a.Size() != b.Size() || sysStat(a).Dev != sysStat(b).Dev {
		return false, nil
	}
	fb, err := openEntry(r2, base2, b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	if same, err := equal(fa, fb); !same || err != nil {
		return false, err
	}
	tmp := tempName()
	if err := linkAt(from, base, r2, tmp); err != nil {
		return false, err
	}
	if err := r2.Rename(tmp, base2); err != nil {
		r2.Remove(tmp)
		return false, err
	}
	return true, nil
}

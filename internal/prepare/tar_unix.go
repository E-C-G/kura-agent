//go:build !windows

package prepare

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"syscall"
)

// tarTree écrit dans tw le contenu du dossier dir : la racine (./) puis chaque entrée,
// dans l'ordre des noms, ouverte sous dir (os.Root) sans jamais suivre de lien.
// Propriétaires numériques (ceux du conteneur), modes (bits spéciaux compris), dates ;
// liens symboliques gardés comme liens, liens physiques comme liens vers la première
// entrée ; tubes, sockets et périphériques laissés de côté.
func tarTree(ctx context.Context, dir string, excluded func(string, bool) bool, tw *tar.Writer) (tarStats, error) {
	w := tarWalk{tw: tw, skip: func(rel string, fi os.FileInfo) bool { return excluded(rel, fi.IsDir()) }}
	err := w.tree(ctx, dir, "")
	return w.st, err
}

// tarWalk : écriture d'un ou plusieurs dossiers dans une même archive.
type tarWalk struct {
	tw *tar.Writer
	st tarStats
	// skip écarte une entrée (chemin relatif au dossier) et ce qu'elle contient.
	skip func(rel string, fi os.FileInfo) bool
	seen map[inode]string // fichiers à plusieurs liens déjà écrits → nom dans l'archive

	// system : machine en marche. Attributs étendus et noms des comptes gardés (attrs),
	// une entrée disparue ou remplacée pendant la lecture est notée au lieu de faire
	// échouer l'archive, et les points de montage ne sont pas traversés.
	system bool
	attrs  func(f *os.File) (map[string]string, error)
	owner  func(hdr *tar.Header)
}

type inode struct{ dev, ino uint64 }

// gone : l'entrée a disparu, ou un lien a pris sa place, depuis que son dossier a été lu.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR)
}

// header remplit l'en-tête (type excepté) depuis fi.
func (w *tarWalk) header(name string, fi os.FileInfo) (*tar.Header, *syscall.Stat_t, error) {
	sys, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, nil, errors.New("propriétaire illisible")
	}
	hdr := &tar.Header{
		Name: name, Mode: int64(sys.Mode & 0o7777), Uid: int(sys.Uid), Gid: int(sys.Gid),
		ModTime: fi.ModTime(), Format: tar.FormatPAX,
	}
	if w.owner != nil {
		w.owner(hdr)
	}
	return hdr, sys, nil
}

// tree écrit le dossier dir ; prefix est son nom dans l'archive (« etc »), vide pour que
// dir en soit la racine (./).
func (w *tarWalk) tree(ctx context.Context, dir, prefix string) error {
	before, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	top, err := root.Stat(".")
	if err != nil || !os.SameFile(before, top) {
		return fmt.Errorf("%s a changé pendant l'ouverture (remplacé par un lien ?)", dir)
	}
	topSys, ok := top.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s : propriétaire illisible", dir)
	}
	if w.seen == nil {
		w.seen = map[inode]string{}
	}
	return fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		full := path.Join(dir, rel)
		fail := func(err error) error {
			if w.system && rel != "." && gone(err) {
				w.st.changed = append(w.st.changed, full)
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			name := rel
			if w.system {
				name = full
			}
			return &entryError{name, err}
		}
		if err != nil {
			return fail(err)
		}
		fi, err := root.Lstat(rel)
		if err != nil {
			return fail(err)
		}
		if rel != "." && w.skip(rel, fi) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name := path.Join(prefix, rel)
		hdr, sys, err := w.header(name, fi)
		if err != nil {
			return fail(err)
		}
		// Point de montage : le dossier est gardé, vide et sans être ouvert (un montage
		// automatique se déclencherait) ; ce qui s'y trouve n'est pas lu.
		mount := w.system && sys.Dev != topSys.Dev
		if mount {
			w.st.mounts = append(w.st.mounts, full)
		}
		switch m := fi.Mode(); {
		case m.IsDir():
			if w.attrs != nil && !mount {
				f, err := root.Open(rel)
				if err != nil {
					return fail(err)
				}
				hdr, err = w.openHeader(f, name, fi)
				f.Close()
				if err != nil {
					return fail(err)
				}
			}
			hdr.Typeflag, hdr.Name = tar.TypeDir, name+"/"
			if err := w.tw.WriteHeader(hdr); err != nil {
				return err
			}
			w.st.entries++
			if mount {
				return fs.SkipDir
			}
			return nil
		case mount:
			return nil
		case m&os.ModeSymlink != 0:
			// La cible est gardée telle quelle, jamais suivie : lue par le chemin, juste
			// après l'avoir vu lien sous la racine (seul son texte entre dans l'archive).
			target, err := os.Readlink(filepath.Join(dir, filepath.FromSlash(rel)))
			if err != nil {
				if w.system && errors.Is(err, syscall.EINVAL) { // remplacé par un fichier
					err = fs.ErrNotExist
				}
				return fail(err)
			}
			hdr.Typeflag, hdr.Linkname = tar.TypeSymlink, target
			w.st.links++
		case m.IsRegular():
			key := inode{uint64(sys.Dev), uint64(sys.Ino)}
			if first, ok := w.seen[key]; ok && sys.Nlink > 1 {
				hdr.Typeflag, hdr.Linkname = tar.TypeLink, first
				w.st.links++
				break
			}
			wrote, err := w.addFile(ctx, root, rel, full, name)
			var werr writeError
			switch {
			case err == nil, ctx.Err() != nil, errors.As(err, &werr):
				return err
			case wrote: // commencée : l'archive ne peut plus s'en passer
				return &entryError{full, err}
			}
			return fail(err)
		default:
			w.st.skipped++ // tube, socket, périphérique
			return nil
		}
		if err := w.tw.WriteHeader(hdr); err != nil {
			return err
		}
		w.st.entries++
		return nil
	})
}

// parents écrit les dossiers qui mènent à dir (usr pour /usr/local), une fois chacun :
// extraits dans un dossier vide, ils retrouvent leurs droits. Un lien est laissé de côté.
func (w *tarWalk) parents(dir string, done map[string]bool) error {
	for i := 1; i < len(dir); i++ {
		if dir[i] != '/' || done[dir[:i]] {
			continue
		}
		p := dir[:i]
		done[p] = true
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		hdr, err := w.openHeader(f, p[1:]+"/", fi)
		f.Close()
		if err != nil {
			return &entryError{p, err}
		}
		hdr.Typeflag = tar.TypeDir
		if err := w.tw.WriteHeader(hdr); err != nil {
			return err
		}
		w.st.entries++
	}
	return nil
}

// writeError : échec d'écriture de l'archive, pas de lecture d'une entrée.
type writeError struct{ error }

func (e writeError) Unwrap() error { return e.error }

// openHeader : en-tête d'une entrée ouverte, lu sur le descripteur pour que droits,
// attributs et contenu soient ceux du même fichier (le chemin a pu être échangé depuis,
// pour donner au contenu de l'un les droits de l'autre).
func (w *tarWalk) openHeader(f *os.File, name string, seen os.FileInfo) (*tar.Header, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if w.system && !os.SameFile(seen, fi) {
		return nil, fs.ErrNotExist // remplacé entre-temps
	}
	hdr, _, err := w.header(name, fi)
	if err != nil {
		return nil, err
	}
	if w.attrs != nil {
		recs, err := w.attrs(f)
		if err != nil {
			return nil, err
		}
		if len(recs) > 0 {
			hdr.PAXRecords = maps.Clone(recs)
		}
	}
	return hdr, nil
}

// addFile écrit un fichier ordinaire : la taille vue à l'ouverture fait foi ; un fichier
// qui change pendant la lecture (copie sans gel) est tronqué ou complété de zéros, et noté.
// wrote : le fichier est dans l'archive.
func (w *tarWalk) addFile(ctx context.Context, root *os.Root, rel, full, name string) (wrote bool, err error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() {
		w.st.skipped++
		return false, nil
	}
	// Le nom désigne toujours le fichier ouvert : un lien posé entre-temps n'est pas suivi.
	// Un fichier remplacé par un autre (écriture par renommage) est pris tel qu'il est.
	now, err := root.Lstat(rel)
	if err != nil {
		now = fi // effacé depuis l'ouverture : son contenu reste lisible
	}
	hdr, err := w.openHeader(f, name, now)
	if err != nil {
		return false, err
	}
	hdr.Typeflag, hdr.Size = tar.TypeReg, fi.Size()
	if err := w.tw.WriteHeader(hdr); err != nil {
		return false, writeError{err}
	}
	if sys, ok := fi.Sys().(*syscall.Stat_t); ok && sys.Nlink > 1 {
		w.seen[inode{uint64(sys.Dev), uint64(sys.Ino)}] = name
	}
	n, err := copyN(ctx, w.tw, f, fi.Size())
	if err != nil && !errors.Is(err, io.EOF) {
		return true, err
	}
	changed := n < fi.Size()
	if changed {
		if _, err := copyN(ctx, w.tw, zeros{}, fi.Size()-n); err != nil {
			return true, err
		}
	}
	if after, err := f.Stat(); err == nil && (after.Size() != fi.Size() || !after.ModTime().Equal(fi.ModTime())) {
		changed = true
	}
	if changed {
		if w.system {
			rel = full
		}
		w.st.changed = append(w.st.changed, rel)
	}
	w.st.entries++
	w.st.bytes += fi.Size()
	return true, nil
}

// copyN copie n octets de r vers w, par blocs, en s'arrêtant si ctx est annulé.
func copyN(ctx context.Context, w io.Writer, r io.Reader, n int64) (int64, error) {
	buf := make([]byte, 1<<20)
	var done int64
	for done < n {
		if err := ctx.Err(); err != nil {
			return done, err
		}
		chunk := buf
		if rest := n - done; rest < int64(len(chunk)) {
			chunk = chunk[:rest]
		}
		k, rerr := r.Read(chunk)
		if k > 0 {
			if _, err := w.Write(chunk[:k]); err != nil {
				return done, writeError{err}
			}
			done += int64(k)
		}
		if rerr != nil {
			return done, rerr
		}
	}
	return done, nil
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

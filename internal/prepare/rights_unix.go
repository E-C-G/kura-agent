//go:build !windows

package prepare

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// systemRights écrit dans out le manifeste des droits des dossiers paths : une ligne JSON
// (Right) par dossier, fichier et lien symbolique. Les points de montage sont traversés,
// comme par la synchronisation qui envoie ces dossiers ; aucun lien n'est suivi. Une
// entrée illisible (montage FUSE d'un utilisateur, fermé même à root) est notée sans
// faire échouer le manifeste. own reçoit les comptes et groupes cités.
func systemRights(ctx context.Context, paths []string, skip func(full string, fi os.FileInfo) bool, out io.Writer, own systemOwners) (rightsStats, error) {
	buf := bufio.NewWriterSize(out, 1<<16)
	w := rightsWalk{enc: json.NewEncoder(buf), skip: skip, names: ownerNames{users: own.users, groups: own.groups}, hard: map[inode]int{}}
	w.enc.SetEscapeHTML(false)
	for _, dir := range paths {
		if err := w.tree(ctx, dir); err != nil {
			return w.st, err
		}
	}
	return w.st, buf.Flush()
}

type rightsWalk struct {
	enc   *json.Encoder
	skip  func(full string, fi os.FileInfo) bool
	names ownerNames
	hard  map[inode]int
	st    rightsStats
}

func (w *rightsWalk) tree(ctx context.Context, dir string) error {
	before, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if now, err := root.Stat("."); err != nil || !os.SameFile(before, now) {
		return fmt.Errorf("%s a changé pendant l'ouverture (remplacé par un lien ?)", dir)
	}
	return fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		full := path.Join(dir, rel)
		lost := func(err error) error {
			if gone(err) {
				w.st.changed = append(w.st.changed, full)
			} else {
				w.st.unreadable = append(w.st.unreadable, full)
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if err != nil {
			return lost(err)
		}
		fi, err := root.Lstat(rel)
		if err != nil {
			return lost(err)
		}
		if w.skip(full, fi) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		r := Right{}
		r.Path, r.PathRaw = jsonText(full)
		switch m := fi.Mode(); {
		case m&os.ModeSymlink != 0:
			// Le texte du lien seulement, jamais sa cible.
			target, err := os.Readlink(filepath.Join(dir, filepath.FromSlash(rel)))
			if err != nil {
				if errors.Is(err, syscall.EINVAL) { // remplacé par un fichier
					err = fs.ErrNotExist
				}
				return lost(err)
			}
			r.Type = RightLink
			r.Target, r.TargetRaw = jsonText(target)
		case m.IsDir(), m.IsRegular():
			r.Type = RightFile
			if m.IsDir() {
				r.Type = RightDir
			}
			// Droits et attributs lus sur le même descripteur : un fichier échangé entre
			// les deux lectures ne reçoit pas les droits d'un autre.
			f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if err != nil {
				return lost(err)
			}
			now, err := f.Stat()
			if err == nil && !os.SameFile(fi, now) {
				err = fs.ErrNotExist
			}
			var attrs map[string]string
			if err == nil {
				attrs, err = fileXattrs(f)
			}
			f.Close()
			if err != nil {
				return lost(err)
			}
			fi = now
			for k, v := range attrs {
				if strings.HasPrefix(k, "user.") {
					continue
				}
				if r.Xattrs == nil {
					r.Xattrs = map[string][]byte{}
				}
				r.Xattrs[k] = []byte(v)
				if k == aclAccess || k == aclDefault {
					aclText(v, w.names) // note les comptes et groupes cités
				}
			}
		default:
			return nil // tube, socket, périphérique : jamais envoyés
		}
		sys, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return lost(errors.New("propriétaire illisible"))
		}
		r.UID, r.GID = int(sys.Uid), int(sys.Gid)
		r.User, r.Group = w.names.user(r.UID), w.names.group(r.GID)
		r.Mode = strconv.FormatUint(uint64(sys.Mode&0o7777), 8)
		if r.Type == RightFile && sys.Nlink > 1 {
			key := inode{uint64(sys.Dev), uint64(sys.Ino)}
			if w.hard[key] == 0 {
				w.hard[key] = len(w.hard) + 1
			}
			r.HardLink = w.hard[key]
		}
		if err := w.enc.Encode(r); err != nil {
			return err
		}
		w.st.entries++
		return nil
	})
}

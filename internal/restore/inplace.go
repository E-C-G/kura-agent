package restore

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"
)

// Action : ce qu'une restauration en place fait d'un fichier.
type Action int

const (
	ActWrite   Action = iota // absent : remis
	ActReplace               // présent et différent, --replace : remplacé, l'actuel gardé à côté
	ActKeep                  // présent, sans --replace : laissé
	ActSame                  // présent et identique à la version : laissé
)

// errBusyFile : un fichier actuel qu'on ne peut ni examiner ni lire ; sous Windows,
// souvent ouvert sans partage par une application (Outlook et son .pst).
const errBusyFile = "fichier actuel inaccessible, ouvert par une application ? Rien n'a changé"

// partSize : taille des parties d'un envoi de la CLI AWS (multipart_chunksize par
// défaut), pour recalculer l'ETag d'un gros fichier.
const partSize = 8 << 20

// Classify dit ce que la restauration en place ferait du fichier it.Out sous la
// destination. Avec replace, un fichier présent est comparé à la version (taille puis
// empreinte) ; sans, il est laissé tel quel.
func (d *Dest) Classify(it Item, replace bool) (Action, error) {
	fi, err := d.root.Lstat(it.Out)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ActWrite, nil
	case err != nil:
		return 0, fmt.Errorf("%s : %w", errBusyFile, err)
	case isLink(fi):
		return 0, ErrLink
	case !fi.Mode().IsRegular():
		return 0, errors.New("un dossier occupe la place du fichier")
	case !replace:
		return ActKeep, nil
	case fi.Size() != it.Version.Size:
		return ActReplace, nil
	}
	same, err := d.sameContent(it.Out, it.Version)
	if err != nil {
		return 0, fmt.Errorf("%s : %w", errBusyFile, err)
	}
	if same {
		return ActSame, nil
	}
	return ActReplace, nil
}

// sameContent compare le fichier à l'ETag de la version (MatchETag). Un ETag d'une
// autre forme (autre taille de partie) compte comme différent : le fichier est alors
// remplacé, l'actuel gardé à côté.
func (d *Dest) sameContent(rel string, v Version) (bool, error) {
	if !ETagComparable(v.ETag, v.Size) {
		return false, nil
	}
	f, err := d.root.Open(rel)
	if err != nil {
		return false, err
	}
	defer f.Close()
	same, _, err := MatchETag(f, v.Size, v.ETag)
	return same, err
}

// MatchETag (rel sous la destination) : voir MatchETag.
func (d *Dest) MatchETag(rel string, v Version) (same, comparable bool, err error) {
	if !ETagComparable(v.ETag, v.Size) {
		return false, false, nil
	}
	f, err := d.root.Open(rel)
	if err != nil {
		return false, true, err
	}
	defer f.Close()
	return MatchETag(f, v.Size, v.ETag)
}

// parseETag : empreinte et nombre de parties (0 : envoi en une partie) ; ok faux pour
// un ETag d'une autre forme.
func parseETag(etag string, size int64) (sum string, parts int, ok bool) {
	e := strings.ToLower(strings.Trim(etag, `"`))
	if i := strings.IndexByte(e, '-'); i > 0 {
		n, err := strconv.Atoi(e[i+1:])
		if err != nil || n < 1 || int64(n) != (size+partSize-1)/partSize {
			return "", 0, false
		}
		parts, e = n, e[:i]
	}
	if etagMD5(e) == "" {
		return "", 0, false
	}
	return e, parts, true
}

// ETagComparable : l'ETag se recalcule depuis le contenu (MD5 d'un envoi en une partie,
// ou MD5 des parties de 8 Mio de la CLI AWS).
func ETagComparable(etag string, size int64) bool {
	_, _, ok := parseETag(etag, size)
	return ok
}

// MatchETag compare un contenu à l'ETag d'une version : MD5 du contenu pour un envoi
// en une partie, MD5 des MD5 des parties de 8 Mio suivi de -N pour un envoi en
// plusieurs. comparable est faux pour un ETag d'une autre forme (autre taille de
// partie) : rien n'est lu.
func MatchETag(r io.Reader, size int64, etag string) (same, comparable bool, err error) {
	sum, parts, ok := parseETag(etag, size)
	if !ok {
		return false, false, nil
	}
	if parts == 0 {
		h := md5.New()
		n, err := io.Copy(h, r)
		if err != nil {
			return false, true, err
		}
		return n == size && hex.EncodeToString(h.Sum(nil)) == sum, true, nil
	}
	all := md5.New()
	var total int64
	for range parts {
		h := md5.New()
		n, err := io.CopyN(h, r, partSize)
		if err != nil && !errors.Is(err, io.EOF) {
			return false, true, err
		}
		total += n
		all.Write(h.Sum(nil))
	}
	if extra, _ := io.CopyN(io.Discard, r, 1); extra > 0 {
		return false, true, nil
	}
	return total == size && hex.EncodeToString(all.Sum(nil)) == sum, true, nil
}

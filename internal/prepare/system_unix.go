//go:build !windows

package prepare

import (
	"archive/tar"
	"context"
	"encoding/binary"
	"os"
	"os/user"
	"path"
	"strconv"
	"strings"
)

// Attributs étendus gardés par l'archive, en enregistrements PAX « SCHILY.xattr.<nom> ».
const (
	paxXattr   = "SCHILY.xattr."
	aclAccess  = "system.posix_acl_access"
	aclDefault = "system.posix_acl_default"
)

// keptXattr : ACL POSIX, security.* (capacités, SELinux) et user.*. trusted.* demande
// CAP_SYS_ADMIN, que le service n'a pas.
func keptXattr(name string) bool {
	return name == aclAccess || name == aclDefault || strings.HasPrefix(name, "security.") || strings.HasPrefix(name, "user.")
}

// tarSystem écrit les dossiers dans tw sous leur chemin sans la barre initiale.
func tarSystem(ctx context.Context, paths []string, skip func(full string, fi os.FileInfo) bool, tw *tar.Writer) (tarStats, systemOwners, error) {
	names := ownerNames{users: map[int]string{}, groups: map[int]string{}}
	owning := map[int]bool{}
	w := tarWalk{tw: tw, system: true}
	w.owner = func(hdr *tar.Header) {
		owning[hdr.Uid] = true
		hdr.Uname, hdr.Gname = names.user(hdr.Uid), names.group(hdr.Gid)
	}
	w.attrs = func(f *os.File) (map[string]string, error) {
		attrs, err := fileXattrs(f)
		if err != nil || len(attrs) == 0 {
			return nil, err
		}
		recs := map[string]string{}
		for k, v := range attrs {
			recs[paxXattr+k] = v
			// GNU tar --acls ne lit que la forme texte, et efface l'ACL sans elle.
			if key := map[string]string{aclAccess: "SCHILY.acl.access", aclDefault: "SCHILY.acl.default"}[k]; key != "" {
				if text, ok := aclText(v, names); ok {
					recs[key] = text
				}
			}
		}
		return recs, nil
	}
	var err error
	parents := map[string]bool{}
	for _, dir := range paths {
		if err = w.parents(dir, parents); err != nil {
			break
		}
		w.skip = func(rel string, fi os.FileInfo) bool { return skip(path.Join(dir, rel), fi) }
		if err = w.tree(ctx, dir, strings.TrimPrefix(dir, "/")); err != nil {
			break
		}
	}
	return w.st, systemOwners{users: names.users, groups: names.groups, owning: len(owning)}, err
}

// ownerNames : noms des comptes et groupes, cherchés une fois chacun.
type ownerNames struct{ users, groups map[int]string }

func (o ownerNames) user(id int) string {
	n, ok := o.users[id]
	if !ok {
		if u, err := user.LookupId(strconv.Itoa(id)); err == nil {
			n = u.Username
		}
		o.users[id] = n
	}
	return n
}

func (o ownerNames) group(id int) string {
	n, ok := o.groups[id]
	if !ok {
		if g, err := user.LookupGroupId(strconv.Itoa(id)); err == nil {
			n = g.Name
		}
		o.groups[id] = n
	}
	return n
}

// aclText : forme texte (setfacl) d'une ACL lue dans un attribut system.posix_acl_* :
// version 2, puis des entrées étiquette, droits, numéro. Comptes et groupes par numéro.
func aclText(raw string, names ownerNames) (string, bool) {
	b := []byte(raw)
	if len(b) < 4 || (len(b)-4)%8 != 0 || binary.LittleEndian.Uint32(b) != 2 {
		return "", false
	}
	var out []string
	for b = b[4:]; len(b) > 0; b = b[8:] {
		tag, perm, id := binary.LittleEndian.Uint16(b), binary.LittleEndian.Uint16(b[2:]), int(binary.LittleEndian.Uint32(b[4:]))
		var who string
		switch tag {
		case 0x01:
			who = "user:"
		case 0x02:
			who = "user:" + strconv.Itoa(id)
			names.user(id)
		case 0x04:
			who = "group:"
		case 0x08:
			who = "group:" + strconv.Itoa(id)
			names.group(id)
		case 0x10:
			who = "mask:"
		case 0x20:
			who = "other:"
		default:
			return "", false
		}
		rwx := []byte("---")
		for i, c := range []byte("rwx") {
			if perm&(4>>i) != 0 {
				rwx[i] = c
			}
		}
		out = append(out, who+":"+string(rwx))
	}
	return strings.Join(out, ","), true
}

//go:build linux

package sysrestore

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/E-C-G/kura-agent/internal/prepare"
)

const (
	aclAccess  = "system.posix_acl_access"
	aclDefault = "system.posix_acl_default"
	capability = "security.capability"

	setuid = 0o4000
	setgid = 0o2000
)

// Owners donne à chaque numéro de l'archive celui de la cible. Par nom, un compte absent
// de la cible laisse ses fichiers à root, sans bit setuid ni setgid, et sort des ACL.
type Owners struct {
	ByName        bool
	info          prepare.SystemInfo
	users, groups map[string]int // comptes et groupes de la cible
	// MissingUsers, MissingGroups : noms absents de la cible → entrées concernées.
	MissingUsers, MissingGroups map[string]int
}

// NewOwners prépare la correspondance ; passwd et group sont ceux de la cible.
func NewOwners(info prepare.SystemInfo, byName bool, passwd, group []byte) *Owners {
	return &Owners{ByName: byName, info: info, users: ids(passwd), groups: ids(group),
		MissingUsers: map[string]int{}, MissingGroups: map[string]int{}}
}

// SameNumbers : aucun compte ni groupe de l'archive n'a un autre numéro sur la cible, et
// aucun de leurs numéros n'y appartient à un autre nom. Faux sur un clone (même
// machine-id) dont les comptes ont été créés depuis.
func SameNumbers(info prepare.SystemInfo, passwd, group []byte) bool {
	same := func(names map[int]string, target map[string]int) bool {
		byID := map[int]string{}
		for name, id := range target {
			byID[id] = name
		}
		for n, name := range names {
			if name == "" {
				continue
			}
			if id, ok := target[name]; ok && id != n {
				return false
			} else if other, taken := byID[n]; !ok && taken && other != name {
				return false
			}
		}
		return true
	}
	return same(info.Users, ids(passwd)) && same(info.Groups, ids(group))
}

// ids lit le nom et le numéro (3e champ) de passwd ou group. Un numéro au-delà de 2^31,
// réservé sous Linux, est ignoré : le compte compte comme absent, ses fichiers à root.
func ids(data []byte) map[string]int {
	out := map[string]int{}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Split(line, ":")
		if len(f) < 3 || f[0] == "" {
			continue
		}
		if n, err := strconv.ParseUint(f[2], 10, 31); err == nil {
			if _, ok := out[f[0]]; !ok {
				out[f[0]] = int(n)
			}
		}
	}
	return out
}

func (o *Owners) id(n int, names map[int]string, target, missing map[string]int) (int, bool) {
	if !o.ByName || n == 0 {
		return n, true
	}
	name := names[n]
	if id, ok := target[name]; ok && name != "" {
		return id, true
	}
	if name == "" {
		name = fmt.Sprintf("numéro %d", n)
	}
	missing[name]++
	return 0, false
}

// reset remet à zéro les absents comptés, entre la lecture à blanc et l'écriture.
func (o *Owners) reset() { clear(o.MissingUsers); clear(o.MissingGroups) }

func (o *Owners) uid(n int) (int, bool) { return o.id(n, o.info.Users, o.users, o.MissingUsers) }
func (o *Owners) gid(n int) (int, bool) { return o.id(n, o.info.Groups, o.groups, o.MissingGroups) }

// meta : droits à donner à une entrée, avec les numéros de la cible.
type meta struct {
	uid, gid int
	mode     uint32
	attrs    map[string]string
	// stripped : bit setuid ou setgid retiré, faute de propriétaire ou de groupe.
	stripped bool
}

func (o *Owners) meta(uid, gid int, mode uint32, attrs map[string]string) meta {
	m := meta{mode: mode & 0o7777, attrs: map[string]string{}}
	var okU, okG bool
	m.uid, okU = o.uid(uid)
	m.gid, okG = o.gid(gid)
	if !okU && m.mode&setuid != 0 {
		m.mode, m.stripped = m.mode&^setuid, true
	}
	if !okG && m.mode&setgid != 0 {
		m.mode, m.stripped = m.mode&^setgid, true
	}
	for k, v := range attrs {
		switch {
		case k == aclAccess || k == aclDefault:
			if acl, ok := o.acl(v); ok {
				m.attrs[k] = acl
			}
		case strings.HasPrefix(k, "security.") || strings.HasPrefix(k, "user."):
			m.attrs[k] = v
		}
	}
	return m
}

// acl traduit les numéros d'une ACL ; les entrées d'un compte absent sont retirées. Une
// valeur illisible est écartée (ok faux).
func (o *Owners) acl(raw string) (string, bool) {
	b := []byte(raw)
	if len(b) < 4 || (len(b)-4)%8 != 0 || binary.LittleEndian.Uint32(b) != 2 {
		return "", false
	}
	if !o.ByName {
		return raw, true
	}
	type entry struct {
		tag, perm uint16
		id        uint32
	}
	var list []entry
	seen := map[uint64]bool{}
	for p := b[4:]; len(p) > 0; p = p[8:] {
		e := entry{binary.LittleEndian.Uint16(p), binary.LittleEndian.Uint16(p[2:]), binary.LittleEndian.Uint32(p[4:])}
		if e.tag == 0x02 || e.tag == 0x08 { // compte ou groupe nommé
			get := o.uid
			if e.tag == 0x08 {
				get = o.gid
			}
			n, ok := get(int(e.id))
			if key := uint64(e.tag)<<32 | uint64(n); !ok || seen[key] {
				continue
			} else {
				seen[key] = true
			}
			e.id = uint32(n)
		}
		list = append(list, e)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].tag != list[j].tag {
			return list[i].tag < list[j].tag
		}
		return list[i].id < list[j].id
	})
	out := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range list {
		out = binary.LittleEndian.AppendUint16(out, e.tag)
		out = binary.LittleEndian.AppendUint16(out, e.perm)
		out = binary.LittleEndian.AppendUint32(out, e.id)
	}
	return string(out), true
}

// exact : attributs qui donnent des droits ; présents sur le fichier et absents de
// l'archive, ils sont retirés (ACL héritée du dossier, capacité).
var exact = []string{aclAccess, aclDefault, capability}

// same : le fichier ouvert a déjà ces droits.
func (m meta) same(f *os.File) (bool, error) {
	uid, gid, mode, err := statOwner(f)
	if err != nil {
		return false, err
	}
	if uid != m.uid || gid != m.gid || mode != m.mode {
		return false, nil
	}
	cur, err := prepare.FileXattrs(f)
	if err != nil {
		return false, err
	}
	for _, k := range exact {
		if cur[k] != m.attrs[k] {
			return false, nil
		}
	}
	for k, v := range m.attrs {
		if cur[k] != v {
			return false, nil
		}
	}
	return true, nil
}

// apply donne les droits au fichier ouvert, jamais par son chemin. Le propriétaire
// d'abord : en changer efface les bits setuid et les capacités.
func (m meta) apply(f *os.File) error {
	fd := int(f.Fd())
	if err := unix.Fchown(fd, m.uid, m.gid); err != nil {
		return fmt.Errorf("propriétaire : %w", err)
	}
	if err := unix.Fchmod(fd, m.mode); err != nil {
		return fmt.Errorf("mode : %w", err)
	}
	cur, err := prepare.FileXattrs(f)
	if err != nil {
		return err
	}
	for _, k := range exact {
		if _, has := cur[k]; has && m.attrs[k] == "" {
			if err := unix.Fremovexattr(fd, k); err != nil && !errors.Is(err, unix.ENODATA) {
				return fmt.Errorf("attribut %s : %w", k, err)
			}
		}
	}
	for k, v := range m.attrs {
		if cur[k] == v {
			continue
		}
		if err := unix.Fsetxattr(fd, k, []byte(v), 0); err != nil {
			if errors.Is(err, unix.ENOTSUP) && !slices.Contains(exact, k) {
				continue // contexte SELinux sans SELinux, user.* non pris en charge
			}
			return fmt.Errorf("attribut %s : %w", k, err)
		}
	}
	// L'ACL retirée ou posée a pu toucher aux droits du groupe, le noyau au bit setgid.
	if _, _, mode, err := statOwner(f); err != nil || mode == m.mode {
		return err
	}
	return unix.Fchmod(fd, m.mode)
}

func statOwner(f *os.File) (uid, gid int, mode uint32, err error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return 0, 0, 0, err
	}
	return int(st.Uid), int(st.Gid), st.Mode & 0o7777, nil
}

func sysStat(fi os.FileInfo) *syscall.Stat_t {
	st, _ := fi.Sys().(*syscall.Stat_t)
	return st
}

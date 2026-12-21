// Package vss prend des clichés VSS (Volume Shadow Copy) sous Windows (EVO-06) : un jeu
// de clichés des volumes des sources, pris en une fois, lu à la place du disque
// vivant, puis libéré. Les clichés sont non persistants, sans writers
// (VSS_CTX_FILE_SHARE_BACKUP) et à libération automatique : Windows les supprime à la
// fin du processus, même après un arrêt brutal de l'agent.
//
// Hors Windows, Create renvoie ErrUnsupported (clichés LVM, btrfs, ZFS : EVO-26).
package vss

import (
	"context"
	"errors"
	"path"
	"runtime"
	"strings"
	"time"
)

// ErrUnsupported : pas de clichés sur ce système.
var ErrUnsupported = errors.New("clichés VSS non pris en charge sur ce système")

// DefaultTimeout est le délai de création d'un jeu de clichés quand vss.timeout est vide.
const DefaultTimeout = 2 * time.Minute

// Snapshot est le cliché d'un volume.
type Snapshot struct {
	// Volume : point de montage du volume, avec la barre finale (« C:\ », « C:\Montages\Data\ »).
	Volume string
	// Device : racine du cliché, sans barre finale
	// (« \\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy3 »).
	Device string
}

// Set est un jeu de clichés pris au même instant.
type Set interface {
	// Snapshot renvoie le cliché d'un volume du jeu (point de montage, comme Volume).
	Snapshot(volume string) (Snapshot, bool)
	// Release libère le jeu ; sans effet la deuxième fois.
	Release() error
}

// Snapshotter prend des jeux de clichés ; remplaçable en test.
type Snapshotter interface {
	// Create prend en une fois un cliché de chaque volume (points de montage avec barre
	// finale). Le délai couvre toute la création.
	Create(ctx context.Context, volumes []string, timeout time.Duration) (Set, error)
}

// Volume décrit le volume qui porte un chemin.
type Volume struct {
	// Mount : point de montage, barre finale comprise (« E:\ »).
	Mount string
	// FileSystem : NTFS, ReFS, FAT32, exFAT… ; vide si inconnu.
	FileSystem string
	// Remote : partage réseau (chemin UNC ou lecteur réseau).
	Remote bool
}

// Eligible dit si le volume peut avoir des clichés : ni partage réseau, ni FAT ou
// exFAT (clé USB). raison explique un refus.
func (v Volume) Eligible() (ok bool, reason string) {
	switch {
	case v.Remote:
		return false, "partage réseau"
	case v.FileSystem != "" && !strings.EqualFold(v.FileSystem, "NTFS") && !strings.EqualFold(v.FileSystem, "ReFS"):
		return false, "système de fichiers " + v.FileSystem
	}
	return true, ""
}

// Mapping relie la source d'un job à sa lecture dans un cliché.
type Mapping struct {
	// Original : source telle que configurée, nettoyée (« E:\Data »).
	Original string
	// Read : même dossier dans le cliché (« \\?\GLOBALROOT\Device\HarddiskVolumeShadowCopy3\Data »).
	Read string
	// unix : chemins à la manière d'Unix (tests hors Windows avec un faux cliché).
	unix bool
}

// MapSource calcule la lecture dans le cliché s d'une source posée sur son volume.
// false si la source n'est pas sous le point de montage du cliché.
func MapSource(source string, s Snapshot) (Mapping, bool) {
	return mapSource(source, s, runtime.GOOS != "windows")
}

func mapSource(source string, s Snapshot, unix bool) (Mapping, bool) {
	sep := sepOf(unix)
	orig := clean(source, unix)
	vol := strings.TrimRight(clean(s.Volume, unix), sep)
	dev := strings.TrimRight(s.Device, sep)
	if dev == "" || vol == "" && !unix {
		return Mapping{}, false
	}
	rest, ok := cutPrefix(orig, vol, unix)
	if !ok || rest != "" && !strings.HasPrefix(rest, sep) {
		return Mapping{}, false
	}
	rest = strings.Trim(rest, sep)
	if rest == "" {
		// Racine du volume : la racine du cliché ne s'ouvre qu'avec la barre finale.
		return Mapping{Original: orig, Read: dev + sep, unix: unix}, true
	}
	return Mapping{Original: orig, Read: dev + sep + rest, unix: unix}, true
}

// ToOriginal remplace dans s (chemin, ligne de la CLI AWS, message) chaque mention de
// la lecture dans le cliché par la source d'origine : c'est la seule fonction de
// correspondance de tout ce qui s'affiche ou s'enregistre (journal du job,
// locked.json, failed_files, quarantaine, notifications). Sous Windows, casse et sens
// des barres sont ignorés pour la recherche.
func (m Mapping) ToOriginal(s string) string {
	if m.Read == "" || m.Read == m.Original {
		return s
	}
	sep := sepOf(m.unix)
	// Racine de volume : « E:\ » devient « E: », et « …ShadowCopy3\x » donne « E:\x ».
	read := strings.TrimRight(m.Read, sep)
	orig := strings.TrimRight(m.Original, sep)
	if m.unix {
		return strings.ReplaceAll(s, read, orig)
	}
	s = replaceFold(s, read, orig)
	return replaceFold(s, strings.ReplaceAll(read, `\`, "/"), strings.ReplaceAll(orig, `\`, "/"))
}

// ToRead fait l'inverse pour un chemin : chemin d'origine sous la source vers le même
// fichier dans le cliché ; inchangé s'il n'est pas sous la source.
func (m Mapping) ToRead(p string) string {
	if m.Read == "" {
		return p
	}
	sep := sepOf(m.unix)
	c := clean(p, m.unix)
	rest, ok := cutPrefix(c, strings.TrimRight(m.Original, sep), m.unix)
	if !ok || rest != "" && !strings.HasPrefix(rest, sep) {
		return p
	}
	return strings.TrimRight(m.Read, sep) + rest
}

func sepOf(unix bool) string {
	if unix {
		return "/"
	}
	return `\`
}

// clean nettoie un chemin. Les chemins Windows (barres « \ », sans doublons) se
// nettoient sans dépendre du système qui compile : les tests tournent aussi sous Linux.
func clean(p string, unix bool) string {
	if unix {
		return path.Clean(p)
	}
	p = strings.ReplaceAll(p, "/", `\`)
	prefix := ""
	if strings.HasPrefix(p, `\\`) {
		prefix, p = `\\`, p[2:]
	}
	for strings.Contains(p, `\\`) {
		p = strings.ReplaceAll(p, `\\`, `\`)
	}
	p = prefix + p
	if len(p) == 2 && p[1] == ':' {
		p += `\` // « E: » : racine du lecteur
	}
	if len(p) > 3 || len(p) == 3 && p[1] != ':' {
		p = strings.TrimRight(p, `\`)
	}
	return p
}

func cutPrefix(s, prefix string, exact bool) (string, bool) {
	if exact {
		return strings.CutPrefix(s, prefix)
	}
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return "", false
	}
	return s[len(prefix):], true
}

// replaceFold remplace chaque occurrence de old (casse ignorée, ASCII) par new.
func replaceFold(s, old, new string) string {
	if old == "" {
		return s
	}
	ls, lo := strings.ToLower(s), strings.ToLower(old)
	if len(ls) != len(s) { // casse non ASCII qui change la longueur : recherche exacte
		return strings.ReplaceAll(s, old, new)
	}
	var b strings.Builder
	for {
		i := strings.Index(ls, lo)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString(new)
		s, ls = s[i+len(old):], ls[i+len(old):]
	}
}

// Writer décrit un writer VSS et son état (kura-agent vss test).
type Writer struct {
	Name    string
	State   string
	Failure string // vide si aucune erreur
}

// Storage décrit l'espace des clichés d'un volume (« shadow storage »).
type Storage struct {
	// Max : espace maximal réservé aux clichés, en octets ; -1 : sans limite.
	Max  int64
	Used int64
	// Configured : une zone de clichés existe pour ce volume.
	Configured bool
}

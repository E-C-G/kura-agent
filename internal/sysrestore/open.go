//go:build linux

package sysrestore

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"filippo.io/age"
	"filippo.io/age/agessh"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"

	"github.com/E-C-G/kura-agent/internal/prepare"
)

// Opener rouvre un fichier depuis son début, déchiffré et décompressé.
type Opener func() (io.ReadCloser, error)

// ParseIdentities lit une clé privée age (AGE-SECRET-KEY-1…, commentaires admis) ou SSH.
// Aucune erreur ne cite la clé.
func ParseIdentities(data []byte) ([]age.Identity, error) {
	if bytes.Contains(data, []byte("-----BEGIN")) && !bytes.HasPrefix(data, []byte("-----BEGIN AGE")) {
		id, err := agessh.ParseIdentity(data)
		var locked *ssh.PassphraseMissingError
		if errors.As(err, &locked) {
			return nil, errors.New("clé SSH protégée par une phrase de passe : en donner une copie sans phrase (ssh-keygen -p), effacée ensuite")
		}
		if err != nil {
			return nil, errors.New("clé privée SSH illisible")
		}
		return []age.Identity{id}, nil
	}
	if bytes.HasPrefix(data, []byte("age-encryption.org/")) || bytes.HasPrefix(data, []byte("-----BEGIN AGE")) {
		return nil, errors.New("fichier de clé lui-même chiffré : le déchiffrer d'abord (age -d)")
	}
	ids, err := age.ParseIdentities(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("clé privée age illisible : une ligne AGE-SECRET-KEY-1… attendue")
	}
	return ids, nil
}

// decrypt ouvre un fichier chiffré par age.
func decrypt(file string, ids []age.Identity) (*os.File, io.Reader, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, nil, err
	}
	r, err := age.Decrypt(f, ids...)
	if err != nil {
		f.Close()
		var no *age.NoIdentityMatchError
		if errors.As(err, &no) {
			return nil, nil, errors.New("cette clé privée n'ouvre pas la sauvegarde : elle a été chiffrée pour une autre clé publique")
		}
		return nil, nil, fmt.Errorf("déchiffrement : %w", err)
	}
	return f, r, nil
}

// ReadInfo lit system.json.age.
func ReadInfo(file string, ids []age.Identity) (prepare.SystemInfo, error) {
	var info prepare.SystemInfo
	f, r, err := decrypt(file, ids)
	if err != nil {
		return info, err
	}
	defer f.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return info, fmt.Errorf("system.json : %w", err)
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return info, fmt.Errorf("system.json : %w", err)
	}
	if info.Version != 1 {
		return info, fmt.Errorf("system.json de version %d, inconnue de cet agent : le mettre à jour", info.Version)
	}
	for _, p := range append(append([]string(nil), info.Paths...), info.Manifest...) {
		if !strings.HasPrefix(p, "/") || !cleanName(p[1:]) {
			return info, fmt.Errorf("system.json : dossier %q inattendu", p)
		}
	}
	return info, nil
}

// OpenGz rend de quoi relire un fichier .gz.age autant de fois que nécessaire : il reste
// chiffré sur le disque.
func OpenGz(file string, ids []age.Identity) Opener {
	return func() (io.ReadCloser, error) {
		f, r, err := decrypt(file, ids)
		if err != nil {
			return nil, err
		}
		gz, err := gzip.NewReader(r)
		if err != nil {
			f.Close()
			return nil, err
		}
		return readCloser{gz, f}, nil
	}
}

type readCloser struct {
	io.Reader
	io.Closer
}

// linkAt crée dans r un second nom, name, au fichier first du dossier ouvert from. Un lien
// symbolique n'est pas suivi.
func linkAt(from *os.File, first string, r *os.Root, name string) error {
	to, err := r.Open(".")
	if err != nil {
		return err
	}
	defer to.Close()
	return unix.Linkat(int(from.Fd()), first, int(to.Fd()), name, 0)
}

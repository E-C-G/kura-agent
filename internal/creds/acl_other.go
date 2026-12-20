//go:build !windows

package creds

import "github.com/E-C-G/kura-agent/internal/secdir"

// secureDir : dossier du coffre, jamais un lien ni le dossier d'un autre compte, en 0700.
func secureDir(dir string) error { return secdir.CheckOwnDir(dir) }

package systemd

import (
	"testing"

	"github.com/E-C-G/kura-agent/internal/creds"
)

// L'unité complémentaire désigne les fichiers que le coffre Linux écrit.
func TestCredstoreMatchesVault(t *testing.T) {
	if CredstoreDir != creds.CredstoreDir || CredentialPrefix != creds.Prefix {
		t.Fatalf("systemd : %s/%s* ; coffre : %s/%s*", CredstoreDir, CredentialPrefix, creds.CredstoreDir, creds.Prefix)
	}
}

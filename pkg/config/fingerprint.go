package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
)

// TextSHA256 : empreinte SHA-256 (hexadécimale) d'un texte de configuration, sans tenir
// compte de ce qu'un copier-coller change d'ordinaire : marque d'ordre des octets UTF-8 en
// tête, fins de ligne CRLF ou LF, retours à la ligne en fin de texte.
//
// La console kura-ctl calcule cette empreinte sur la configuration importée d'un poste
// (copiée depuis l'icône, collée dans le navigateur) ; config apply --expect-sha256
// l'accepte à côté de l'empreinte exacte du fichier. Le résultat ne doit pas changer
// d'une version à l'autre : TestTextSHA256 en fixe les valeurs.
func TextSHA256(data []byte) string {
	h := sha256.Sum256(normalizeText(data))
	return hex.EncodeToString(h[:])
}

func normalizeText(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	return bytes.TrimRight(data, "\n")
}

// Package pra définit le certificat de PRA (EVO-22) : un document daté, par poste, qui
// consigne le résultat d'un test de restauration (kura-agent verify) et ses mesures,
// signé par la clé Ed25519 propre au poste.
//
// Format (JSON) :
//
//	{"format":"kura-pra","v":1,"alg":"ed25519","key":"SHA256:…",
//	 "payload":"<base64>","sig":"<base64>"}
//
// La signature porte sur les octets exacts de payload (le JSON de Payload), pour éviter
// toute question de forme canonique. key est l'empreinte de la clé publique du poste.
//
// Le paquet est public (pkg/) : l'agent signe, la console kura-ctl vérifie et édite le
// PDF ; un seul code fait foi des deux côtés.
package pra

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Format, version et algorithme du certificat.
const (
	FormatName = "kura-pra"
	Version    = 1
	Algorithm  = "ed25519"
	// Ext : extension des fichiers de certificat.
	Ext = ".kura-pra.json"
	// MaxSize : taille maximale d'un certificat lu.
	MaxSize = 1 << 20
)

// Résultats d'un test qui donnent un certificat (un test en échec n'en donne aucun).
const (
	ResultOK      = "ok"
	ResultPartial = "partial"
)

// Envelope : le fichier .kura-pra.json.
type Envelope struct {
	Format  string `json:"format"`
	V       int    `json:"v"`
	Alg     string `json:"alg"`
	Key     string `json:"key"`     // empreinte de la clé publique (Fingerprint)
	Payload []byte `json:"payload"` // JSON de Payload, signé tel quel
	Sig     []byte `json:"sig"`
}

// Payload : ce que le poste atteste. Ni chemin de fichier restauré, ni nom de fichier,
// ni secret : des nombres, des identifiants de jobs et de préparations, leurs sources.
// Champs ajoutés, jamais renommés.
type Payload struct {
	Number   string    `json:"number"` // numéro du certificat : <poste>-AAAAMMJJ-HHMM
	IssuedAt time.Time `json:"issued_at"`
	RunID    string    `json:"run_id"` // test de restauration (verify-AAAA-MM-JJ_HHMM)
	Result   string    `json:"result"` // ok | partial
	Message  string    `json:"message,omitempty"`

	// Identité.
	Host    string `json:"host"`
	Profile string `json:"profile,omitempty"` // profile.name
	Bucket  string `json:"bucket"`
	// Client : laissé vide par l'agent, qui ne le connaît pas ; la console le tient de sa base.
	Client string  `json:"client,omitempty"`
	System *System `json:"system,omitempty"`

	Test     Test           `json:"test"`
	Scope    Scope          `json:"scope"`
	RPO      RPO            `json:"rpo"`
	RTO      RTO            `json:"rto"`
	Jobs     []JobCheck     `json:"jobs"`
	Prepares []PrepareCheck `json:"prepares,omitempty"`
	Versions Versions       `json:"versions"`
	Warnings []string       `json:"warnings,omitempty"`
}

// System : système du poste.
type System struct {
	OS     string `json:"os"` // windows, linux, darwin
	Name   string `json:"name,omitempty"`
	Build  string `json:"build,omitempty"`
	Arch   string `json:"arch"`
	Kernel string `json:"kernel,omitempty"`
}

// Test : le test de restauration consigné.
type Test struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	Scheduled bool      `json:"scheduled,omitempty"` // lancé par run (test planifié)
}

// Scope : périmètre du test.
type Scope struct {
	Jobs     []ScopeJob     `json:"jobs"`
	Prepares []ScopePrepare `json:"prepares,omitempty"`
	Excluded []Excluded     `json:"excluded,omitempty"`
}

// ScopeJob : un job testé.
type ScopeJob struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Source      string `json:"source"` // dossier sauvegardé, ou préparation:<id>
	Destination string `json:"destination"`
	Prepare     string `json:"prepare,omitempty"`
}

// ScopePrepare : une préparation dont le résultat est testé.
type ScopePrepare struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Engine string `json:"engine,omitempty"`
	Input  string `json:"input,omitempty"`
}

// Excluded : un job de la configuration laissé hors du test, et pourquoi.
type Excluded struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// RPO : perte de données possible, constatée sur l'historique du poste.
type RPO struct {
	// LastSuccess : dernière sauvegarde réussie au moment du test, et son âge.
	LastSuccess     *time.Time `json:"last_success,omitempty"`
	LastSuccessAgeS float64    `json:"last_success_age_s,omitempty"`
	// WindowFrom, WindowTo : période observée (30 jours avant le test, raccourcie si
	// l'historique commence après).
	WindowFrom time.Time `json:"window_from"`
	WindowTo   time.Time `json:"window_to"`
	// MaxGapS : plus grand écart entre deux sauvegardes réussies (ou entre la dernière
	// et le test), même règle que kura-agent history ; nil : historique illisible.
	MaxGapS *float64 `json:"max_gap_s"`
	// SuccessRate : sauvegardes réussies sur les prévues (sur les faites si la
	// planification est inconnue), de 0 à 1 ; nil : aucune exécution.
	SuccessRate *float64 `json:"success_rate"`
	Planned     *int     `json:"planned"`
	Executed    int      `json:"executed"`
	Succeeded   int      `json:"succeeded"`
}

// RTO : durée de reprise, mesurée sur l'échantillon, et estimation pour tout restaurer.
type RTO struct {
	DurationS     float64 `json:"duration_s"`     // durée réelle du test (téléchargement et contrôles)
	DownloadS     float64 `json:"download_s"`     // téléchargement seul
	Bytes         int64   `json:"bytes"`          // volume relu
	Files         int     `json:"files"`          // fichiers relus
	ThroughputBps int64   `json:"throughput_bps"` // débit du téléchargement
	// TotalBytes, TotalFiles : état des jobs testés dans le bucket ; EstimatedFullS :
	// TotalBytes au débit mesuré, une estimation, jamais une mesure (0 : débit inconnu).
	TotalBytes     int64   `json:"total_bytes"`
	TotalFiles     int     `json:"total_files"`
	EstimatedFullS float64 `json:"estimated_full_s"`
}

// JobCheck : vérifications d'un job.
type JobCheck struct {
	ID              string  `json:"id"`
	Result          string  `json:"result"` // ok | partial | failed
	Files           int     `json:"files"`
	Bytes           int64   `json:"bytes"`
	Sampled         int     `json:"sampled"`
	TotalFiles      int     `json:"total_files"`
	TotalBytes      int64   `json:"total_bytes"`
	ETagOK          int     `json:"etag_ok"`
	ETagUnchecked   int     `json:"etag_unchecked,omitempty"`
	SourceOK        int     `json:"source_ok"`
	SourceChanged   int     `json:"source_changed,omitempty"`
	SourceDifferent int     `json:"source_different,omitempty"`
	Different       int     `json:"different,omitempty"`
	Unreadable      int     `json:"unreadable,omitempty"`
	NotTested       int     `json:"not_tested,omitempty"`
	Quarantined     int     `json:"quarantined,omitempty"`
	Checks          []Check `json:"checks,omitempty"`
	Message         string  `json:"message,omitempty"`
	// ContentUnchecked : fichiers relus, aucun contrôlé dans son contenu (chiffrés en
	// structure seule, ou taille seule) ; absent des certificats antérieurs.
	ContentUnchecked bool `json:"content_unchecked,omitempty"`
}

// Check : un type de contrôle sur les fichiers d'un job (zip, pg_dump, age…).
type Check struct {
	Type    string `json:"type"`
	Result  string `json:"result"` // ok | structure_only | failed | not_tested
	Files   int    `json:"files"`
	Entries int    `json:"entries,omitempty"`
}

// PrepareCheck : contrôle d'un résultat de préparation.
type PrepareCheck struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Engine string `json:"engine,omitempty"`
	Result string `json:"result"`
	Check  string `json:"check"` // crc, pg_restore_list, restore_verifyonly, structure_only…
	Files  int    `json:"files"`
}

// Versions : logiciels du poste au moment du test.
type Versions struct {
	Agent        string            `json:"agent"`
	AWSCLI       string            `json:"aws_cli,omitempty"`
	Tools        map[string]string `json:"tools,omitempty"`
	ConfigSHA256 string            `json:"config_sha256,omitempty"`
}

// Validate vérifie ce qu'un certificat doit dire.
func (p Payload) Validate() error {
	switch {
	case p.Number == "" || p.RunID == "":
		return errors.New("certificat sans numéro ou sans test")
	case p.Host == "" || p.Bucket == "":
		return errors.New("certificat sans poste ou sans bucket")
	case p.Result != ResultOK && p.Result != ResultPartial:
		return fmt.Errorf("résultat %q : seul un test réussi ou partiel donne un certificat", p.Result)
	case p.IssuedAt.IsZero() || p.Test.StartedAt.IsZero():
		return errors.New("certificat sans date")
	case !numberOK(p.Number):
		return fmt.Errorf("numéro de certificat %q : lettres, chiffres, « . », « _ » et « - » seulement, 128 au plus", p.Number)
	case !hostOK(p.Host):
		return errors.New("nom du poste illisible : caractère de contrôle ou séparateur de chemin, ou plus de 253 caractères")
	}
	return nil
}

// numberOK : numéro sûr dans un nom de fichier ou une adresse ([A-Za-z0-9._-], sans
// commencer par un point). kura-agent le tire du nom du poste réduit (Slug).
func numberOK(s string) bool {
	if s == "" || len(s) > 128 || s[0] == '.' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// hostOK : nom du poste affichable tel quel : ni caractère de contrôle, ni « / » ou
// « \ », 253 caractères au plus.
func hostOK(s string) bool {
	if len(s) > 253 {
		return false
	}
	for _, c := range s {
		if c < 0x20 || c == 0x7f || c == '/' || c == '\\' || c >= 0x80 && c < 0xa0 {
			return false
		}
	}
	return true
}

// Fingerprint : empreinte d'une clé publique, « SHA256: » suivi du SHA-256 de la clé en
// base64 sans remplissage (comme ssh-keygen -l).
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// PublicKeyText : clé publique en base64, telle que la console la garde.
func PublicKeyText(pub ed25519.PublicKey) string { return base64.StdEncoding.EncodeToString(pub) }

// ParsePublicKey relit une clé publique en base64 (PublicKeyText).
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace([]byte(s))))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("clé publique illisible (32 octets en base64 attendus)")
	}
	return ed25519.PublicKey(b), nil
}

// Sign signe un certificat et renvoie le fichier .kura-pra.json.
func Sign(p Payload, key ed25519.PrivateKey) ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	pub := key.Public().(ed25519.PublicKey)
	env := Envelope{Format: FormatName, V: Version, Alg: Algorithm, Key: Fingerprint(pub),
		Payload: body, Sig: ed25519.Sign(key, body)}
	out, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// Erreurs de lecture et de vérification.
var (
	ErrFormat    = errors.New("ce fichier n'est pas un certificat de PRA kura (.kura-pra.json)")
	ErrKey       = errors.New("certificat signé par une autre clé que celle donnée")
	ErrSignature = errors.New("signature invalide : certificat altéré ou fabriqué")
)

// Parse relit un certificat sans vérifier sa signature (voir Verify).
func Parse(data []byte) (Envelope, Payload, error) {
	if len(data) > MaxSize {
		return Envelope{}, Payload{}, ErrFormat
	}
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil || env.Format != FormatName {
		return Envelope{}, Payload{}, ErrFormat
	}
	if env.V != Version || env.Alg != Algorithm {
		return Envelope{}, Payload{}, fmt.Errorf("certificat de version %d (%s) inconnue de cette version : mettre à jour", env.V, env.Alg)
	}
	if len(env.Sig) != ed25519.SignatureSize || len(env.Payload) == 0 {
		return Envelope{}, Payload{}, ErrFormat
	}
	var p Payload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return Envelope{}, Payload{}, ErrFormat
	}
	return env, p, nil
}

// Verify relit un certificat et vérifie sa signature avec la clé publique du poste :
// empreinte de la clé égale, signature valide sur payload, contenu cohérent.
func Verify(data []byte, pub ed25519.PublicKey) (Payload, error) {
	env, p, err := Parse(data)
	if err != nil {
		return Payload{}, err
	}
	if len(pub) != ed25519.PublicKeySize || env.Key != Fingerprint(pub) {
		return Payload{}, ErrKey
	}
	if !ed25519.Verify(pub, env.Payload, env.Sig) {
		return Payload{}, ErrSignature
	}
	if err := p.Validate(); err != nil {
		return Payload{}, err
	}
	return p, nil
}

// Digest : empreinte du certificat, SHA-256 en hexadécimal des octets signés (payload),
// indépendante de la mise en forme du fichier.
func Digest(env Envelope) string {
	sum := sha256.Sum256(env.Payload)
	return hex.EncodeToString(sum[:])
}

package config

import (
	"fmt"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Verify règle le test de restauration (kura-agent verify, EVO-04) : à intervalle
// régulier, un échantillon des dernières versions est relu depuis le bucket et contrôlé.
// Section facultative : sans elle, aucun test n'est planifié et la commande manuelle
// prend les valeurs par défaut.
type Verify struct {
	// Every : intervalle entre deux tests planifiés (de 1d à 90d) ; off : jamais
	// planifié, commande manuelle seule. Absent : 7d.
	Every Every `yaml:"every"`
	// SampleFiles : fichiers tirés au hasard par job de fichiers (0 : aucun, ces jobs
	// finissent partiels). Absent : 20.
	SampleFiles *int `yaml:"sample_files"`
	// MaxBytes : plafond téléchargé par test. Absent : 5GB.
	MaxBytes *Size `yaml:"max_bytes"`
	// Jobs : jobs testés ; vide : tous.
	Jobs []string `yaml:"jobs"`
	// Timeout : durée maximale d'un test. Absent : 2h.
	Timeout Duration `yaml:"timeout"`
	// Report : destination du bilan du test (check healthchecks dédié, recommandé) ;
	// absent : notify.report (signal /log sur le check de la sauvegarde, ou message
	// verify_finished du webhook).
	Report *Report `yaml:"report"`
	// Certificate : chaque test planifié réussi ou partiel produit un certificat de PRA
	// signé (EVO-22), avec la clé de signature du coffre (credential:pra-signing).
	Certificate bool `yaml:"certificate"`
}

// Valeurs par défaut et bornes de la section verify.
const (
	DefaultVerifyEvery       = 7 * 24 * time.Hour
	MinVerifyEvery           = 24 * time.Hour
	MaxVerifyEvery           = 90 * 24 * time.Hour
	DefaultVerifySampleFiles = 20
	DefaultVerifyMaxBytes    = 5 * GB
	DefaultVerifyTimeout     = 2 * time.Hour
)

// Every est l'intervalle des tests planifiés : une durée en jours (7d), ou off.
type Every struct {
	Duration time.Duration
	Off      bool
	Raw      string
}

// UnmarshalYAML implémente yaml.Unmarshaler.
func (e *Every) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return fmt.Errorf("ligne %d : intervalle attendu (ex. 7d, ou off)", n.Line)
	}
	t := strings.TrimSpace(s)
	if strings.EqualFold(t, "off") {
		*e = Every{Off: true, Raw: s}
		return nil
	}
	d, err := ParseDuration(t)
	if err != nil {
		return fmt.Errorf("ligne %d : intervalle invalide %q (ex. 7d, 30d, ou off)", n.Line, s)
	}
	*e = Every{Duration: d, Raw: s}
	return nil
}

// MarshalYAML implémente yaml.Marshaler (utile à kura-ctl).
func (e Every) MarshalYAML() (any, error) {
	switch {
	case e.Raw != "":
		return e.Raw, nil
	case e.Off:
		return "off", nil
	case e.Duration%(24*time.Hour) == 0 && e.Duration > 0:
		return fmt.Sprintf("%dd", e.Duration/(24*time.Hour)), nil
	}
	return e.Duration.String(), nil
}

// VerifySettings : valeurs effectives de la section verify (défauts compris), même
// quand elle est absente.
type VerifySettings struct {
	Configured  bool          // section verify présente
	Every       time.Duration // 0 : jamais planifié
	SampleFiles int
	MaxBytes    int64
	Jobs        []string
	Timeout     time.Duration
	Report      *Report // verify.report ; nil : notify.report
	Certificate bool    // verify.certificate
}

// VerifySettings renvoie les réglages du test de restauration.
func (c *Config) VerifySettings() VerifySettings {
	s := VerifySettings{SampleFiles: DefaultVerifySampleFiles, MaxBytes: int64(DefaultVerifyMaxBytes),
		Timeout: DefaultVerifyTimeout}
	v := c.Verify
	if v == nil {
		return s
	}
	s.Configured = true
	switch {
	case v.Every.Off:
	case v.Every.Duration > 0:
		s.Every = v.Every.Duration
	default:
		s.Every = DefaultVerifyEvery
	}
	if v.SampleFiles != nil {
		s.SampleFiles = *v.SampleFiles
	}
	if v.MaxBytes != nil {
		s.MaxBytes = v.MaxBytes.Bytes
	}
	if v.Timeout.Duration > 0 {
		s.Timeout = v.Timeout.Duration
	}
	s.Jobs = v.Jobs
	s.Report = v.Report
	s.Certificate = v.Certificate
	return s
}

// validateVerify vérifie la section verify.
func (c *Config) validateVerify(add func(field, format string, a ...any)) {
	v := c.Verify
	if v == nil {
		return
	}
	if !v.Every.Off && v.Every.Raw != "" && (v.Every.Duration < MinVerifyEvery || v.Every.Duration > MaxVerifyEvery ||
		v.Every.Duration%(24*time.Hour) != 0) {
		add("verify.every", "de 1d à 90d (jours entiers), ou off ; reçu %q", v.Every.Raw)
	}
	if v.SampleFiles != nil && (*v.SampleFiles < 0 || *v.SampleFiles > 10000) {
		add("verify.sample_files", "entre 0 et 10000 attendu, reçu %d", *v.SampleFiles)
	}
	if v.MaxBytes != nil && v.MaxBytes.Bytes <= 0 {
		add("verify.max_bytes", "volume supérieur à 0 attendu (ex. 5GB)")
	}
	if v.Timeout.Duration < 0 {
		add("verify.timeout", "durée négative")
	}
	seen := map[string]bool{}
	for i, id := range v.Jobs {
		f := fmt.Sprintf("verify.jobs[%d]", i)
		switch _, ok := c.Job(id); {
		case !ok:
			add(f, "job %q inconnu", id)
		case seen[id]:
			add(f, "job %q déjà cité", id)
		}
		seen[id] = true
	}
	if v.Report != nil {
		validateReport("verify.report", v.Report, add)
	}
}

// EncryptedJobs : jobs qui envoient un résultat chiffré (gpg, age) ; le test n'en relit
// que la structure.
func (c *Config) EncryptedJobs() []string {
	var out []string
	for _, j := range c.Jobs {
		if p, ok := c.PrepareByID(j.Prepare); ok && (p.Type == PrepareGPG || p.Type == PrepareAge) {
			out = append(out, j.ID)
		}
	}
	return out
}

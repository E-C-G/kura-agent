package main

import (
	"crypto/ed25519"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/E-C-G/kura-agent/internal/certificate"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/verify"
	"github.com/E-C-G/kura-agent/pkg/pra"
)

// Codes de sortie de kura-agent certificate.
const (
	exitCertOK        = 0
	exitCertInvalid   = 2 // --verify : signature invalide, autre clé, fichier illisible
	exitCertNone      = 3 // aucun test, test sans certificat possible, fichier illisible
	exitCertRefused   = 4 // options, droits
	exitCertNoKeyCode = verify.ExitCertificate
)

func cmdCertificate(args []string) int {
	return runCertificate(args, os.Stdout, os.Stderr, realVerifyDeps())
}

func runCertificate(args []string, stdout, stderr io.Writer, d verifyDeps) int {
	fs := flag.NewFlagSet("certificate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", paths.ConfigFile(), "fichier de configuration installé")
	last := fs.Bool("last", false, "certificat du dernier test, produit depuis verify.json s'il n'existe pas encore")
	list := fs.Bool("list", false, "certificats gardés sur le poste")
	pub := fs.Bool("public-key", false, "clé publique du poste et son empreinte")
	check := fs.String("verify", "", "vérifie la signature d'un certificat (FICHIER)")
	keyText := fs.String("key", "", "avec --verify : clé publique en base64 (sinon celle du poste)")
	asJSON := fs.Bool("json", false, "sortie JSON (--last : le certificat signé)")
	if err := fs.Parse(args); err != nil {
		return exitCertRefused
	}
	modes := 0
	for _, b := range []bool{*last, *list, *pub, *check != ""} {
		if b {
			modes++
		}
	}
	if fs.NArg() > 0 || modes != 1 || (*keyText != "" && *check == "") {
		fmt.Fprintln(stderr, "usage : kura-agent certificate --last | --list | --public-key | --verify FICHIER [--key CLÉ] [--json]")
		return exitCertRefused
	}
	// Seule la vérification avec une clé donnée se passe du coffre et des droits.
	if *check == "" || *keyText == "" {
		if err := d.checkAdmin(); err != nil {
			fmt.Fprintf(stderr, "Refusé : %v\n", err)
			return exitCertRefused
		}
	}
	switch {
	case *pub:
		return certPublicKey(stdout, stderr, d, *asJSON)
	case *list:
		return certList(stdout, stderr, d, *asJSON)
	case *check != "":
		return certVerify(stdout, stderr, d, *check, *keyText, *asJSON)
	}
	return certLast(stdout, stderr, d, *cfgPath, *asJSON)
}

func certPublicKey(stdout, stderr io.Writer, d verifyDeps, asJSON bool) int {
	key, err := certificate.LoadKey(d.secret)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCertNoKeyCode
	}
	p := key.Public().(ed25519.PublicKey)
	if asJSON {
		writeJSON(stdout, map[string]string{"algorithm": pra.Algorithm, "public_key": pra.PublicKeyText(p), "fingerprint": pra.Fingerprint(p)})
		return exitCertOK
	}
	fmt.Fprintf(stdout, "Clé publique (ed25519) : %s\nEmpreinte : %s\n", pra.PublicKeyText(p), pra.Fingerprint(p))
	return exitCertOK
}

// certEntry : un certificat en JSON (--list).
type certEntry struct {
	File      string    `json:"file"`
	Number    string    `json:"number,omitempty"`
	Result    string    `json:"result,omitempty"`
	StartedAt time.Time `json:"started_at,omitzero"`
	RunID     string    `json:"run_id,omitempty"`
	Digest    string    `json:"sha256,omitempty"`
	Key       string    `json:"key,omitempty"`
	Error     string    `json:"error,omitempty"`
}

func certList(stdout, stderr io.Writer, d verifyDeps, asJSON bool) int {
	list, err := certStore(d).List()
	if err != nil {
		fmt.Fprintf(stderr, "certificats illisibles : %v\n", err)
		return exitCertNone
	}
	if asJSON {
		out := []certEntry{}
		for _, e := range list {
			c := certEntry{File: e.File}
			if e.Err != nil {
				c.Error = e.Err.Error()
			} else {
				c.Number, c.Result, c.StartedAt, c.RunID = e.Payload.Number, e.Payload.Result, e.Payload.Test.StartedAt, e.Payload.RunID
				c.Digest, c.Key = e.Digest, e.Envelope.Key
			}
			out = append(out, c)
		}
		writeJSON(stdout, out)
		return exitCertOK
	}
	if len(list) == 0 {
		fmt.Fprintf(stdout, "aucun certificat de PRA dans %s\n", d.certDir)
		return exitCertOK
	}
	fmt.Fprintf(stdout, "Certificats de PRA (%s) :\n", d.certDir)
	for _, e := range list {
		if e.Err != nil {
			fmt.Fprintf(stdout, "  %s : illisible (%v)\n", e.File, e.Err)
			continue
		}
		fmt.Fprintf(stdout, "  %s  %-7s  %s  %s\n", e.Payload.Test.StartedAt.Local().Format("02/01/2006 15:04"),
			verify.Label(e.Payload.Result), e.Payload.Number, e.Digest[:16])
	}
	return exitCertOK
}

func certVerify(stdout, stderr io.Writer, d verifyDeps, file, keyText string, asJSON bool) int {
	var pub ed25519.PublicKey
	if keyText != "" {
		k, err := pra.ParsePublicKey(keyText)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCertRefused
		}
		pub = k
	} else {
		key, err := certificate.LoadKey(d.secret)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCertNoKeyCode
		}
		pub = key.Public().(ed25519.PublicKey)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCertInvalid
	}
	p, err := pra.Verify(data, pub)
	if err != nil {
		fmt.Fprintf(stderr, "INVALIDE : %v\n", err)
		return exitCertInvalid
	}
	env, _, _ := pra.Parse(data)
	if asJSON {
		writeJSON(stdout, map[string]any{"valid": true, "sha256": pra.Digest(env), "key": env.Key, "payload": p})
		return exitCertOK
	}
	fmt.Fprintf(stdout, "Signature valide (clé %s)\n", env.Key)
	fmt.Fprint(stdout, certificate.Text(p, pra.Digest(env), env.Key))
	return exitCertOK
}

// certLast : certificat du dernier test. S'il existe, il est affiché ; sinon il est
// produit depuis verify.json (test complet réussi ou partiel), sans refaire le test.
func certLast(stdout, stderr io.Writer, d verifyDeps, cfgPath string, asJSON bool) int {
	r, err := verify.ReadLast(d.resultFile)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCertNone
	}
	if r == nil {
		fmt.Fprintln(stderr, "aucun test de restauration enregistré : lancer kura-agent verify --certificate")
		return exitCertNone
	}
	store := certStore(d)
	e, err := store.ForRun(r.RunID)
	if err != nil {
		fmt.Fprintf(stderr, "certificats illisibles : %v\n", err)
		return exitCertNone
	}
	if e == nil {
		switch {
		case r.Partial:
			fmt.Fprintf(stderr, "le dernier test (%s) ne portait que sur certains jobs (--job) : pas de certificat\n", r.RunID)
			return exitCertNone
		case r.Result != verify.ResultOK && r.Result != verify.ResultPartial:
			fmt.Fprintf(stderr, "le dernier test (%s) est %s : pas de certificat\n", r.RunID, verify.Label(r.Result))
			return exitCertNone
		}
		cfg, _, err := d.loadConfig(cfgPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCertNone
		}
		if _, err := issueCertificate(cfg, *r, d); err != nil {
			fmt.Fprintf(stderr, "certificat de PRA refusé : %v\n", err)
			return exitCertNoKeyCode
		}
		if e, err = store.ForRun(r.RunID); err != nil || e == nil {
			fmt.Fprintf(stderr, "certificat écrit mais illisible : %v\n", err)
			return exitCertNone
		}
	}
	if asJSON {
		stdout.Write(e.Data)
		return exitCertOK
	}
	fmt.Fprint(stdout, certificate.Text(e.Payload, e.Digest, e.Envelope.Key))
	fmt.Fprintf(stdout, "Fichier : %s\n", filepath.Join(d.certDir, e.File))
	return exitCertOK
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

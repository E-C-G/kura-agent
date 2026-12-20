// Package certificate produit et garde les certificats de PRA du poste (EVO-22) : à la
// fin d'un test de restauration réussi ou partiel (kura-agent verify), le résultat, le
// RPO constaté sur l'historique et le RTO mesuré sont consignés dans un certificat
// signé par la clé Ed25519 du poste (format pkg/pra), écrit dans
// <données>/certificates/. Les 24 derniers sont gardés.
//
// La clé privée vient du coffre (credential:pra-signing), remise par le paquet .kura de
// la console ; elle n'est jamais écrite en clair ni dans un journal. Les certificats ne
// sont jamais envoyés dans le bucket : la console ne les y lirait pas, et un attaquant
// sur le poste pourrait les y remplacer.
package certificate

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/internal/history"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/verify"
	"github.com/E-C-G/kura-agent/pkg/config"
	"github.com/E-C-G/kura-agent/pkg/pack"
	"github.com/E-C-G/kura-agent/pkg/pra"
)

// Keep : certificats gardés sur le poste.
const Keep = 24

// RPOWindow : période de l'historique observée pour le RPO.
const RPOWindow = 30 * 24 * time.Hour

// KeyRef : référence de la clé de signature dans le coffre.
const KeyRef = "credential:" + pack.SigningCredential

// ErrNoKey : clé de signature absente du coffre.
var ErrNoKey = errors.New("clé de signature absente du coffre (" + KeyRef + ") : importer le paquet « clé de signature seule » préparé par la console (kura-agent import)")

// LoadKey lit la clé de signature du poste ; resolve : coffre (credential:<nom>).
func LoadKey(resolve func(ref string) (string, error)) (ed25519.PrivateKey, error) {
	if resolve == nil {
		return nil, ErrNoKey
	}
	v, err := resolve(KeyRef)
	if errors.Is(err, creds.ErrNotFound) {
		return nil, ErrNoKey
	}
	if err != nil {
		return nil, fmt.Errorf("clé de signature illisible : %w", err)
	}
	return pack.SigningKey(v)
}

// Inputs : ce qu'un certificat consigne, en plus du résultat du test.
type Inputs struct {
	Result  verify.Result
	Config  *config.Config
	Host    string
	Machine *state.Machine
	// Runs : history.jsonl ; Suspensions : périodes suspendues (history.SuspensionIntervals).
	Runs        []state.Status
	Suspensions []history.Interval
	IssuedAt    time.Time
}

// Build compose le certificat d'un test.
func Build(in Inputs) pra.Payload {
	r := in.Result
	p := pra.Payload{
		Number:   Number(in.Host, r.StartedAt),
		IssuedAt: in.IssuedAt,
		RunID:    r.RunID,
		Result:   r.Result,
		Message:  r.Message,
		Host:     in.Host,
		Test:     pra.Test{StartedAt: r.StartedAt, EndedAt: r.EndedAt, Scheduled: r.Scheduled},
		Jobs:     []pra.JobCheck{},
		Versions: pra.Versions{Agent: r.Tools["agent"], AWSCLI: r.Tools["aws_cli"], ConfigSHA256: r.ConfigSHA256},
		Warnings: r.Warnings,
	}
	if len(r.Tools) > 0 {
		p.Versions.Tools = map[string]string{}
		for k, v := range r.Tools {
			if k != "agent" && k != "aws_cli" {
				p.Versions.Tools[k] = v
			}
		}
		if len(p.Versions.Tools) == 0 {
			p.Versions.Tools = nil
		}
	}
	if m := in.Machine; m != nil {
		p.System = &pra.System{OS: m.OS, Name: m.OSName, Build: m.OSBuild, Arch: m.Arch, Kernel: m.Kernel}
		if p.Versions.AWSCLI == "" {
			p.Versions.AWSCLI = m.AWSCLIVersion
		}
	}
	cfg := in.Config
	if cfg != nil {
		p.Profile, p.Bucket = cfg.Profile.Name, cfg.Profile.Bucket
	}

	// Périmètre et vérifications.
	tested := map[string]bool{}
	for _, j := range r.Jobs {
		tested[j.ID] = true
		sj := pra.ScopeJob{ID: j.ID, Prepare: j.Prepare}
		if cfg != nil {
			if cj, ok := cfg.Job(j.ID); ok {
				sj.Name, sj.Destination = cj.Name, cj.Destination
				sj.Source = cj.Source
			}
		}
		if j.Prepare != "" {
			// Source d'un job de préparation : la zone staging du poste, sans intérêt ; on
			// dit la préparation.
			sj.Source = "préparation " + j.Prepare
		}
		p.Scope.Jobs = append(p.Scope.Jobs, sj)
		jc := pra.JobCheck{ID: j.ID, Result: j.Result, Files: j.Files, Bytes: j.Bytes, Sampled: j.Sampled,
			TotalFiles: j.TotalFiles, TotalBytes: j.TotalBytes, ETagOK: j.ETagOK, ETagUnchecked: j.ETagUnchecked,
			SourceOK: j.SourceOK, SourceChanged: j.SourceChanged, SourceDifferent: j.SourceDifferent,
			Different: j.Different, Unreadable: j.Unreadable, NotTested: j.NotTested, Quarantined: j.Quarantined,
			Message: j.Message, ContentUnchecked: j.ContentUnchecked}
		for _, c := range j.Checks {
			jc.Checks = append(jc.Checks, pra.Check{Type: c.Type, Result: c.Result, Files: c.Files, Entries: c.Entries})
		}
		p.Jobs = append(p.Jobs, jc)
		p.RTO.TotalBytes += j.TotalBytes
		p.RTO.TotalFiles += j.TotalFiles
	}
	for _, pr := range r.Prepares {
		p.Scope.Prepares = append(p.Scope.Prepares, pra.ScopePrepare{ID: pr.ID, Type: pr.Type, Engine: pr.Engine, Input: pr.Input})
		p.Prepares = append(p.Prepares, pra.PrepareCheck{ID: pr.ID, Type: pr.Type, Engine: pr.Engine, Result: pr.Result,
			Check: pr.Check, Files: pr.Files})
	}
	if cfg != nil {
		for _, j := range cfg.Jobs {
			if !tested[j.ID] {
				p.Scope.Excluded = append(p.Scope.Excluded, pra.Excluded{ID: j.ID, Reason: "hors de verify.jobs"})
			}
		}
	}

	// RTO : mesuré sur l'échantillon, estimé pour le reste au même débit.
	p.RTO.DurationS, p.RTO.DownloadS = r.DurationS, r.Phases.DownloadS
	p.RTO.Bytes, p.RTO.Files, p.RTO.ThroughputBps = r.Bytes, r.Files, r.ThroughputBps
	if r.ThroughputBps > 0 {
		p.RTO.EstimatedFullS = float64(p.RTO.TotalBytes) / float64(r.ThroughputBps)
	}

	p.RPO = rpo(in)
	return p
}

// rpo : dernière réussite au moment du test, plus grand écart et taux de réussite sur
// les 30 jours d'avant le test, par le calcul de kura-agent history.
func rpo(in Inputs) pra.RPO {
	r := in.Result
	at := r.StartedAt
	out := pra.RPO{LastSuccess: r.LastSuccess, LastSuccessAgeS: r.LastSuccessAgeS, WindowFrom: at.Add(-RPOWindow), WindowTo: at}
	if len(in.Runs) == 0 {
		return out
	}
	opt := history.Options{Now: at, From: at.Add(-RPOWindow), Suspensions: in.Suspensions, Runs: 0}
	if in.Config != nil {
		s := in.Config.Schedule
		opt.Schedule = &s
		opt.ConfiguredJobs = []string{}
		for _, j := range in.Config.Jobs {
			opt.ConfiguredJobs = append(opt.ConfiguredJobs, j.ID)
		}
	}
	rep := history.Compute(in.Runs, 0, opt)
	out.WindowFrom = rep.Period.From
	sum := rep.Summary
	if sum.LongestGap != nil {
		g := sum.LongestGap.Seconds
		out.MaxGapS = &g
	}
	out.SuccessRate, out.Planned = sum.SuccessRate, sum.Planned
	out.Executed, out.Succeeded = sum.Executed, sum.OK+sum.Warning
	return out
}

// Number : numéro d'un certificat, <poste>-AAAAMMJJ-HHMM (heure locale du test).
func Number(host string, at time.Time) string {
	return Slug(host) + "-" + at.Local().Format("20060102-1504")
}

// Slug : nom du poste réduit à [a-z0-9-] pour un nom de fichier.
func Slug(host string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(host) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
			b.WriteRune(c)
		case c == '.', c == '_', c == ' ':
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "poste"
	}
	if len(s) > 63 {
		s = s[:63]
	}
	return s
}

// Store : dossier des certificats du poste.
type Store struct {
	Dir string
	// EnsureDir crée ou vérifie le dossier, réservé à l'agent et aux administrateurs.
	EnsureDir func(dir string) error
}

// Entry : un certificat gardé.
type Entry struct {
	File     string // nom du fichier
	Envelope pra.Envelope
	Payload  pra.Payload
	Digest   string
	Data     []byte
	Err      error // illisible
}

// Issue signe le certificat, l'écrit (pra-<numéro>.kura-pra.json, jamais un
// écrasement) et ne garde que les Keep plus récents.
func (s Store) Issue(p pra.Payload, key ed25519.PrivateKey) (*verify.CertificateRef, error) {
	data, err := pra.Sign(p, key)
	if err != nil {
		return nil, err
	}
	env, _, err := pra.Parse(data)
	if err != nil {
		return nil, err
	}
	if s.EnsureDir != nil {
		if err := s.EnsureDir(s.Dir); err != nil {
			return nil, fmt.Errorf("dossier des certificats : %w", err)
		}
	} else if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, err
	}
	base := "pra-" + p.Number
	name := base + pra.Ext
	var f *os.File
	for i := 2; ; i++ {
		f, err = os.OpenFile(filepath.Join(s.Dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil || !errors.Is(err, os.ErrExist) || i > 99 {
			break
		}
		name = fmt.Sprintf("%s-%d%s", base, i, pra.Ext)
	}
	if err != nil {
		return nil, fmt.Errorf("écriture du certificat : %w", err)
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(filepath.Join(s.Dir, name))
		return nil, fmt.Errorf("écriture du certificat : %w", werr)
	}
	s.prune()
	return &verify.CertificateRef{Number: p.Number, Digest: pra.Digest(env), Key: env.Key, File: name, Signed: data}, nil
}

// prune ne garde que les Keep certificats les plus récents (date du test).
func (s Store) prune() {
	list, err := s.List()
	if err != nil || len(list) <= Keep {
		return
	}
	for _, e := range list[Keep:] {
		os.Remove(filepath.Join(s.Dir, e.File))
	}
}

// List : certificats du dossier, du plus récent au plus ancien (date du test ; un
// fichier illisible en dernier). Dossier absent : aucun.
func (s Store) List() ([]Entry, error) {
	des, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, de := range des {
		if !de.Type().IsRegular() || !strings.HasSuffix(de.Name(), pra.Ext) {
			continue
		}
		e := Entry{File: de.Name()}
		e.Data, e.Err = os.ReadFile(filepath.Join(s.Dir, de.Name()))
		if e.Err == nil {
			e.Envelope, e.Payload, e.Err = pra.Parse(e.Data)
		}
		if e.Err == nil {
			e.Digest = pra.Digest(e.Envelope)
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Err == nil) != (b.Err == nil) {
			return a.Err == nil
		}
		if !a.Payload.Test.StartedAt.Equal(b.Payload.Test.StartedAt) {
			return a.Payload.Test.StartedAt.After(b.Payload.Test.StartedAt)
		}
		return a.File > b.File
	})
	return out, nil
}

// ForRun : certificat d'un test, s'il a été gardé ; nil sinon.
func (s Store) ForRun(runID string) (*Entry, error) {
	list, err := s.List()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Err == nil && list[i].Payload.RunID == runID {
			return &list[i], nil
		}
	}
	return nil, nil
}

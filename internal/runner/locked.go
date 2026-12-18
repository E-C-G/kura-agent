package runner

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/awscli"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Fichiers verrouillés tolérés (jobs[].locked_files).
//
// Une base ouverte par un logiciel (logiciel de gestion, PST…) ne peut pas être lue pendant la
// synchronisation : sans locked_files, le job finit en erreur ou en avertissement chaque
// soir où le logiciel est resté ouvert, et ces alertes finissent par masquer les vraies.
// Avec locked_files, un fichier qui correspond à tolerate et que la CLI n'a pas pu
// ouvrir sur la machine ne compte pas ; il est noté dans locked.json jusqu'à ce qu'une
// synchronisation l'envoie. Le job repasse en avertissement :
//   - tout de suite si le fichier n'a aucune copie dans le bucket ;
//   - passé remind_after (7 jours par défaut) s'il n'est toujours pas parti.
//
// Ne sont jamais tolérés : un refus du bucket, une erreur réseau, un fichier verrouillé
// hors des motifs, plus de max_files fichiers verrouillés d'un coup.

// lockedSplit sépare les fichiers verrouillés d'une synchronisation : chemins relatifs
// tolérés, et ce qui reste à compter comme avant (ignorés et échecs non tolérés).
type lockedSplit struct {
	tolerated []string // chemins relatifs à la source, barres « / »
	skipped   int      // « Skipping file » non tolérés
	failed    int      // échecs de transfert non tolérés
}

func splitLocked(j config.Job, c awscli.Counts) lockedSplit {
	s := lockedSplit{skipped: c.Skipped, failed: c.FailedOther}
	if j.LockedFiles == nil {
		for _, f := range c.Locked {
			if !f.Skipped {
				s.failed++
			}
		}
		return s
	}
	match := awscli.RelMatcher(j.LockedFiles.Tolerate)
	seen := map[string]bool{}
	for _, f := range c.Locked {
		rel, ok := awscli.RelPath(j.Source, f.Path)
		if ok && match(rel) {
			if f.Skipped {
				s.skipped--
			}
			if !seen[rel] {
				seen[rel] = true
				s.tolerated = append(s.tolerated, rel)
			}
			continue
		}
		if !f.Skipped {
			s.failed++
		}
	}
	sort.Strings(s.tolerated)
	return s
}

// tolerateLocked dit si une synchronisation terminée en code 1 ou 2 n'a manqué que des
// fichiers verrouillés tolérés ; il renvoie alors le résultat du job et son message.
func tolerateLocked(j config.Job, code int, c awscli.Counts) (result, msg string, ok bool) {
	if j.LockedFiles == nil || (code != 1 && code != 2) {
		return "", "", false
	}
	s := splitLocked(j, c)
	if len(s.tolerated) == 0 || s.skipped > 0 || s.failed > 0 {
		return "", "", false
	}
	if n, max := len(s.tolerated), j.LockedFiles.MaxFiles; max > 0 && n > max {
		return state.ResultError, fmt.Sprintf("%d fichier(s) verrouillé(s), plus que locked_files.max_files (%d) : verrouillage anormal, "+
			"à examiner ; voir %s.log", n, max, j.ID), true
	}
	return state.ResultOK, fmt.Sprintf("%d fichier(s) verrouillé(s) toléré(s) (locked_files), suivis jusqu'à leur envoi ; voir %s.log",
		len(s.tolerated), j.ID), true
}

// trackLocked met à jour locked.json après la synchronisation réelle d'un job avec
// locked_files, vérifie dans le bucket les fichiers jamais vus, puis passe le job en
// avertissement si un fichier n'a aucune copie ou attend depuis plus de remind_after.
// last : comptes de la dernière tentative (nil si aws n'a pas tourné jusqu'au bout).
func (r *run) trackLocked(ctx context.Context, j config.Job, last *awscli.Counts, js *state.JobStatus, log *slog.Logger) {
	if j.LockedFiles == nil || r.d.LockedFile == "" || r.opt.DryRun {
		return
	}
	st, err := state.ReadLocked(r.d.LockedFile)
	if err != nil {
		log.Warn("fichiers verrouillés : état précédent illisible, repris à zéro", "err", err)
	}
	// Jobs retirés ou sans locked_files : leur suivi n'a plus de sens.
	tracked := map[string]bool{}
	for _, jc := range r.cfg.Jobs {
		if jc.LockedFiles != nil {
			tracked[jc.ID] = true
		}
	}
	for id := range st.Jobs {
		if !tracked[id] {
			delete(st.Jobs, id)
		}
	}
	entries := st.Jobs[j.ID]
	if entries == nil {
		entries = map[string]*state.LockedEntry{}
	}
	now := r.d.Now()
	if last != nil {
		s := splitLocked(j, *last)
		current := map[string]bool{}
		for _, rel := range s.tolerated {
			current[rel] = true
			e := entries[rel]
			if e == nil {
				e = &state.LockedEntry{Since: now}
				entries[rel] = e
			}
			e.Last = now
		}
		// Synchronisation menée à son terme : un fichier suivi qui n'est plus verrouillé
		// est parti (ou n'avait pas changé). Sur un échec, on ne sait pas : on garde.
		if js.Result == state.ResultOK || js.Result == state.ResultWarning {
			for rel := range entries {
				if !current[rel] {
					delete(entries, rel)
				}
			}
		}
	}
	r.checkInBucket(ctx, j, entries, log)
	if len(entries) == 0 {
		delete(st.Jobs, j.ID)
	} else {
		st.Jobs[j.ID] = entries
	}
	if err := state.WriteLocked(r.d.LockedFile, st); err != nil {
		log.Warn("fichiers verrouillés : état non enregistré", "err", err)
	}

	js.Locked = len(entries)
	var missing, overdue []string
	for rel, e := range entries {
		switch {
		case e.InBucket != nil && !*e.InBucket:
			missing = append(missing, rel)
		case now.Sub(e.Since) >= j.LockedFiles.RemindAfter.Duration:
			overdue = append(overdue, rel)
		}
	}
	if len(missing) == 0 && len(overdue) == 0 {
		return
	}
	sort.Strings(missing)
	sort.Strings(overdue)
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, fmt.Sprintf("%d fichier(s) verrouillé(s) sans aucune copie dans le bucket (%s)", len(missing), sample(missing)))
	}
	if len(overdue) > 0 {
		parts = append(parts, fmt.Sprintf("%d fichier(s) verrouillé(s) non sauvegardé(s) depuis plus de %s (%s)",
			len(overdue), days(j.LockedFiles.RemindAfter.Duration), sample(overdue)))
	}
	reminder := strings.Join(parts, " ; ") + " : fermer le logiciel qui les tient ouverts le temps d'une sauvegarde"
	log.Warn("fichiers verrouillés à sauvegarder", "sans_copie", len(missing), "en_retard", len(overdue))
	if js.Result == state.ResultOK {
		js.Result = state.ResultWarning
		js.Message = reminder
	} else if js.Message != "" {
		js.Message += " ; " + reminder
	} else {
		js.Message = reminder
	}
}

// checkInBucket vérifie, pour les fichiers suivis pas encore vérifiés, qu'une copie existe
// sous la destination du job : une liste par dossier (list-objects-v2, délimiteur « / »).
// Une erreur laisse la question ouverte pour l'exécution suivante.
func (r *run) checkInBucket(ctx context.Context, j config.Job, entries map[string]*state.LockedEntry, log *slog.Logger) {
	dirs := map[string][]string{}
	for rel, e := range entries {
		if e.InBucket == nil {
			key := strings.Trim(j.Destination, "/") + "/" + rel
			dir := path.Dir(key) + "/"
			dirs[dir] = append(dirs[dir], rel)
		}
	}
	names := make([]string, 0, len(dirs))
	for d := range dirs {
		names = append(names, d)
	}
	sort.Strings(names)
	env := append(awscli.Env(r.cfg.Profile), r.d.AWSEnv...)
	for _, dir := range names {
		if ctx.Err() != nil {
			return
		}
		var out bytes.Buffer
		lctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		code, err := r.d.Exec.Run(lctx, r.d.AWSCLI, awscli.ListKeysArgs(r.cfg.Profile, dir), env, &out)
		cancel()
		var keys []string
		if err == nil && code == 0 {
			keys, err = awscli.ParseKeys(out.Bytes())
		} else if err == nil {
			err = fmt.Errorf("code %d", code)
		}
		if err != nil {
			log.Warn("fichiers verrouillés : présence dans le bucket non vérifiée, nouvel essai à la prochaine exécution",
				"préfixe", dir, "err", err)
			continue
		}
		have := map[string]bool{}
		for _, k := range keys {
			have[k] = true
		}
		for _, rel := range dirs[dir] {
			in := have[strings.Trim(j.Destination, "/")+"/"+rel]
			entries[rel].InBucket = &in
		}
	}
}

// sample cite au plus trois chemins.
func sample(rels []string) string {
	if len(rels) <= 3 {
		return strings.Join(rels, ", ")
	}
	return strings.Join(rels[:3], ", ") + fmt.Sprintf(", et %d autre(s)", len(rels)-3)
}

// days écrit une durée en jours quand elle en est un multiple.
func days(d time.Duration) string {
	if d >= 24*time.Hour && d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%d j", d/(24*time.Hour))
	}
	return d.String()
}

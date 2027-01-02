package config

import (
	"fmt"
	"os"
	"path"
	"strings"
)

// Préparation system (Linux, EVO-24) : configuration de la machine, compte root et
// logiciels installés à la main, archivés avec leurs propriétaires, droits et ACL.

var systemDefaultPaths = []string{"/etc", "/root", "/usr/local", "/opt", "/var/spool/cron"}

// systemProtected : coffre de Kura, clé qui le chiffre et dossiers de l'agent.
var systemProtected = []string{"/etc/credstore.encrypted", "/var/lib/systemd/credential.secret", "/run/credentials",
	"/etc/kura", "/var/lib/kura", "/var/log/kura"}

var systemCaches = []string{"/root/.cache", "**/__pycache__", "/opt/cache", "/opt/**/cache"}

// SystemDefaultPaths : dossiers archivés quand paths est absent.
func SystemDefaultPaths() []string { return append([]string(nil), systemDefaultPaths...) }

// SystemProtected : chemins jamais archivés, même désignés par paths.
func SystemProtected() []string { return append([]string(nil), systemProtected...) }

// SystemExclusions : motifs toujours exclus, en plus de exclude : chemins protégés et
// caches.
func SystemExclusions() []string { return append(SystemProtected(), systemCaches...) }

// SystemPaths : dossiers archivés par une préparation system ; declared est faux pour
// les dossiers par défaut, dont l'absence sur la machine n'est pas une erreur.
func (p Prepare) SystemPaths() (paths []string, declared bool) {
	if len(p.Paths) > 0 {
		return p.Paths, true
	}
	return SystemDefaultPaths(), false
}

// under : p est dir ou se trouve dessous.
func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// validateSystem vérifie une préparation system ; son chiffrement obligatoire se vérifie
// une fois toutes les préparations lues.
func validateSystem(pr Prepare, f string, opt ValidateOptions, add func(field, format string, a ...any)) {
	if pr.Source != "" || pr.Engine != "" || pr.Host != "" || pr.Port != 0 || pr.Socket != "" || pr.Instance != "" ||
		pr.User != "" || pr.Password != "" || len(pr.Databases) > 0 || pr.Verify || pr.Level != "" || pr.OnLocked != "" ||
		pr.Input != "" || len(pr.Recipients) > 0 {
		add(f, "system prend paths, manifest, exclude et timeout ; les autres clés n'y ont pas cours")
	}
	if pr.DependsOnPreTask != "" {
		add(f+".depends_on_pre_task", "sans objet pour system")
	}
	validateSystemDirs(pr.Paths, f+".paths", opt, add)
	validateSystemDirs(pr.Manifest, f+".manifest", opt, add)
	archived, _ := pr.SystemPaths()
	for i, m := range pr.Manifest {
		for _, p := range archived {
			if under(m, p) || under(p, m) {
				add(fmt.Sprintf("%s.manifest[%d]", f, i), "%q recouvre %q, déjà dans l'archive avec ses droits", m, p)
			}
		}
	}
	for i, e := range pr.Exclude {
		ef := fmt.Sprintf("%s.exclude[%d]", f, i)
		switch {
		case strings.Trim(e, "*/") == "":
			add(ef, "%q : motif vide, ou qui exclurait tout", e)
		case !strings.HasPrefix(e, "/") && !strings.HasPrefix(e, "*"):
			add(ef, "%q : chemin absolu (/opt/app/cache) ou motif commençant par * attendu, sinon rien n'est exclu", e)
		}
	}
}

// validateManifests : chaque dossier de manifest est envoyé par un job ordinaire, sinon
// ses droits ne serviraient à rien.
func (c *Config) validateManifests(add func(field, format string, a ...any)) {
	var sources []string
	for _, j := range c.Jobs {
		if j.Unavailable != "" {
			return // source inconnue sur cette machine : rien à comparer
		}
		if j.Prepare == "" && j.Source != "" {
			sources = append(sources, path.Clean(j.Source))
		}
	}
	for i, pr := range c.Prepare {
		if pr.Type != PrepareSystem {
			continue
		}
		for k, m := range pr.Manifest {
			sent := false
			for _, s := range sources {
				sent = sent || under(m, s)
			}
			if !sent {
				add(fmt.Sprintf("prepare[%d].manifest[%d]", i, k), "%q : aucun job n'envoie ce dossier, ses droits seuls ne serviraient à rien", m)
			}
		}
	}
}

// validateSystemDirs vérifie une liste de dossiers absolus (paths, manifest).
func validateSystemDirs(list []string, field string, opt ValidateOptions, add func(field, format string, a ...any)) {
	for i, p := range list {
		pf := fmt.Sprintf("%s[%d]", field, i)
		if !strings.HasPrefix(p, "/") || path.Clean(p) != p || p == "/" {
			add(pf, "%q : chemin absolu d'un dossier attendu, sans « .. » ni barre finale, autre que /", p)
			continue
		}
		bad := false
		for _, d := range []string{"/proc", "/sys", "/dev", "/run"} {
			if under(p, d) {
				add(pf, "%q : système de fichiers du noyau, rien à sauvegarder", p)
				bad = true
			}
		}
		for _, d := range systemProtected {
			if under(p, d) && !bad {
				add(pf, "%q : dossier de l'agent ou de son coffre, jamais archivé", p)
				bad = true
			}
		}
		for k, o := range list[:i] {
			if under(p, o) || under(o, p) {
				add(pf, "%q recouvre l'entrée %d (%q)", p, k+1, o)
				bad = true
			}
		}
		if opt.CheckSystem && !bad {
			switch fi, err := os.Lstat(p); {
			case err != nil:
				add(pf, "%q inaccessible : %v", p, err)
			case !fi.IsDir():
				add(pf, "%q n'est pas un dossier (lien refusé : indiquer le dossier réel)", p)
			}
		}
	}
}

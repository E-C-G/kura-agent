package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/diskfree"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/platform"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/runner"
	"github.com/E-C-G/kura-agent/internal/vss"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Clichés VSS (EVO-06) : contrôles de validate et commande kura-agent vss test.

// minShadowShare : en dessous de 5 % du volume, l'espace réservé aux clichés risque de
// manquer. Sous Windows 10 et 11, il est partagé avec les points de restauration, et
// Windows efface les plus anciens s'il manque de place.
const minShadowShare = 0.05

// vssVolume : volume des sources des jobs qui lisent dans un cliché.
type vssVolume struct {
	vss.Volume
	Jobs []string
	Err  error // volume introuvable
}

// vssDeps : accès au système, remplaçables en test.
type vssDeps struct {
	volumeOf func(string) (vss.Volume, error)
	storage  func(string) (vss.Storage, error)
	usage    func(string) (free, total uint64, err error)
}

var systemVSS = vssDeps{volumeOf: vss.VolumeOf, storage: vss.ShadowStorage, usage: diskfree.Usage}

// vssVolumes regroupe par volume les sources des jobs qui lisent dans un cliché ;
// all : tous les jobs, même si vss.enabled est faux (vss test).
func vssVolumes(cfg *config.Config, d vssDeps, all bool) []vssVolume {
	byMount := map[string]*vssVolume{}
	var out []*vssVolume
	for _, j := range cfg.Jobs {
		if j.Unavailable != "" || j.Prepare != "" {
			continue
		}
		if !cfg.SnapshotJob(j) && !(all && (j.VSS == nil || *j.VSS)) {
			continue
		}
		v, err := d.volumeOf(j.Source)
		if err != nil {
			out = append(out, &vssVolume{Volume: vss.Volume{Mount: j.Source}, Jobs: []string{j.ID}, Err: err})
			continue
		}
		k := strings.ToLower(v.Mount)
		if byMount[k] == nil {
			byMount[k] = &vssVolume{Volume: v}
			out = append(out, byMount[k])
		}
		byMount[k].Jobs = append(byMount[k].Jobs, j.ID)
	}
	res := make([]vssVolume, len(out))
	for i, v := range out {
		res[i] = *v
	}
	return res
}

// storageWarning : avertissement si l'espace maximal des clichés d'un volume est sous
// 5 % de sa taille ; vide sinon (sans limite, ou pas encore créé).
func storageWarning(mount string, st vss.Storage, total uint64) string {
	if !st.Configured || st.Max < 0 || total == 0 {
		return ""
	}
	if float64(st.Max) >= minShadowShare*float64(total) {
		return ""
	}
	drive := strings.TrimRight(mount, `\`)
	return fmt.Sprintf("volume %s : espace maximal des clichés %s sur %s (%.1f %%), sous 5 %% : Windows efface les clichés et les points "+
		"de restauration les plus anciens, et un cliché peut être refusé faute de place ; à agrandir, par exemple "+
		"vssadmin resize shadowstorage /for=%s /on=%s /maxsize=10%%",
		mount, report.Gigabytes(uint64(st.Max)), report.Gigabytes(total), 100*float64(st.Max)/float64(total), drive, drive)
}

// storageLine décrit l'espace des clichés d'un volume.
func storageLine(st vss.Storage, total uint64) string {
	switch {
	case !st.Configured:
		return "espace des clichés : pas encore réservé (Windows le crée au premier cliché)"
	case st.Max < 0:
		return fmt.Sprintf("espace des clichés : sans limite, %s utilisés", report.Gigabytes(uint64(max(st.Used, 0))))
	}
	share := ""
	if total > 0 {
		share = fmt.Sprintf(" (%.1f %% du volume)", 100*float64(st.Max)/float64(total))
	}
	return fmt.Sprintf("espace des clichés : %s au plus%s, %s utilisés", report.Gigabytes(uint64(st.Max)), share, report.Gigabytes(uint64(max(st.Used, 0))))
}

// validateVSS : contrôles de validate pour la section vss (Windows) : volumes sans
// clichés signalés une fois (lecture directe chaque nuit, sans avertissement), espace
// des clichés sous 5 %.
func validateVSS(cfg *config.Config, d vssDeps, printf func(string, ...any)) {
	if platform.Supported(platform.Snapshots) {
		checkVSSVolumes(cfg, d, printf)
	}
}

func checkVSSVolumes(cfg *config.Config, d vssDeps, printf func(string, ...any)) {
	if cfg.VSS == nil || !cfg.VSS.Enabled {
		return
	}
	for _, v := range vssVolumes(cfg, d, false) {
		jobs := strings.Join(v.Jobs, ", ")
		if v.Err != nil {
			printf("ATTENTION vss : volume de %s introuvable (job %s) : %v\n", v.Mount, jobs, v.Err)
			continue
		}
		if ok, reason := v.Eligible(); !ok {
			printf("INFO   vss : %s (%s, jobs %s) : pas de cliché possible, lecture directe\n", v.Mount, reason, jobs)
			continue
		}
		st, err := d.storage(v.Mount)
		if err != nil {
			printf("ATTENTION vss : espace des clichés de %s illisible : %v\n", v.Mount, err)
			continue
		}
		_, total, _ := d.usage(v.Mount)
		if w := storageWarning(v.Mount, st, total); w != "" {
			printf("ATTENTION vss (jobs %s) : %s\n", jobs, w)
		} else {
			printf("INFO   vss : %s (jobs %s) : %s\n", v.Mount, jobs, storageLine(st, total))
		}
	}
}

// cmdVSS : kura-agent vss test [--config FICHIER].
func cmdVSS(args []string) int {
	if len(args) == 0 || args[0] != "test" {
		fmt.Fprintln(os.Stderr, "usage : kura-agent vss test [--config FICHIER]")
		return 2
	}
	fs := flag.NewFlagSet("vss test", flag.ContinueOnError)
	cfgPath := fs.String("config", paths.ConfigFile(), "fichier de configuration")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	data, err := os.ReadFile(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "configuration : %v\n", err)
		return runner.ExitConfig
	}
	cfg, err := config.Parse(data, config.LoadOptions{CheckSystem: true, StagingDir: paths.StagingDir()})
	if err != nil {
		fmt.Fprintf(os.Stderr, "configuration : %v\n", err)
		return runner.ExitConfig
	}
	return vssTest(context.Background(), cfg, systemVSS, vss.System(), vss.Writers, os.Stdout)
}

// vssTest prend et libère un cliché de chaque volume des sources, liste les writers et
// leur état, et l'espace des clichés de chaque volume. Codes : 0 ok, 1 avertissement
// (espace sous 5 %, writer en erreur), 2 cliché impossible.
func vssTest(ctx context.Context, cfg *config.Config, d vssDeps, snaps vss.Snapshotter,
	writers func(time.Duration) ([]vss.Writer, error), out io.Writer) int {
	printf := func(format string, a ...any) { fmt.Fprintf(out, format, a...) }
	code := 0
	if cfg.VSS == nil || !cfg.VSS.Enabled {
		printf("INFO   vss.enabled n'est pas vrai : les jobs lisent en direct ; essai sur les volumes de leurs sources\n")
	}
	var mounts []string
	for _, v := range vssVolumes(cfg, d, true) {
		jobs := strings.Join(v.Jobs, ", ")
		if v.Err != nil {
			printf("ÉCHEC  volume de %s (job %s) : %v\n", v.Mount, jobs, v.Err)
			code = 2
			continue
		}
		if ok, reason := v.Eligible(); !ok {
			printf("INFO   %s (%s, jobs %s) : pas de cliché possible, lecture directe\n", v.Mount, reason, jobs)
			continue
		}
		mounts = append(mounts, v.Mount)
		label := v.FileSystem
		if label == "" {
			label = "système de fichiers inconnu"
		}
		printf("       volume %s (%s, jobs %s)\n", v.Mount, label, jobs)
		st, err := d.storage(v.Mount)
		if err != nil {
			printf("ATTENTION espace des clichés de %s illisible : %v\n", v.Mount, err)
			code = max(code, 1)
			continue
		}
		_, total, _ := d.usage(v.Mount)
		if w := storageWarning(v.Mount, st, total); w != "" {
			printf("ATTENTION %s\n", w)
			code = max(code, 1)
		} else {
			printf("       %s\n", storageLine(st, total))
		}
	}
	if len(mounts) > 0 {
		t0 := time.Now()
		set, err := snaps.Create(ctx, mounts, cfg.VSSTimeout())
		if err != nil {
			printf("ÉCHEC  cliché de %s : %v\n", strings.Join(mounts, ", "), err)
			code = 2
		} else {
			printf("OK     jeu de clichés pris en %s\n", time.Since(t0).Round(time.Millisecond))
			for _, m := range mounts {
				if sn, ok := set.Snapshot(m); ok {
					printf("       %s → %s\n", m, sn.Device)
				}
			}
			if err := set.Release(); err != nil {
				printf("ATTENTION libération : %v (Windows supprimera le cliché à la fin du processus)\n", err)
				code = max(code, 1)
			} else {
				printf("OK     jeu de clichés libéré\n")
			}
		}
	} else {
		printf("INFO   aucun volume à mettre en cliché\n")
	}
	ws, err := writers(cfg.VSSTimeout())
	if err != nil {
		printf("INFO   writers illisibles : %v\n", err)
		return code
	}
	sort.Slice(ws, func(i, j int) bool { return ws[i].Name < ws[j].Name })
	printf("       writers (non appelés par les clichés de Kura, pris sans writers) :\n")
	for _, w := range ws {
		line := fmt.Sprintf("         %-40s %s", w.Name, w.State)
		if w.Failure != "" {
			line += " · " + w.Failure
		}
		printf("%s\n", line)
	}
	return code
}

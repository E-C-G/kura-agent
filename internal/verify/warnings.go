package verify

import (
	"fmt"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// ConfigWarnings : avertissements de validate sur la section verify, d'après le dernier
// bilan de la sauvegarde (st) et le dernier test (last), absents s'ils sont inconnus :
//   - plafond max_bytes plus petit que le plus gros résultat de préparation d'un job testé
//     (il ne serait jamais relu en entier) ;
//   - volume téléchargé sur 30 jours (max_bytes × tests sur 30 jours) au-delà du volume du
//     bucket : au-delà, la sortie n'est plus gratuite chez Wasabi ;
//   - sample_files: 0 avec des jobs de fichiers testés : ils ne seraient jamais relus.
func ConfigWarnings(cfg *config.Config, st *state.Status, last *Result) []string {
	set := cfg.VerifySettings()
	if !set.Configured {
		return nil
	}
	var out []string
	jobs, _ := selectJobs(cfg, nil)
	if st != nil {
		for _, j := range jobs {
			if j.Prepare == "" {
				continue
			}
			if size, ok := st.PrepareLastSize[j.Prepare]; ok && size > set.MaxBytes {
				out = append(out, fmt.Sprintf("verify.max_bytes (%s) : plus petit que le dernier résultat de la préparation %s (%s), qui ne sera pas relu en entier",
					sizeLabel(set.MaxBytes), j.Prepare, sizeLabel(size)))
			}
		}
	}
	if set.SampleFiles == 0 {
		var files []string
		for _, j := range jobs {
			if j.Prepare == "" {
				files = append(files, j.ID)
			}
		}
		if len(files) > 0 {
			out = append(out, fmt.Sprintf("verify.sample_files: 0 : les jobs de fichiers (%s) ne seront pas relus, le test sera partiel ; mettre sample_files à 1 ou plus, ou limiter verify.jobs aux préparations",
				strings.Join(files, ", ")))
		}
	}
	if set.Every > 0 && last != nil {
		var bucket int64
		for _, j := range last.Jobs {
			bucket += j.TotalBytes
		}
		tests := int64((30*24*time.Hour + set.Every - 1) / set.Every)
		if month := set.MaxBytes * tests; bucket > 0 && month > bucket {
			out = append(out, fmt.Sprintf("verify : jusqu'à %s relus sur 30 jours (%d test(s) de %s au plus), plus que le volume du bucket (%s au dernier test) : la sortie peut être facturée par Wasabi ; espacer verify.every ou baisser verify.max_bytes",
				sizeLabel(month), tests, sizeLabel(set.MaxBytes), sizeLabel(bucket)))
		}
	}
	return out
}

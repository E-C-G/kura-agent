package certificate

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/E-C-G/kura-agent/internal/verify"
	"github.com/E-C-G/kura-agent/pkg/pra"
)

// Text : résumé d'un certificat (kura-agent certificate). Le RTO complet est toujours
// présenté comme une estimation.
func Text(p pra.Payload, digest, key string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Certificat de PRA %s : test %s du %s, %s\n", p.Number, verify.Label(p.Result),
		p.Test.StartedAt.Local().Format("02/01/2006 15:04"), p.RunID)
	fmt.Fprintf(&b, "Poste %s, bucket %s", p.Host, p.Bucket)
	if p.System != nil && p.System.Name != "" {
		fmt.Fprintf(&b, ", %s", p.System.Name)
	}
	fmt.Fprintf(&b, ", kura-agent %s\n", p.Versions.Agent)
	if p.Message != "" {
		b.WriteString(p.Message + "\n")
	}
	ids := make([]string, 0, len(p.Scope.Jobs))
	for _, j := range p.Scope.Jobs {
		ids = append(ids, j.ID)
	}
	fmt.Fprintf(&b, "Périmètre : %s", strings.Join(ids, ", "))
	if len(p.Scope.Excluded) > 0 {
		var ex []string
		for _, e := range p.Scope.Excluded {
			ex = append(ex, e.ID+" ("+e.Reason+")")
		}
		fmt.Fprintf(&b, " ; hors test : %s", strings.Join(ex, ", "))
	}
	b.WriteString("\n")

	b.WriteString("RPO constaté : ")
	if p.RPO.LastSuccess != nil {
		fmt.Fprintf(&b, "dernière sauvegarde réussie %s avant le test", Duration(p.RPO.LastSuccessAgeS))
	} else {
		b.WriteString("aucune sauvegarde réussie connue")
	}
	if p.RPO.MaxGapS != nil {
		fmt.Fprintf(&b, ", plus grand écart %s", Duration(*p.RPO.MaxGapS))
	}
	if p.RPO.SuccessRate != nil {
		fmt.Fprintf(&b, ", réussite %s", percent(*p.RPO.SuccessRate))
	}
	fmt.Fprintf(&b, " (depuis le %s)\n", p.RPO.WindowFrom.Local().Format("02/01/2006"))

	fmt.Fprintf(&b, "RTO mesuré : %s pour %s relus (%d fichier(s))", Duration(p.RTO.DurationS), verify.SizeLabel(p.RTO.Bytes), p.RTO.Files)
	if p.RTO.ThroughputBps > 0 {
		fmt.Fprintf(&b, " à %s/s", verify.SizeLabel(p.RTO.ThroughputBps))
	}
	b.WriteString("\n")
	if p.RTO.EstimatedFullS > 0 {
		fmt.Fprintf(&b, "Durée mesurée sur un échantillon de %s ; restauration complète (%s) estimée à %s au même débit.\n",
			verify.SizeLabel(p.RTO.Bytes), verify.SizeLabel(p.RTO.TotalBytes), Duration(p.RTO.EstimatedFullS))
	}
	for _, j := range p.Jobs {
		fmt.Fprintf(&b, "job %s : %s, %d fichier(s) relu(s) sur %d, %d empreinte(s) identique(s)", j.ID, verify.Label(j.Result),
			j.Files, j.TotalFiles, j.ETagOK)
		for _, c := range j.Checks {
			fmt.Fprintf(&b, ", contrôle %s : %s", c.Type, checkLabel(c.Result))
		}
		if j.Message != "" {
			b.WriteString(" ; " + j.Message)
		}
		b.WriteString("\n")
	}
	if digest != "" {
		fmt.Fprintf(&b, "Empreinte du certificat : %s\n", digest)
	}
	if key != "" {
		fmt.Fprintf(&b, "Clé du poste : %s\n", key)
	}
	return b.String()
}

func checkLabel(r string) string {
	switch r {
	case verify.CheckOK:
		return "ok"
	case verify.CheckStructureOnly:
		return "structure seule"
	case verify.CheckFailed:
		return "échec"
	case verify.CheckNotTested:
		return "non testé"
	}
	return r
}

// Duration : « 41 s », « 4 min 10 s », « 1 h 02 min », « 3 j 4 h ».
func Duration(s float64) string {
	n := int64(math.Round(s))
	d, h, m, sec := n/86400, n/3600%24, n/60%60, n%60
	switch {
	case d > 0:
		return fmt.Sprintf("%d j %d h", d, h)
	case h > 0:
		return fmt.Sprintf("%d h %02d min", h, m)
	case m > 0:
		return fmt.Sprintf("%d min %d s", m, sec)
	}
	return fmt.Sprintf("%d s", sec)
}

func percent(v float64) string {
	return strings.Replace(strconv.FormatFloat(v*100, 'f', 1, 64), ".", ",", 1) + " %"
}

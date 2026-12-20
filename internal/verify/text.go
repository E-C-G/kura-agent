package verify

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Labels des résultats, en français.
var resultLabel = map[string]string{ResultOK: "ok", ResultPartial: "partiel", ResultFailed: "échec", ResultCancelled: "annulé"}

// Label : résultat en français (ok, partiel, échec, annulé).
func Label(r string) string {
	if l, ok := resultLabel[r]; ok {
		return l
	}
	return r
}

// sizeLabel : « 412 Mo », « 1,8 Go » (puissances de 1000).
func sizeLabel(b int64) string {
	units := []string{"o", "ko", "Mo", "Go", "To"}
	v := float64(b)
	u := 0
	for v >= 1000 && u < len(units)-1 {
		v /= 1000
		u++
	}
	if u == 0 {
		return fmt.Sprintf("%d o", b)
	}
	prec := 1
	if v >= 100 {
		prec = 0
	}
	return strings.Replace(strconv.FormatFloat(v, 'f', prec, 64), ".", ",", 1) + " " + units[u]
}

// SizeLabel : taille lisible (status, history).
func SizeLabel(b int64) string { return sizeLabel(b) }

// duration : « 4 min 10 s », « 1 h 02 min », « 41 s ».
func duration(s float64) string {
	n := int64(math.Round(s))
	h, m, sec := n/3600, n/60%60, n%60
	switch {
	case h > 0:
		return fmt.Sprintf("%d h %02d min", h, m)
	case m > 0:
		return fmt.Sprintf("%d min %d s", m, sec)
	}
	return fmt.Sprintf("%d s", sec)
}

// StatusLine : ligne de kura-agent status et de la fenêtre de détails de l'icône.
func StatusLine(r *Result) string {
	if r == nil {
		return "Dernier test de restauration : aucun"
	}
	s := fmt.Sprintf("Dernier test de restauration : %s, %s", Label(r.Result), r.StartedAt.Local().Format("02/01 15:04"))
	if r.Bytes > 0 || r.Files > 0 {
		s += fmt.Sprintf(", %s relus en %s", sizeLabel(r.Bytes), duration(r.DurationS))
	}
	if r.Message != "" {
		s += " (" + r.Message + ")"
	}
	return s
}

// Text : bilan du test (journal du check healthchecks, console), limit octets au plus.
// head : première ligne (version, machine). Ni chemin ni nom de fichier.
func Text(r Result, head string, limit int) string {
	var b strings.Builder
	if head != "" {
		b.WriteString(head + "\n")
	}
	fmt.Fprintf(&b, "Test de restauration %s : %s (code %d), %s", r.RunID, Label(r.Result), r.ExitCode, duration(r.DurationS))
	if r.Bytes > 0 {
		fmt.Fprintf(&b, ", %s relus", sizeLabel(r.Bytes))
		if r.ThroughputBps > 0 {
			fmt.Fprintf(&b, " à %s/s", sizeLabel(r.ThroughputBps))
		}
	}
	b.WriteString("\n")
	if r.Message != "" {
		b.WriteString(r.Message + "\n")
	}
	if r.LastSuccess != nil {
		fmt.Fprintf(&b, "Dernière sauvegarde réussie : il y a %s\n", ago(time.Duration(r.LastSuccessAgeS*float64(time.Second))))
	}
	switch {
	case r.Certificate != nil:
		fmt.Fprintf(&b, "Certificat de PRA %s, empreinte %s, clé %s\n", r.Certificate.Number, r.Certificate.Digest, r.Certificate.Key)
	case r.CertificateError != "":
		fmt.Fprintf(&b, "Certificat de PRA refusé : %s\n", r.CertificateError)
	}
	for _, j := range r.Jobs {
		fmt.Fprintf(&b, "job %s : %s, %d fichier(s), %s", j.ID, Label(j.Result), j.Files, sizeLabel(j.Bytes))
		if j.Prepare == "" {
			fmt.Fprintf(&b, ", %d empreinte(s) identique(s), %d identique(s) à la source", j.ETagOK, j.SourceOK)
		}
		for _, c := range j.Checks {
			switch c.Result {
			case CheckStructureOnly:
				fmt.Fprintf(&b, ", chiffré %s (structure seule, contenu non relu)", c.Type)
			case CheckOK:
				fmt.Fprintf(&b, ", contrôle %s ok", c.Type)
			default:
				fmt.Fprintf(&b, ", contrôle %s : %s", c.Type, c.Result)
			}
		}
		if j.Message != "" {
			b.WriteString(" ; " + j.Message)
		}
		b.WriteString("\n")
	}
	for _, p := range r.Prepares {
		typ := p.Type
		if p.Engine != "" {
			typ += " " + p.Engine
		}
		fmt.Fprintf(&b, "préparation %s (%s) : %s, %s", p.ID, typ, Label(p.Result), checkLabel(p.Check))
		if p.Message != "" {
			b.WriteString(" ; " + p.Message)
		}
		b.WriteString("\n")
	}
	out := b.String()
	if limit > 0 && len(out) > limit {
		out = out[:limit]
		for len(out) > 0 && !utf8Start(out[len(out)-1]) {
			out = out[:len(out)-1]
		}
	}
	return out
}

func utf8Start(c byte) bool { return c&0xC0 != 0x80 }

var checkLabels = map[string]string{
	"crc": "sommes CRC relues", "tar": "archive tar relue", "pg_restore_list": "pg_restore --list",
	"dump_completed": "export complet", "restore_verifyonly": "RESTORE VERIFYONLY",
	CheckStructureOnly: "structure seule, contenu non relu",
}

func checkLabel(c string) string {
	if l, ok := checkLabels[c]; ok {
		return l
	}
	return c
}

// ago : « 4 h 40 min », « 3 j ».
func ago(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d j", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d min", int(d.Minutes()))
}

// PlanText : ce que le test relirait (verify --plan), sans rien télécharger.
func PlanText(r Result) string {
	var b strings.Builder
	var total int64
	for _, j := range r.Jobs {
		fmt.Fprintf(&b, "job %s : %d fichier(s) dans le bucket (%s), %d retenu(s), %s à relire", j.ID, j.TotalFiles,
			sizeLabel(j.TotalBytes), j.Sampled, sizeLabel(j.SampledBytes))
		if j.NotTested > 0 {
			fmt.Fprintf(&b, " dont %d au-delà du plafond", j.NotTested)
		}
		if j.Quarantined > 0 {
			fmt.Fprintf(&b, ", %d en quarantaine laissé(s) de côté", j.Quarantined)
		}
		b.WriteString("\n")
		total += j.SampledBytes
	}
	fmt.Fprintf(&b, "Total à relire : %s (plafond %s) ; rien n'a été téléchargé\n", sizeLabel(total), sizeLabel(r.MaxBytes))
	if r.Message != "" {
		b.WriteString(r.Message + "\n")
	}
	return b.String()
}

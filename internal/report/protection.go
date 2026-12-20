package report

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// ProtectionSchema : version du format du message protection_changed.
const ProtectionSchema = 1

// Changements signalés par Protection (champ change de protection_changed).
const (
	ChangeSuspended     = "suspended"
	ChangeResumed       = "resumed"
	ChangeUninstalled   = "uninstalled"
	ChangeConfig        = "config_changed"
	ChangeConfigOutside = "config_changed_outside"
)

// ProtectionEvent : une action qui coupe ou modifie la sauvegarde (EVO-31).
type ProtectionEvent struct {
	Change string `json:"change"`
	// Alert : la sauvegarde est coupée ou affaiblie. healthchecks reçoit alors
	// <url>/fail (le check passe en échec et prévient) ; sinon <url>/log (journal du
	// check, état inchangé).
	Alert       bool       `json:"alert"`
	By          string     `json:"by,omitempty"`
	At          time.Time  `json:"at"`
	Until       *time.Time `json:"until,omitempty"`        // suspension
	SkippedRuns int        `json:"skipped_runs,omitempty"` // suspension : exécutions planifiées sautées
	Reasons     []string   `json:"reasons"`                // affaiblissements trouvés
	Summary     string     `json:"summary"`                // une ligne, celle du journal du check
}

// ProtectionPayload : message protection_changed envoyé au webhook.
type ProtectionPayload struct {
	Event   string `json:"event"` // protection_changed
	Schema  int    `json:"schema"`
	Host    string `json:"host"`
	Profile string `json:"profile"`
	Bucket  string `json:"bucket"`
	ProtectionEvent
	AgentVersion string    `json:"agent_version"`
	SentAt       time.Time `json:"sent_at"`
}

// ProtectionText : corps du signal healthchecks.
func ProtectionText(ev ProtectionEvent) string {
	var b strings.Builder
	b.WriteString("kura-agent : " + ev.Summary + "\n")
	if len(ev.Reasons) > 0 {
		b.WriteString("protection affaiblie : " + strings.Join(ev.Reasons, " ; ") + "\n")
	}
	s := b.String()
	if len(s) > bodyLimit {
		s = s[:bodyLimit]
	}
	return s
}

// Protection signale tout de suite une suspension, une reprise, une désinstallation
// ou une modification de la configuration : healthchecks reçoit <url>/fail pour une
// alerte, <url>/log sinon ; le webhook un message protection_changed, signé comme
// les bilans, sans file d'attente (un message non remis est seulement signalé).
func Protection(ctx context.Context, r *config.Report, store creds.Store, o Options, ev ProtectionEvent) error {
	rep, err := New(r, store, o)
	if err != nil || rep == nil {
		return err
	}
	if ev.Reasons == nil {
		ev.Reasons = []string{}
	}
	switch x := rep.(type) {
	case *healthchecks:
		suffix := "/log"
		if ev.Alert {
			suffix = "/fail"
		}
		return send(ctx, x.opt, x.endpoint(suffix), []byte(ProtectionText(ev)),
			http.Header{"Content-Type": {"text/plain; charset=utf-8"}})
	case *webhook:
		p := ProtectionPayload{Event: "protection_changed", Schema: ProtectionSchema, Host: x.opt.Host,
			Profile: x.opt.Profile, Bucket: x.opt.Bucket, ProtectionEvent: ev, AgentVersion: x.opt.Version}
		return x.deliverJSON(ctx, func(sent time.Time) any { p.SentAt = sent; return p })
	}
	return nil
}

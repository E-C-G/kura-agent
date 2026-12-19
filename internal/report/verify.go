package report

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// VerifySchema : version du format du message verify_finished.
const VerifySchema = 1

// Verify envoie le bilan d'un test de restauration (kura-agent verify).
//
//   - verify.report healthchecks (check dédié, recommandé) : <url>/start au début, puis
//     <url> pour un test réussi, <url>/fail pour un test partiel ou en échec ;
//   - sans verify.report, notify.report healthchecks : un seul signal <url>/log sur le
//     check de la sauvegarde, qui s'inscrit au journal sans changer son état (un échec
//     n'alerte donc pas) ;
//   - webhook (verify.report ou notify.report) : message verify_finished, même
//     transport et même signature que run_finished. Pas de file d'attente.
type Verify struct {
	hc        *healthchecks
	wh        *webhook
	dedicated bool
}

// NewVerify prépare l'envoi ; nil, nil sans destination.
func NewVerify(own, backup *config.Report, store creds.Store, o Options) (*Verify, error) {
	r, dedicated := own, true
	if r == nil {
		r, dedicated = backup, false
	}
	rep, err := New(r, store, o)
	if err != nil {
		if dedicated {
			return nil, fmt.Errorf("verify.report : %w", err)
		}
		return nil, err
	}
	switch x := rep.(type) {
	case *healthchecks:
		return &Verify{hc: x, dedicated: dedicated}, nil
	case *webhook:
		return &Verify{wh: x, dedicated: dedicated}, nil
	}
	return nil, nil
}

// Dedicated : le test a son propre check (verify.report).
func (v *Verify) Dedicated() bool { return v != nil && v.dedicated }

// Name décrit la destination (sans secret).
func (v *Verify) Name() string {
	switch {
	case v == nil:
		return "aucun"
	case v.hc != nil && v.dedicated:
		return "healthchecks (check du test)"
	case v.hc != nil:
		return "healthchecks (journal du check de la sauvegarde)"
	}
	return "webhook (verify_finished)"
}

// Start : début du test, sur le check dédié seulement.
func (v *Verify) Start(ctx context.Context) error {
	if v == nil || v.hc == nil || !v.dedicated {
		return nil
	}
	return send(ctx, v.hc.opt, v.hc.endpoint("/start"), nil, nil)
}

// Finish envoie la fin du test : success pour un test réussi ; text est le corps
// healthchecks, message le contenu de verify_finished (sent_at, schema, event et
// identité du poste ajoutés ici).
func (v *Verify) Finish(ctx context.Context, success bool, text string, message any) error {
	if v == nil {
		return nil
	}
	if len(text) > bodyLimit {
		text = text[:bodyLimit]
	}
	plain := http.Header{"Content-Type": {"text/plain; charset=utf-8"}}
	switch {
	case v.hc != nil && v.dedicated:
		suffix := "/fail"
		if success {
			suffix = ""
		}
		return send(ctx, v.hc.opt, v.hc.endpoint(suffix), []byte(text), plain)
	case v.hc != nil:
		return send(ctx, v.hc.opt, v.hc.endpoint("/log"), []byte(text), plain)
	}
	return v.wh.deliverJSON(ctx, func(sent time.Time) any {
		return VerifyPayload{Event: "verify_finished", Schema: VerifySchema, Host: v.wh.opt.Host,
			Profile: v.wh.opt.Profile, Bucket: v.wh.opt.Bucket, AgentVersion: v.wh.opt.Version, SentAt: sent,
			Body: message}
	})
}

// VerifyPayload : message verify_finished. Body porte le résultat du test (champs de
// verify.json), mis à plat à côté des champs d'en-tête.
type VerifyPayload struct {
	Event        string
	Schema       int
	Host         string
	Profile      string
	Bucket       string
	AgentVersion string
	SentAt       time.Time
	Body         any
}

// MarshalJSON : en-tête (event, schema, host, profile, bucket), puis les champs du
// résultat, puis agent_version et sent_at.
func (p VerifyPayload) MarshalJSON() ([]byte, error) {
	head, err := json.Marshal(struct {
		Event   string `json:"event"`
		Schema  int    `json:"schema"`
		Host    string `json:"host"`
		Profile string `json:"profile"`
		Bucket  string `json:"bucket"`
	}{p.Event, p.Schema, p.Host, p.Profile, p.Bucket})
	if err != nil {
		return nil, err
	}
	tail, err := json.Marshal(struct {
		AgentVersion string    `json:"agent_version"`
		SentAt       time.Time `json:"sent_at"`
	}{p.AgentVersion, p.SentAt})
	if err != nil {
		return nil, err
	}
	out := bytes.TrimSuffix(head, []byte("}"))
	if p.Body != nil {
		body, err := json.Marshal(p.Body)
		if err != nil {
			return nil, err
		}
		b, err := parsePending(body)
		if err != nil {
			return nil, fmt.Errorf("résultat du test : %w", err)
		}
		for i, k := range b.keys {
			switch k {
			case "event", "schema", "host", "profile", "bucket", "agent_version", "sent_at":
				continue
			}
			kj, _ := json.Marshal(k)
			out = append(append(append(append(out, ','), kj...), ':'), b.values[i]...)
		}
	}
	out = append(append(out, ','), bytes.TrimPrefix(tail, []byte("{"))...)
	return out, nil
}

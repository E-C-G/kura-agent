package report

import (
	"github.com/E-C-G/kura-agent/internal/safefile"

	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/state"
)

// webhook envoie en POST le bilan JSON de chaque exécution réelle.
type webhook struct {
	url   string
	token string
	hmac  bool
	opt   Options
}

// Schema : version du format du bilan run_finished. Un bilan sans schema est de la
// version 1 (agents jusqu'à 0.23) ; la version 2 ajoute des champs sans rien changer
// aux précédents ; la version 3 ajoute la valeur not_due de jobs[].result et
// jobs[].next_due (fréquence par job) ; la version 4 ajoute jobs[].snapshot,
// jobs[].snapshot_error et phases.snapshot_s (clichés VSS, EVO-06) ; la version 5
// ajoute prepares[].system (mode système Linux, EVO-24).
const Schema = 5

// Payload est le bilan envoyé au webhook (format documenté dans le README).
// Les champs existants ne sont jamais renommés ni retirés : on en ajoute.
type Payload struct {
	Event        string        `json:"event"` // run_finished
	Schema       int           `json:"schema,omitempty"`
	Host         string        `json:"host"`
	Profile      string        `json:"profile"`
	Bucket       string        `json:"bucket"`
	RunID        string        `json:"run_id"`
	Result       string        `json:"result"` // ok | warning | error | guard | cancelled
	Success      bool          `json:"success"`
	ExitCode     int           `json:"exit_code"`
	Partial      bool          `json:"partial"` // lancée avec --job : tous les jobs n'ont pas tourné
	Message      string        `json:"message,omitempty"`
	StartedAt    time.Time     `json:"started_at"`
	EndedAt      *time.Time    `json:"ended_at,omitempty"`
	LastSuccess  *time.Time    `json:"last_success,omitempty"`
	AgentVersion string        `json:"agent_version"`
	SentAt       time.Time     `json:"sent_at"`
	Prepares     []PreparePart `json:"prepares,omitempty"`
	Jobs         []JobPart     `json:"jobs"`

	// Schéma 2.
	DurationS      float64       `json:"duration_s,omitempty"`
	Phases         *state.Phases `json:"phases,omitempty"`
	NextRun        *time.Time    `json:"next_run,omitempty"`
	SuspendedUntil *time.Time    `json:"suspended_until,omitempty"`
	PreTasks       []PreTaskPart `json:"pre_tasks,omitempty"`
	// Machine et Disks : absents avec notify.report.include_machine: false.
	Machine  *state.Machine `json:"machine,omitempty"`
	Disks    []state.Disk   `json:"disks,omitempty"`
	Warnings []string       `json:"warnings,omitempty"` // avertissements sans effet sur result
}

// PreTaskPart résume une pré-tâche (fermeture d'Outlook) dans le bilan.
type PreTaskPart struct {
	Process   string `json:"process"`
	Result    string `json:"result"`
	Found     int    `json:"found"`
	Closed    int    `json:"closed"`
	Graceful  int    `json:"graceful"`
	Postponed int    `json:"postponed"`
	Message   string `json:"message,omitempty"`
}

// PreparePart résume une préparation (archive…) dans le bilan.
type PreparePart struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Result  string `json:"result"`
	Files   int    `json:"files,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Message string `json:"message,omitempty"`

	// Schéma 2.
	DurationS float64              `json:"duration_s"`
	PauseS    float64              `json:"pause_s,omitempty"` // docker_volume : temps de gel des conteneurs
	Paused    []string             `json:"paused,omitempty"`  // conteneurs gelés
	Volumes   []state.VolumeStatus `json:"volumes,omitempty"`
	Databases []string             `json:"databases,omitempty"`

	// Schéma 4 : zip, gpg et age avec source lus dans un cliché VSS (comme jobs[]).
	Snapshot      string `json:"snapshot,omitempty"`
	SnapshotError string `json:"snapshot_error,omitempty"`

	// Schéma 5 : archive du système, des nombres seulement.
	System *state.SystemStatus `json:"system,omitempty"`
}

// JobPart résume un job dans le bilan.
type JobPart struct {
	ID       string `json:"id"`
	Result   string `json:"result"`
	Uploaded int    `json:"uploaded"`
	Deleted  int    `json:"deleted"`
	Skipped  int    `json:"skipped,omitempty"`
	Locked   int    `json:"locked,omitempty"` // fichiers verrouillés tolérés pas encore sauvegardés
	ExitCode int    `json:"exit_code"`
	Message  string `json:"message,omitempty"`

	// Schéma 2.
	Attempts  int     `json:"attempts"`
	DurationS float64 `json:"duration_s"`
	GuardS    float64 `json:"guard_s,omitempty"` // contrôles avant synchronisation (garde-fou)

	// Schéma 3.
	// NextDue : prochain passage possible d'un job pas dû (result: not_due).
	NextDue *time.Time `json:"next_due,omitempty"`

	// Schéma 4.
	// Snapshot : vss (source lue dans un cliché VSS) ou live (lue en direct alors que
	// vss.enabled est vrai) ; absent sans clichés. SnapshotError : cliché impossible.
	Snapshot      string `json:"snapshot,omitempty"`
	SnapshotError string `json:"snapshot_error,omitempty"`
}

func (w *webhook) Name() string { return "webhook" }

func (w *webhook) Start(context.Context, state.Status, bool) error { return nil }

func (w *webhook) Finish(ctx context.Context, st state.Status, full bool) error {
	p := NewPayload(st, full, w.opt)

	// Bilans restés en attente d'abord, dans l'ordre, pour que le broker les voie tous.
	var errs []error
	if err := w.flushPending(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := w.deliver(ctx, p); err != nil {
		if qerr := w.queue(p); qerr != nil {
			errs = append(errs, fmt.Errorf("bilan non sauvegardé pour renvoi : %w", qerr))
		}
		errs = append(errs, fmt.Errorf("bilan gardé pour la prochaine exécution : %w", err))
	}
	return errors.Join(errs...)
}

// NewPayload construit le bilan run_finished d'une exécution (sent_at est posé à l'envoi).
func NewPayload(st state.Status, full bool, o Options) Payload {
	p := Payload{
		Event: "run_finished", Schema: Schema, Host: o.Host, Profile: o.Profile, Bucket: o.Bucket,
		RunID: st.RunID, Result: st.Result, Success: full && Succeeded(st), ExitCode: st.ExitCode,
		Partial: !full, Message: st.Message, StartedAt: st.StartedAt, EndedAt: st.EndedAt,
		LastSuccess: st.LastSuccess, AgentVersion: o.Version, Jobs: []JobPart{},
		DurationS: st.DurationS, Phases: st.Phases, NextRun: st.NextRun, SuspendedUntil: st.SuspendedUntil,
		Warnings: st.Warnings,
	}
	if !o.HideMachine {
		p.Machine, p.Disks = st.Machine, st.Disks
	}
	if p.AgentVersion == "" {
		p.AgentVersion = "dev"
	}
	for _, t := range st.PreTasks {
		p.PreTasks = append(p.PreTasks, PreTaskPart{Process: t.Process, Result: t.Result, Found: t.Found,
			Closed: t.Closed, Graceful: t.Graceful, Postponed: t.Postponed, Message: t.Message})
	}
	for _, pr := range st.Prepares {
		p.Prepares = append(p.Prepares, PreparePart{ID: pr.ID, Type: pr.Type, Result: pr.Result,
			Files: pr.Files, Size: pr.Size, Message: pr.Message, DurationS: pr.DurationS,
			PauseS: pr.PauseS, Paused: pr.Paused, Volumes: pr.Volumes, Databases: pr.Databases,
			Snapshot: pr.Snapshot, SnapshotError: pr.SnapshotError, System: pr.System})
	}
	for _, j := range st.Jobs {
		p.Jobs = append(p.Jobs, JobPart{ID: j.ID, Result: j.Result, Uploaded: j.Uploaded,
			Deleted: j.Deleted, Skipped: j.Skipped, Locked: j.Locked, ExitCode: j.ExitCode, Message: j.Message,
			Attempts: j.Attempts, DurationS: j.DurationS, GuardS: j.GuardS, NextDue: j.NextDue,
			Snapshot: j.Snapshot, SnapshotError: j.SnapshotError})
	}
	return p
}

func (w *webhook) deliver(ctx context.Context, p Payload) error {
	p.SentAt = w.opt.Now().UTC()
	body, err := json.Marshal(p)
	if err != nil {
		return permanentError{err}
	}
	return send(ctx, w.opt, w.url, body, w.headers(p.SentAt, body))
}

// deliverPending renvoie un bilan gardé dans pending tel qu'il a été écrit, quelle que
// soit sa version : seul sent_at est mis à jour. Un bilan de version 1 reste ainsi de
// version 1 (aucun champ ajouté ni retiré, même ordre), et un champ inconnu de cette
// version n'est pas perdu.
func (w *webhook) deliverPending(ctx context.Context, b pendingBody) error {
	sent := w.opt.Now().UTC()
	ts, err := json.Marshal(sent)
	if err != nil {
		return permanentError{err}
	}
	body := b.with("sent_at", ts)
	return send(ctx, w.opt, w.url, body, w.headers(sent, body))
}

// pendingBody : objet JSON d'un bilan en attente, champs dans l'ordre du fichier.
type pendingBody struct {
	keys   []string
	values []json.RawMessage
}

func parsePending(data []byte) (pendingBody, error) {
	var b pendingBody
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return b, errors.New("objet JSON attendu")
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return b, err
		}
		k, _ := t.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return b, err
		}
		b.keys, b.values = append(b.keys, k), append(b.values, v)
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return b, errors.New("objet JSON incomplet")
	}
	return b, nil
}

func (b pendingBody) get(key string) json.RawMessage {
	for i, k := range b.keys {
		if k == key {
			return b.values[i]
		}
	}
	return nil
}

// with réécrit l'objet, la valeur de key remplacée (ajoutée à la fin si absente).
func (b pendingBody) with(key string, v json.RawMessage) []byte {
	var out bytes.Buffer
	out.WriteByte('{')
	found := false
	write := func(k string, val json.RawMessage) {
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		kj, _ := json.Marshal(k)
		out.Write(kj)
		out.WriteByte(':')
		out.Write(val)
	}
	for i, k := range b.keys {
		if k == key {
			write(k, v)
			found = true
			continue
		}
		write(k, b.values[i])
	}
	if !found {
		write(key, v)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// headers : type, et jeton ou signature HMAC du corps.
func (w *webhook) headers(sent time.Time, body []byte) http.Header {
	h := http.Header{"Content-Type": {"application/json"}}
	if w.token != "" {
		if w.hmac {
			// La signature suffit : le jeton lui-même ne voyage pas.
			ts := strconv.FormatInt(sent.Unix(), 10)
			h.Set("X-Kura-Timestamp", ts)
			h.Set("X-Kura-Signature", "sha256="+Sign(w.token, ts, body))
		} else {
			h.Set("X-Kura-Token", w.token)
		}
	}
	return h
}

// Sign calcule la signature HMAC-SHA256 de « <timestamp>.<corps> » avec le jeton.
// Le broker recalcule la même valeur pour vérifier l'origine et l'intégrité du bilan ;
// l'horodatage inclus permet de refuser un bilan rejoué.
func Sign(token, timestamp string, body []byte) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte(timestamp))
	m.Write([]byte("."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// pendingLimit : au-delà, les bilans les plus anciens sont abandonnés.
const pendingLimit = 20

func (w *webhook) queue(p Payload) error {
	if w.opt.PendingDir == "" {
		return errors.New("aucun dossier d'attente")
	}
	if err := os.MkdirAll(w.opt.PendingDir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	name := filepath.Join(w.opt.PendingDir, safeName(p.RunID)+".json")
	if err := safefile.WriteFile(name, data, 0o644); err != nil {
		return err
	}
	files := w.pendingFiles()
	for len(files) > pendingLimit {
		os.Remove(files[0])
		files = files[1:]
	}
	return nil
}

func (w *webhook) pendingFiles() []string {
	if w.opt.PendingDir == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(w.opt.PendingDir, "*.json"))
	sort.Strings(files) // run_id horodaté : ordre chronologique
	return files
}

// flushPending renvoie les bilans en attente ; s'arrête au premier échec.
func (w *webhook) flushPending(ctx context.Context) error {
	for _, f := range w.pendingFiles() {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		b, err := parsePending(data)
		if err != nil {
			os.Remove(f) // fichier corrompu : inutile de le garder
			continue
		}
		if err := w.deliverPending(ctx, b); err != nil {
			var id string
			json.Unmarshal(b.get("run_id"), &id)
			return fmt.Errorf("bilan en attente %s non renvoyé : %w", id, err)
		}
		os.Remove(f)
	}
	return nil
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
}

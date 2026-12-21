package runner

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"

	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/vss"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Clichés VSS (EVO-06). Au départ des jobs qui n'attendent aucune pré-tâche, un jeu de
// clichés couvre en une fois les volumes de leurs sources ; les jobs qui attendent une
// pré-tâche (Outlook fermé) reçoivent un second jeu, pris une fois la pré-tâche finie.
// Chaque jeu est libéré dès que le dernier job qui l'utilise a fini, nouvelles
// tentatives comprises. La source lue devient le même dossier dans le cliché ; tout ce
// qui s'affiche ou s'enregistre est ramené au chemin d'origine par vss.Mapping.ToOriginal.

// snapUse est la lecture d'une source par un job.
type snapUse struct {
	// mapping : lecture dans le cliché ; Read vide : lecture directe.
	mapping vss.Mapping
	// failure : cliché impossible (service arrêté, délai, espace…) ; vide sinon.
	failure string
	// live : lecture directe voulue (volume sans clichés) ; ni avertissement ni erreur.
	live  bool
	group *snapGroup
}

// snapGroup est un jeu de clichés et le nombre de jobs qui le lisent encore.
type snapGroup struct {
	set   vss.Set
	users int
}

// snapUser est une source à lire dans un cliché.
type snapUser struct {
	key    string // "job:<id>"
	source string
}

func jobKey(id string) string     { return "job:" + id }
func prepareKey(id string) string { return "prepare:" + id }

// snapshotUsers : jobs de la liste qui lisent leur source dans un cliché, et
// préparations (zip, gpg et age avec source) prises au même départ : archive et
// synchronisation datent du même instant.
func (r *run) snapshotUsers(jobs []config.Job, prepares []config.Prepare) []snapUser {
	var out []snapUser
	if !r.opt.DryRun { // simulation : les préparations ne tournent pas
		for _, p := range prepares {
			if r.cfg.SnapshotPrepare(p) {
				out = append(out, snapUser{key: prepareKey(p.ID), source: p.Source})
			}
		}
	}
	for _, j := range jobs {
		if j.Unavailable == "" && r.cfg.SnapshotJob(j) {
			out = append(out, snapUser{key: jobKey(j.ID), source: j.Source})
		}
	}
	return out
}

// takeSnapshots prend un jeu de clichés des volumes des sources de users, en une fois.
func (r *run) takeSnapshots(ctx context.Context, users []snapUser) {
	if len(users) == 0 {
		return
	}
	t0 := r.d.Now()
	defer func() { r.snapshotS += r.d.Now().Sub(t0).Seconds() }()
	if r.snaps == nil {
		r.snaps = map[string]*snapUse{}
	}
	type wanted struct {
		u   snapUser
		vol vss.Volume
	}
	var todo []wanted
	var volumes []string
	seen := map[string]bool{}
	for _, u := range users {
		vol, err := r.d.VolumeOf(u.source)
		if err != nil {
			r.snaps[u.key] = &snapUse{failure: "volume de la source introuvable : " + err.Error()}
			continue
		}
		if ok, reason := vol.Eligible(); !ok {
			// Partage réseau, clé USB : pas de clichés possibles, lecture directe sans
			// avertissement à chaque nuit (validate le signale une fois).
			r.snaps[u.key] = &snapUse{live: true}
			r.log.Info("cliché : volume sans clichés, lecture directe", "source", u.source, "volume", vol.Mount, "raison", reason)
			continue
		}
		todo = append(todo, wanted{u, vol})
		if k := strings.ToLower(vol.Mount); !seen[k] {
			seen[k] = true
			volumes = append(volumes, vol.Mount)
		}
	}
	if len(todo) == 0 {
		return
	}
	set, err := r.d.Snapshots.Create(ctx, volumes, r.cfg.VSSTimeout())
	if err != nil {
		r.log.Warn("cliché impossible", "volumes", volumes, "err", err, "on_failure", r.cfg.VSSFailure())
		for _, w := range todo {
			r.snaps[w.u.key] = &snapUse{failure: err.Error()}
		}
		return
	}
	g := &snapGroup{set: set}
	for _, w := range todo {
		sn, ok := set.Snapshot(w.vol.Mount)
		m, mapped := vss.MapSource(w.u.source, sn)
		if !ok || !mapped {
			r.snaps[w.u.key] = &snapUse{failure: "volume " + w.vol.Mount + " absent du jeu de clichés"}
			continue
		}
		r.snaps[w.u.key] = &snapUse{mapping: m, group: g}
		g.users++
	}
	r.log.Info("jeu de clichés pris", "volumes", volumes, "durée_s", r.d.Now().Sub(t0).Seconds())
	if g.users == 0 {
		r.releaseGroup(g)
	}
}

// doneWithSnapshot : le job a fini ; son jeu est libéré s'il était le dernier à le lire.
func (r *run) doneWithSnapshot(key string) {
	u := r.snaps[key]
	if u == nil || u.group == nil {
		return
	}
	g := u.group
	u.group = nil
	g.users--
	if g.users <= 0 {
		r.releaseGroup(g)
	}
}

func (r *run) releaseGroup(g *snapGroup) {
	if g.set == nil {
		return
	}
	t0 := r.d.Now()
	if err := g.set.Release(); err != nil {
		// Libération automatique en secours : Windows supprime le cliché à la fin du processus.
		r.log.Warn("libération du cliché", "err", err)
	} else {
		r.log.Info("jeu de clichés libéré")
	}
	g.set = nil
	r.snapshotS += r.d.Now().Sub(t0).Seconds()
}

// releaseSnapshots libère les jeux restants (fin d'exécution, annulation).
func (r *run) releaseSnapshots() {
	for _, u := range r.snaps {
		if u.group != nil {
			r.releaseGroup(u.group)
			u.group = nil
		}
	}
}

// reading renvoie la lecture dans un cliché d'un job ; false : lecture directe.
func (r *run) reading(j config.Job) (vss.Mapping, bool) { return r.readingKey(jobKey(j.ID)) }

func (r *run) readingKey(key string) (vss.Mapping, bool) {
	u := r.snaps[key]
	if u == nil || u.mapping.Read == "" || u.group == nil {
		return vss.Mapping{}, false
	}
	return u.mapping, true
}

// snapshotStart renseigne le bilan du job (snapshot, snapshot_error) et dit s'il doit
// s'arrêter : cliché impossible avec vss.on_failure: error.
func (r *run) snapshotStart(j config.Job, js *state.JobStatus) (stop bool) {
	return r.snapshotState(jobKey(j.ID), "job "+j.ID, &js.Snapshot, &js.SnapshotError, &js.Result, &js.Message)
}

// snapshotState fait de même pour un job ou une préparation.
func (r *run) snapshotState(key, what string, snap, snapErr, result, message *string) (stop bool) {
	u := r.snaps[key]
	switch {
	case u == nil:
		if r.cfg.VSS != nil && r.cfg.VSS.Enabled {
			*snap = state.SnapshotLive // vss: false, ou source d'une préparation
		}
		return false
	case u.failure != "":
		*snap, *snapErr = state.SnapshotLive, u.failure
		if r.cfg.VSSFailure() == config.VSSError {
			*result, *message = state.ResultError, "cliché impossible : "+u.failure
			r.log.Error(what+" en erreur : cliché impossible (vss.on_failure: error)", "err", u.failure)
			return true
		}
		return false
	case u.live:
		*snap = state.SnapshotLive
		return false
	}
	*snap = state.SnapshotVSS
	return false
}

// snapshotEnd : cliché impossible et lecture directe : le job finit au mieux en
// avertissement, en disant pourquoi.
func snapshotEnd(js *state.JobStatus) { snapshotWarn(js.SnapshotError, &js.Result, &js.Message) }

func snapshotWarn(snapErr string, result, message *string) {
	if snapErr == "" || *result == state.ResultError && strings.HasPrefix(*message, "cliché impossible") {
		return
	}
	switch *result {
	case state.ResultOK, state.ResultWarning:
		*result = state.ResultWarning
		*message = joinMessages("cliché impossible : "+snapErr+" ; lecture directe", *message)
	}
}

// lineMapper réécrit chaque ligne complète par f avant de la passer à w : les
// chemins du cliché que la CLI AWS écrit deviennent ceux de la source d'origine.
type lineMapper struct {
	mu  sync.Mutex
	w   io.Writer
	f   func(string) string
	buf bytes.Buffer
}

func newLineMapper(w io.Writer, f func(string) string) *lineMapper {
	return &lineMapper{w: w, f: f}
}

func (m *lineMapper) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.buf.Write(p)
	for {
		i := bytes.IndexByte(m.buf.Bytes(), '\n')
		if i < 0 {
			break
		}
		line := string(m.buf.Next(i + 1))
		if _, err := io.WriteString(m.w, m.f(line)); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// Flush passe la dernière ligne, incomplète.
func (m *lineMapper) Flush() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.buf.Len() == 0 {
		return nil
	}
	line := m.buf.String()
	m.buf.Reset()
	_, err := io.WriteString(m.w, m.f(line))
	return err
}

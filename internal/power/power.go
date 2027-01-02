// Package power empêche la mise en veille automatique pendant une sauvegarde, et
// repère les veilles survenues malgré tout.
//
// Une tâche SYSTEM continue quand la session est verrouillée, mais Windows ne la compte
// pas comme une activité : sans demande d'alimentation, le délai de veille s'écoule
// pendant l'envoi et coupe le réseau.
package power

import (
	"fmt"
	"sync"
	"time"
)

const (
	tick = 10 * time.Second
	// gap : deux relevés plus éloignés que cela, la machine était en veille. Large : en
	// veille moderne, Windows ne laisse à un processus qu'une seconde sur trente.
	gap = 90 * time.Second
)

// Watch repère les mises en veille par les trous entre deux relevés de l'heure.
type Watch struct {
	now  func() time.Time
	stop chan struct{}
	once sync.Once

	mu    sync.Mutex
	last  time.Time
	total time.Duration
	count int
}

// StartWatch commence la surveillance ; Stop l'arrête.
func StartWatch() *Watch {
	w := newWatch(time.Now)
	go func() {
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				w.Asleep()
			case <-w.stop:
				return
			}
		}
	}()
	return w
}

func newWatch(now func() time.Time) *Watch {
	// Round(0) : heure murale ; l'horloge monotone s'arrête en veille sur certains systèmes.
	return &Watch{now: now, stop: make(chan struct{}), last: now().Round(0)}
}

// Stop arrête la surveillance.
func (w *Watch) Stop() { w.once.Do(func() { close(w.stop) }) }

// Asleep relève l'heure et renvoie le nombre de veilles depuis le début et leur durée
// totale.
func (w *Watch) Asleep() (count int, total time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now().Round(0)
	if d := now.Sub(w.last); d > gap {
		w.total += d
		w.count++
	}
	w.last = now
	return w.count, w.total
}

// Message décrit les veilles pour le bilan ; "" s'il n'y en a pas eu.
func Message(count int, total time.Duration) string {
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("machine mise en veille pendant la sauvegarde (%d fois, %s au total)",
		count, total.Round(time.Minute))
}

package power

import (
	"strings"
	"testing"
	"time"
)

func TestWatchCountsGaps(t *testing.T) {
	now := time.Date(2027, 1, 4, 12, 30, 0, 0, time.UTC)
	w := newWatch(func() time.Time { return now })
	for range 5 {
		now = now.Add(30 * time.Second) // processus ralenti, pas une veille
		w.Asleep()
	}
	if n, d := w.Asleep(); n != 0 || d != 0 || Message(n, d) != "" {
		t.Fatalf("veille vue à tort : %d, %s", n, d)
	}
	now = now.Add(time.Hour)
	w.Asleep()
	now = now.Add(-time.Hour) // horloge reculée : ignorée
	w.Asleep()
	now = now.Add(10 * time.Minute)
	n, d := w.Asleep()
	if n != 2 || d != 70*time.Minute {
		t.Fatalf("%d, %s", n, d)
	}
	if m := Message(n, d); !strings.Contains(m, "2 fois, 1h10m0s") {
		t.Error(m)
	}
}

func TestStopTwice(t *testing.T) {
	w := StartWatch()
	w.Stop()
	w.Stop()
}

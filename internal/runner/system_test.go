//go:build linux

package runner

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Archive du système : chiffrée au fil de l'eau, et faite seulement quand le job qui
// l'envoie est dû (every: 24h, une fois par jour).
func TestSystemPrepareOncePerDay(t *testing.T) {
	b := newBench(t)
	etc := filepath.Join(b.dir, "etc")
	mk(t, filepath.Join(etc, "hosts"))
	id, _ := age.GenerateX25519Identity()
	b.cfg.Prepare = []config.Prepare{{ID: "systeme", Type: config.PrepareSystem, Paths: []string{etc}},
		{ID: "systeme-chiffre", Type: config.PrepareAge, Input: "systeme", Recipients: []config.Recipient{{Age: id.Recipient().String()}}}}
	b.cfg.Jobs = append(b.cfg.Jobs, config.Job{ID: "systeme", Source: "${STAGING:systeme-chiffre}", Destination: "SYSTEME",
		Prepare: "systeme-chiffre", Every: config.Duration{Duration: 24 * time.Hour}})
	b.cfg.ApplyDefaults()
	b.cfg.ResolveStaging(filepath.Join(b.dir, "staging"))
	if err := b.cfg.Validate(config.ValidateOptions{}); err != nil {
		t.Fatal(err)
	}
	var sent []string
	b.aws.behave["SYSTEME"] = func(dry bool, n int) (string, int) {
		if !dry {
			sent = listDir(filepath.Join(b.dir, "staging"))
		}
		return "", 0
	}
	st := b.run(context.Background(), Options{})
	if len(st.Prepares) != 1 || st.Prepares[0].ID != "systeme-chiffre" || st.Prepares[0].System == nil || st.Prepares[0].Result != state.ResultOK {
		t.Fatalf("première exécution : %+v", st.Prepares)
	}
	if !slices.Equal(sent, []string{"systeme-chiffre/system.json.age", "systeme-chiffre/system.tar.gz.age"}) {
		t.Fatalf("zone pendant l'envoi : %v", sent)
	}
	if left := listDir(filepath.Join(b.dir, "staging")); len(left) != 0 {
		t.Fatalf("zone après l'exécution : %v", left)
	}
	st = b.run(context.Background(), Options{})
	if len(st.Prepares) != 0 {
		t.Fatalf("archive refaite le même jour : %+v", st.Prepares)
	}
}

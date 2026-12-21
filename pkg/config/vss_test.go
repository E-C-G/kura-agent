package config

import (
	"strings"
	"testing"
	"time"
)

func TestVSSSection(t *testing.T) {
	parse := func(section, jobKeys string) (*Config, error) {
		y := strings.Replace(minimal, "destination: DATA", "destination: DATA"+jobKeys, 1)
		y = strings.Replace(y, "%s", "E:/", 1) + section
		return Parse([]byte(y), LoadOptions{Env: testEnv()})
	}
	c, err := parse("", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.SnapshotJob(c.Jobs[0]) || c.VSSFailure() != VSSReadLive || c.VSSTimeout() != 2*time.Minute {
		t.Errorf("sans section : pas de cliché, read_live, 2 min")
	}
	c, err = parse("vss:\n  enabled: true\n  timeout: 5m\n  on_failure: error\n", "")
	if err != nil {
		t.Fatal(err)
	}
	if !c.SnapshotJob(c.Jobs[0]) || c.VSSFailure() != VSSError || c.VSSTimeout() != 5*time.Minute {
		t.Errorf("section lue : %+v", c.VSS)
	}
	c, err = parse("vss:\n  enabled: true\n", "\n    vss: false")
	if err != nil {
		t.Fatal(err)
	}
	if c.SnapshotJob(c.Jobs[0]) {
		t.Error("vss: false : lecture directe")
	}
	if j := (Job{Prepare: "zip"}); c.SnapshotJob(j) {
		t.Error("source d'une préparation : jamais de cliché")
	}
	for _, tc := range []struct{ section, job, want string }{
		{"vss:\n  enabled: true\n  on_failure: ignore\n", "", "read_live ou error"},
		{"vss:\n  enabled: true\n  timeout: -1m\n", "", "négative"},
		{"vss:\n  enabled: true\n  timeout: 1h\n", "", "30 min au plus"},
		{"vss:\n  enabled: true\n  writers: true\n", "", "writers"},
		{"", "\n    vss: true", "sans effet"},
		{"vss:\n  enabled: false\n", "\n    vss: true", "sans effet"},
	} {
		if _, err := parse(tc.section, tc.job); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q %q : erreur contenant %q attendue, reçu %v", tc.section, tc.job, tc.want, err)
		}
	}
}

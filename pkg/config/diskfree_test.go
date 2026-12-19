package config

import (
	"strings"
	"testing"
)

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"5GB": 5 * GB, "500MB": 500 * MB, "1TB": TB, "1.5gb": 3 * GB / 2, "0": 0, " 2 GB": 2 * GB} {
		if z, err := ParseSize(in); err != nil || z.Bytes != want {
			t.Errorf("%q : %d, %v (attendu %d)", in, z.Bytes, err, want)
		}
	}
	for _, in := range []string{"5", "5G", "GB", "-1GB", "cinq GB", ""} {
		if _, err := ParseSize(in); err == nil {
			t.Errorf("%q : refus attendu", in)
		}
	}
}

func TestDiskFreeWarningConfig(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1)
	cfg, err := Parse([]byte(base+"notify:\n  disk_free_warning:\n    percent: 5\n    min: 0\n"), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	if p, m := cfg.Notify.DiskFreeWarning.Thresholds(); p != 5 || m != 0 {
		t.Errorf("seuils lus : %v %v", p, m)
	}
	for _, bad := range []string{"    min: 5\n", "    percent: 120\n", "    max: 5GB\n"} {
		if _, err := Parse([]byte(base+"notify:\n  disk_free_warning:\n"+bad), LoadOptions{Env: testEnv()}); err == nil {
			t.Errorf("%q : refus attendu", bad)
		}
	}
	cfg, _ = Parse([]byte(base), LoadOptions{Env: testEnv()})
	if p, m := cfg.Notify.DiskFreeWarning.Thresholds(); p != 10 || m != 5*GB {
		t.Errorf("seuils par défaut : %v %v", p, m)
	}
}

// Avec les deux seuils, l'avertissement part sous le plus petit des deux.
func TestDiskFreeWarningLow(t *testing.T) {
	var def *DiskFreeWarning
	const tb, g = uint64(1 << 40), uint64(1 << 30)
	for _, c := range []struct {
		free, total uint64
		low         bool
	}{
		{4 * g, tb, true},      // sous 5 Go (et sous 10 %)
		{50 * g, tb, false},    // sous 10 % mais au-dessus de 5 Go
		{4 * g, 50 * g, true},  // 8 % de 50 Go = sous 5 Go
		{4 * g, 30 * g, false}, // 13 % : au-dessus de 10 % (3 Go)
		{2 * g, 30 * g, true},  // sous 3 Go
	} {
		if got := def.Low(c.free, c.total); got != c.low {
			t.Errorf("%d Go sur %d Go : %v", c.free/g, c.total/g, got)
		}
	}
	zero := 0.0
	onlyMin := &DiskFreeWarning{Percent: &zero}
	if !onlyMin.Low(4*g, 10*g) || onlyMin.Low(6*g, 10*g) {
		t.Error("percent: 0 : seul le volume compte")
	}
	off := &DiskFreeWarning{Percent: &zero, Min: &Size{}}
	if off.Low(0, tb) {
		t.Error("deux seuils à 0 : jamais d'avertissement")
	}
}

func TestIncludeMachine(t *testing.T) {
	base := strings.Replace(minimal, "%s", "E:/", 1) + "notify:\n  report:\n    type: healthchecks\n    url: https://hc-ping.com/x\n"
	cfg, err := Parse([]byte(base), LoadOptions{Env: testEnv()})
	if err != nil || !cfg.Notify.Report.MachineIncluded() {
		t.Fatalf("include_machine absent : actif par défaut (%v)", err)
	}
	cfg, err = Parse([]byte(base+"    include_machine: false\n"), LoadOptions{Env: testEnv()})
	if err != nil || cfg.Notify.Report.MachineIncluded() {
		t.Fatalf("include_machine: false : %v", err)
	}
}

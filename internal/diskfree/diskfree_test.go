package diskfree

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUsageAndVolume(t *testing.T) {
	dir := t.TempDir()
	free, total, err := Usage(dir)
	if err != nil || total == 0 || free > total {
		t.Fatalf("Usage : %d / %d, %v", free, total, err)
	}
	v, err := Volume(dir)
	if err != nil || v == "" {
		t.Fatalf("Volume : %q, %v", v, err)
	}
	sub := filepath.Join(dir, "a", "b")
	os.MkdirAll(sub, 0o755)
	if w, _ := Volume(sub); w != v {
		t.Errorf("même volume attendu : %q / %q", w, v)
	}
	if rel, err := filepath.Rel(v, dir); err != nil || filepath.IsAbs(rel) || rel == ".." || len(rel) >= 2 && rel[:2] == ".." {
		t.Errorf("%q doit contenir %q", v, dir)
	}
}

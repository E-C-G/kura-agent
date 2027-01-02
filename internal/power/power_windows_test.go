//go:build windows

package power

import (
	"os/exec"
	"strings"
	"testing"
)

// La demande est vue par Windows, puis levée. powercfg /requests exige un administrateur
// (le cas en CI).
func TestKeepAwakeSeenByWindows(t *testing.T) {
	const reason = "Kura essai KeepAwake"
	requests := func() string {
		out, err := exec.Command("powercfg.exe", "/requests").CombinedOutput()
		if err != nil {
			t.Skipf("powercfg /requests indisponible : %v : %s", err, out)
		}
		return string(out)
	}
	release, err := KeepAwake(reason)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if out := requests(); strings.Count(out, reason) != 2 {
		t.Errorf("demandes SYSTEM et EXECUTION attendues :\n%s", out)
	}
	release()
	release() // sans effet
	if out := requests(); strings.Contains(out, reason) {
		t.Errorf("demande non levée :\n%s", out)
	}
}

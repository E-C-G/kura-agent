package systemd

import (
	"fmt"
	"os/exec"
	"strings"
)

// System : gestionnaire réel (systemctl).
func System() Manager { return Manager{Run: systemctl} }

func systemctl(args ...string) error {
	out, err := exec.Command("systemctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s : %v %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Version renvoie la version de systemd de la machine (systemctl --version).
func Version() (int, error) {
	out, err := exec.Command("systemctl", "--version").Output()
	if err != nil {
		return 0, fmt.Errorf("systemctl --version : %v", err)
	}
	return ParseVersion(string(out))
}

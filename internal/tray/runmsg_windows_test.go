//go:build windows

package tray

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/E-C-G/kura-agent/internal/ipc"
)

// Préavis, fermeture et relance d'une application ne viennent que d'un processus
// administrateur (run de la tâche planifiée) : d'un autre client, ils sont ignorés
// avant toute réponse (p nil : une réponse ferait échouer le test).
func TestAppRequestsNeedPrivilegedClient(t *testing.T) {
	var buf bytes.Buffer
	a := &app{log: slog.New(slog.NewTextHandler(&buf, nil))}
	for _, typ := range []string{ipc.TypePromptClose, ipc.TypeClose, ipc.TypeStart} {
		buf.Reset()
		a.onRunMsg(nil, ipc.Msg{Type: typ, Process: "notepad.exe"}, func() bool { return false })
		if !strings.Contains(buf.String(), "non administrateur") {
			t.Errorf("%s accepté d'un client non administrateur : %q", typ, buf.String())
		}
	}
}

//go:build windows

package tray

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/state"
)

// Fenêtre « Détails de la dernière sauvegarde » : lecture seule, tirée de status.json
// (aucun accès au réseau ni droit d'administrateur), avec un bouton Copier pour le
// support. Les lignes d'espace disque faible sont en orange.

var (
	procOpenClipboard    = user32.NewProc("OpenClipboard")
	procEmptyClipboard   = user32.NewProc("EmptyClipboard")
	procSetClipboardData = user32.NewProc("SetClipboardData")
	procCloseClipboard   = user32.NewProc("CloseClipboard")
	procGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	procGlobalLock       = kernel32.NewProc("GlobalLock")
	procGlobalUnlock     = kernel32.NewProc("GlobalUnlock")
	procGlobalFree       = kernel32.NewProc("GlobalFree")
	procRtlMoveMemory    = kernel32.NewProc("RtlMoveMemory")

	dwClassOnce sync.Once
	dwClassErr  error
	dw          *detailsWin // une seule fenêtre à la fois (thread de l'interface)
)

const (
	dwClass      = "KuraDetailsWindow"
	idDwText     = 101
	idDwCopy     = 102
	idDwClose    = 103
	idCancel     = 2        // IDCANCEL : Échap dans IsDialogMessage
	cfUnicode    = 13       // CF_UNICODETEXT
	gmemMoveable = 0x0002   // GMEM_MOVEABLE
	lowDiskColor = 0x0078E6 // orange (COLORREF : 0x00BBGGRR)
)

type detailsWin struct {
	a    *app
	hwnd uintptr
	ctl  map[int]uintptr
	dpi  int32
	font uintptr
	text string
}

var dwWndProc = windows.NewCallback(func(hwnd, m, wParam, lParam uintptr) uintptr {
	if w := dw; w != nil && (w.hwnd == hwnd || w.hwnd == 0) {
		if r, ok := w.handle(hwnd, uint32(m), wParam, lParam); ok {
			return r
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wParam, lParam)
	return r
})

// detailsDialogHwnd : fenêtre à passer à IsDialogMessage (tabulation, Échap).
func detailsDialogHwnd() uintptr {
	if dw != nil {
		return dw.hwnd
	}
	return 0
}

// openDetails ouvre la fenêtre, ou la remet au premier plan avec un texte à jour.
func (a *app) openDetails() {
	susp, _ := state.ReadSuspension(paths.SuspendFile())
	text := Details(a.status, a.cfg, susp, time.Now())
	if dw != nil && dw.hwnd != 0 {
		dw.setText(text)
		procShowWindow.Call(dw.hwnd, 9) // SW_RESTORE
		procSetForegroundWindow.Call(dw.hwnd)
		return
	}
	if err := msftedit.Load(); err != nil {
		messageBox(a.hwnd, DetailsTitle, "Contrôle RichEdit indisponible (msftedit.dll) : "+err.Error(), mbOK|mbIconError)
		return
	}
	if err := registerClass(&dwClassOnce, &dwClassErr, dwClass, dwWndProc); err != nil {
		messageBox(a.hwnd, DetailsTitle, err.Error(), mbOK|mbIconError)
		return
	}
	w := &detailsWin{a: a, ctl: map[int]uintptr{}, dpi: systemDPI()}
	dw = w
	const style = wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox | wsMaximizeBox | wsThickFrame
	const exStyle = wsExControlPar | wsExAppWindow
	r := rect{0, 0, w.s(760), w.s(560)}
	procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&r)), style, 0, exStyle)
	cx, cy := r.Right-r.Left, r.Bottom-r.Top
	sx, _, _ := procGetSystemMetrics.Call(0)
	sy, _, _ := procGetSystemMetrics.Call(1)
	x, y := max((int32(sx)-cx)/2, 0), max((int32(sy)-cy)/2, 0)
	inst, _, _ := procGetModuleHandleW.Call(0)
	h, _, err := procCreateWindowExW.Call(exStyle, uintptr(unsafe.Pointer(utf16(dwClass))), uintptr(unsafe.Pointer(utf16(DetailsTitle))),
		style, uintptr(x), uintptr(y), uintptr(cx), uintptr(cy), 0, 0, inst, 0)
	if h == 0 {
		dw = nil
		messageBox(a.hwnd, DetailsTitle, fmt.Sprintf("CreateWindowEx : %v", err), mbOK|mbIconError)
		return
	}
	w.hwnd = h
	w.font = createFont(w.s(12), "Segoe UI")
	w.add(idDwText, "RICHEDIT50W", esMultiline|esReadOnly|esAutoVScroll|wsVScroll|wsTabStop, wsExClientEdge)
	w.add(idDwCopy, "BUTTON", bsPushButton|wsTabStop, 0)
	w.add(idDwClose, "BUTTON", bsPushButton|wsTabStop, 0)
	procSetWindowTextW.Call(w.ctl[idDwCopy], uintptr(unsafe.Pointer(utf16("Copier"))))
	procSetWindowTextW.Call(w.ctl[idDwClose], uintptr(unsafe.Pointer(utf16("Fermer"))))
	procSendMessageW.Call(w.ctl[idDwText], emSetTargetDev, 0, 1) // pas de retour à la ligne automatique
	w.setText(text)
	w.layout()
	procShowWindow.Call(h, swShow)
	procSetForegroundWindow.Call(h)
	procSetFocus.Call(w.ctl[idDwClose])
}

func (w *detailsWin) s(v int32) int32 { return v * w.dpi / 96 }

func (w *detailsWin) add(id int, class string, style, exStyle uint32) {
	inst, _, _ := procGetModuleHandleW.Call(0)
	h, _, _ := procCreateWindowExW.Call(uintptr(exStyle), uintptr(unsafe.Pointer(utf16(class))), uintptr(unsafe.Pointer(utf16(""))),
		uintptr(wsChild|wsVisible|style), 0, 0, 10, 10, w.hwnd, uintptr(id), inst, 0)
	if h != 0 && w.font != 0 && class == "BUTTON" {
		procSendMessageW.Call(h, wmSetFont, w.font, 1)
	}
	w.ctl[id] = h
}

func (w *detailsWin) layout() {
	var r rect
	procGetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	W, H := r.Right, r.Bottom
	m, btnW, btnH := w.s(8), w.s(110), w.s(30)
	move := func(id int, x, y, cx, cy int32) {
		procMoveWindow.Call(w.ctl[id], uintptr(x), uintptr(y), uintptr(max(cx, 1)), uintptr(max(cy, 1)), 1)
	}
	move(idDwText, m, m, W-2*m, H-3*m-btnH)
	move(idDwCopy, W-2*m-2*btnW, H-m-btnH, btnW, btnH)
	move(idDwClose, W-m-btnW, H-m-btnH, btnW, btnH)
}

// setText affiche le texte en Consolas ; les lignes d'espace disque faible en orange.
func (w *detailsWin) setText(text string) {
	w.text = text
	h := w.ctl[idDwText]
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	st := setTextEx{Flags: 0, Codepage: 1200}
	procSendMessageW.Call(h, emSetTextEx, uintptr(unsafe.Pointer(&st)), uintptr(unsafe.Pointer(utf16(strings.Join(lines, "\r\n")))))
	cf := charFormat2{Mask: cfmFace | cfmSize | cfmColor, Effects: cfeAutoColor, Height: 200} // 10 pt
	cf.Size = uint32(unsafe.Sizeof(cf))
	copy(cf.FaceName[:], windows.StringToUTF16("Consolas"))
	procSendMessageW.Call(h, emSetCharFormat, scfAll, uintptr(unsafe.Pointer(&cf)))
	pos := 0
	for _, l := range lines {
		n := utf16Len(l)
		if strings.Contains(l, "←") {
			r := charRange{int32(pos), int32(pos + n)}
			procSendMessageW.Call(h, emExSetSel, 0, uintptr(unsafe.Pointer(&r)))
			c := charFormat2{Mask: cfmColor, TextColor: lowDiskColor}
			c.Size = uint32(unsafe.Sizeof(c))
			procSendMessageW.Call(h, emSetCharFormat, scfSelection, uintptr(unsafe.Pointer(&c)))
		}
		pos += n + 1 // « \r » de fin de paragraphe
	}
	start := charRange{0, 0}
	procSendMessageW.Call(h, emExSetSel, 0, uintptr(unsafe.Pointer(&start)))
}

// copy met le texte dans le presse-papiers (CF_UNICODETEXT, fins de ligne Windows).
func (w *detailsWin) copy() error {
	u := windows.StringToUTF16(strings.ReplaceAll(w.text, "\n", "\r\n"))
	size := uintptr(len(u) * 2)
	if r, _, err := procOpenClipboard.Call(w.hwnd); r == 0 {
		return fmt.Errorf("presse-papiers indisponible : %v", err)
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	hmem, _, err := procGlobalAlloc.Call(gmemMoveable, size)
	if hmem == 0 {
		return fmt.Errorf("GlobalAlloc : %v", err)
	}
	p, _, err := procGlobalLock.Call(hmem)
	if p == 0 {
		procGlobalFree.Call(hmem)
		return fmt.Errorf("GlobalLock : %v", err)
	}
	procRtlMoveMemory.Call(p, uintptr(unsafe.Pointer(&u[0])), size)
	procGlobalUnlock.Call(hmem)
	if r, _, err := procSetClipboardData.Call(cfUnicode, hmem); r == 0 {
		procGlobalFree.Call(hmem) // sinon le presse-papiers en devient propriétaire
		return fmt.Errorf("SetClipboardData : %v", err)
	}
	return nil
}

func (w *detailsWin) handle(hwnd uintptr, m uint32, wParam, lParam uintptr) (uintptr, bool) {
	switch m {
	case wmSize:
		if w.ctl[idDwText] != 0 {
			w.layout()
		}
		return 0, true
	case wmCommand:
		id, code := int(wParam&0xFFFF), int(wParam>>16&0xFFFF)
		switch {
		case id == idDwCopy && code == bnClicked:
			if err := w.copy(); err != nil {
				messageBox(w.hwnd, DetailsTitle, err.Error(), mbOK|mbIconWarning)
			} else {
				procSetWindowTextW.Call(w.ctl[idDwCopy], uintptr(unsafe.Pointer(utf16("Copié"))))
			}
		case (id == idDwClose || id == idCancel) && code == bnClicked:
			procDestroyWindow.Call(w.hwnd)
		}
		return 0, true
	case wmClose:
		procDestroyWindow.Call(w.hwnd)
		return 0, true
	case wmDestroy:
		if w.font != 0 {
			procDeleteObject.Call(w.font)
		}
		dw = nil
		return 0, true
	}
	return 0, false
}

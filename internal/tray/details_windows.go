//go:build windows

package tray

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/state"
)

// Fenêtre « Détails de la dernière sauvegarde » : lecture seule, tirée de status.json
// et history.jsonl (aucun accès au réseau ni droit d'administrateur), avec un bouton
// Copier pour le support. Deux onglets : la dernière sauvegarde (lignes d'espace disque
// faible en orange) et les 30 derniers jours (résumé et jobs, comme kura-agent history).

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
	idDwTabs     = 104
	idCancel     = 2        // IDCANCEL : Échap dans IsDialogMessage
	cfUnicode    = 13       // CF_UNICODETEXT
	gmemMoveable = 0x0002   // GMEM_MOVEABLE
	lowDiskColor = 0x0078E6 // orange (COLORREF : 0x00BBGGRR)

	wsClipSiblings = 0x04000000
	tcmGetCurSel   = 0x130B
	tcmSetCurSel   = 0x130C
	tcmAdjustRect  = 0x1328
	tcmInsertItemW = 0x133E
	tcifText       = 0x0001
	tcnSelChange   = 0xFFFFFDD9 // TCN_SELCHANGE (-551)
	iccTabClasses  = 0x0008
)

// tcItem : TCITEMW.
type tcItem struct {
	Mask      uint32
	State     uint32
	StateMask uint32
	Text      *uint16
	TextMax   int32
	Image     int32
	LParam    uintptr
}

// Onglets de la fenêtre, dans l'ordre.
const (
	tabLast = iota
	tabHistory
)

type detailsWin struct {
	a     *app
	hwnd  uintptr
	ctl   map[int]uintptr
	dpi   int32
	font  uintptr
	text  string    // texte affiché (celui de l'onglet choisi)
	texts [2]string // texte de chaque onglet
	tab   int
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

// detailsTexts : texte de chaque onglet, relu à chaque ouverture.
func (a *app) detailsTexts() [2]string {
	now := time.Now()
	susp, _ := state.ReadSuspension(paths.SuspendFile())
	host, _ := os.Hostname()
	return [2]string{
		tabLast: Details(a.status, a.cfg, susp, now) + VerifySection(paths.VerifyFile()),
		tabHistory: HistoryDetails(HistoryInput{HistoryFile: paths.HistoryFile(), SuspendFile: paths.SuspendFile(),
			Status: a.status, Config: a.cfg, Host: host, Now: now}),
	}
}

// openDetails ouvre la fenêtre, ou la remet au premier plan avec un texte à jour.
func (a *app) openDetails() {
	texts := a.detailsTexts()
	if dw != nil && dw.hwnd != 0 {
		dw.texts = texts
		dw.setText(texts[dw.tab])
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
	initTabControls()
	w := &detailsWin{a: a, ctl: map[int]uintptr{}, dpi: systemDPI(), texts: texts}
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
	w.add(idDwTabs, "SysTabControl32", wsClipSiblings|wsTabStop, 0)
	for i, name := range []string{"Dernière sauvegarde", HistoryTab} {
		it := tcItem{Mask: tcifText, Text: utf16(name)}
		procSendMessageW.Call(w.ctl[idDwTabs], tcmInsertItemW, uintptr(i), uintptr(unsafe.Pointer(&it)))
	}
	w.add(idDwText, "RICHEDIT50W", esMultiline|esReadOnly|esAutoVScroll|wsVScroll|wsTabStop, wsExClientEdge)
	w.add(idDwCopy, "BUTTON", bsPushButton|wsTabStop, 0)
	w.add(idDwClose, "BUTTON", bsPushButton|wsTabStop, 0)
	procSetWindowTextW.Call(w.ctl[idDwCopy], uintptr(unsafe.Pointer(utf16("Copier"))))
	procSetWindowTextW.Call(w.ctl[idDwClose], uintptr(unsafe.Pointer(utf16("Fermer"))))
	procSendMessageW.Call(w.ctl[idDwText], emSetTargetDev, 0, 1) // pas de retour à la ligne automatique
	w.setText(texts[tabLast])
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
	if h != 0 && w.font != 0 && (class == "BUTTON" || class == "SysTabControl32") {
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
	// Onglets sur toute la zone au-dessus des boutons, texte dans leur zone d'affichage.
	tabs := rect{m, m, W - m, H - 2*m - btnH}
	move(idDwTabs, tabs.Left, tabs.Top, tabs.Right-tabs.Left, tabs.Bottom-tabs.Top)
	inner := tabs
	procSendMessageW.Call(w.ctl[idDwTabs], tcmAdjustRect, 0, uintptr(unsafe.Pointer(&inner)))
	move(idDwText, inner.Left, inner.Top, inner.Right-inner.Left, inner.Bottom-inner.Top)
	procSetWindowPos.Call(w.ctl[idDwText], 0, 0, 0, 0, 0, swpNoMove|swpNoSize|0x0010) // SWP_NOACTIVATE ; HWND_TOP : au-dessus des onglets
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
	case wmNotify:
		hdr := *(**nmhdr)(unsafe.Pointer(&lParam))
		if int(hdr.IDFrom) == idDwTabs && hdr.Code == tcnSelChange {
			sel, _, _ := procSendMessageW.Call(w.ctl[idDwTabs], tcmGetCurSel, 0, 0)
			if i := int(sel); i >= 0 && i < len(w.texts) {
				w.tab = i
				w.setText(w.texts[i])
				procSetWindowTextW.Call(w.ctl[idDwCopy], uintptr(unsafe.Pointer(utf16("Copier"))))
			}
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

// initTabControls enregistre la classe des onglets (comctl32).
func initTabControls() {
	lib, err := windows.LoadLibrary("comctl32.dll")
	if err != nil {
		return
	}
	proc, err := windows.GetProcAddress(lib, "InitCommonControlsEx")
	if err != nil {
		return
	}
	icc := initCommonControlsEx{Size: uint32(unsafe.Sizeof(initCommonControlsEx{})), ICC: iccTabClasses | iccStandard}
	syscallN(proc, uintptr(unsafe.Pointer(&icc)))
}

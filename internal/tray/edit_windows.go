//go:build windows

package tray

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/E-C-G/kura-agent/internal/confedit"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Éditeur de configuration : processus élevé (kura-agentw.exe config edit, lancé par
// l'icône avec le verbe runas), fenêtre Win32 avec un contrôle RichEdit (msftedit.dll,
// livré avec Windows). Il n'a aucune boîte de fichier : il ne lit et n'écrit que
// config.yaml et ses copies, par les fonctions d'EditOptions.

var (
	msftedit                  = windows.NewLazySystemDLL("msftedit.dll")
	procMoveWindow            = user32.NewProc("MoveWindow")
	procGetClientRect         = user32.NewProc("GetClientRect")
	procSetFocus              = user32.NewProc("SetFocus")
	procGetKeyState           = user32.NewProc("GetKeyState")
	procFindWindowW           = user32.NewProc("FindWindowW")
	procGetSysColor           = user32.NewProc("GetSysColor")
	procGetWindowTextLengthW  = user32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW        = user32.NewProc("GetWindowTextW")
	wtsapi32                  = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSQuerySessionInfoW  = wtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory         = wtsapi32.NewProc("WTSFreeMemory")
	iidITextDocument          = windows.GUID{Data1: 0x8CC497C0, Data2: 0xA1DF, Data3: 0x11CE, Data4: [8]byte{0x80, 0x98, 0x00, 0xAA, 0x00, 0x47, 0xBE, 0x5D}}
	edClassOnce, dlgClassOnce sync.Once
	edClassErr, dlgClassErr   error
)

const (
	edClass  = "KuraConfigEditor"
	dlgClass = "KuraConfigDialog"

	wmSize           = 0x0005
	wmGetMinMaxInfo  = 0x0024
	wmQueryEndSess   = 0x0011
	wmEndSession     = 0x0016
	wmKeyDown        = 0x0100
	vkReturn         = 0x0D
	vkTab            = 0x09
	vkControl        = 0x11
	vkShift          = 0x10
	vkF3             = 0x72
	wsThickFrame     = 0x00040000
	wsMaximizeBox    = 0x00010000
	wsExDlgModal     = 0x00000001
	ssNotify         = 0x0100
	ssCenterImage    = 0x0200
	esMultiline      = 0x0004
	esAutoVScroll    = 0x0040
	esAutoHScroll    = 0x0080
	esNoHideSel      = 0x0100
	esWantReturn     = 0x1000
	esReadOnly       = 0x0800
	esPassword       = 0x0020
	esRight          = 0x0002
	wsHScroll        = 0x00100000
	lbsNotify        = 0x0001
	lbAddString      = 0x0180
	lbGetCurSel      = 0x0188
	lbSetCurSel      = 0x0186
	lbnDblClk        = 2
	enChange         = 0x0300
	enUpdate         = 0x0400
	enVScroll        = 0x0602
	stnClicked       = 0
	emSetSel         = 0x00B1
	emScrollCaret    = 0x00B7
	emLineScroll     = 0x00B6
	emGetLineCount   = 0x00BA
	emLineIndex      = 0x00BB
	emReplaceSel     = 0x00C2
	emGetFirstVis    = 0x00CE
	emSetReadOnly    = 0x00CF
	emGetLine        = 0x00C4
	emLineLength     = 0x00C1
	emExGetSel       = wmUser + 52
	emExLineFromChar = wmUser + 54
	emExSetSel       = wmUser + 55
	emExLimitText    = wmUser + 53
	emGetOleIface    = wmUser + 60
	emSetBkgndColor  = wmUser + 67
	emSetCharFormat  = wmUser + 68
	emSetEventMask   = wmUser + 69
	emSetTargetDev   = wmUser + 72
	emGetTextEx      = wmUser + 94
	emGetTextLenEx   = wmUser + 95
	emSetTextEx      = wmUser + 97
	emFindTextExW    = wmUser + 124
	emGetScrollPos   = wmUser + 221
	emSetScrollPos   = wmUser + 222
	enmChange        = 0x0001
	enmUpdate        = 0x0002
	enmScroll        = 0x0004
	scfDefault       = 0x0000
	scfSelection     = 0x0001
	scfAll           = 0x0004
	cfmBold          = 0x00000001
	cfmColor         = 0x40000000
	cfmFace          = 0x20000000
	cfmSize          = 0x80000000
	cfeAutoColor     = 0x40000000
	frDown           = 0x00000001
	colorBtnFace     = 15
	tomSuspend       = -9999995
	tomResume        = -9999994

	edTimerCheck  = 1
	edTimerGutter = 2
	edTimerColor  = 3

	// Résultats des boîtes (identifiants de boutons).
	resCancel = 0
	resOK     = 1000 + iota
	resAlt
	resBack
)

// Contrôles de l'éditeur.
const (
	idEdText = 301 + iota
	idEdGutter
	idEdInfo
	idEdFind
	idEdFindNext
	idEdBand
	idEdLog
	idEdVersions
	idEdExclude
	idEdSimulate
	idEdStatus
	idEdApply
	idEdCancel
	idDlgText
	idDlgEdit1
	idDlgEdit2
	idDlgList
	idDlgLabel
)

type charRange struct{ Min, Max int32 }

type charFormat2 struct {
	Size           uint32
	Mask           uint32
	Effects        uint32
	Height         int32
	Offset         int32
	TextColor      uint32
	CharSet        byte
	PitchAndFamily byte
	FaceName       [32]uint16
	Weight         uint16
	Spacing        int16
	BackColor      uint32
	LCID           uint32
	Reserved       uint32
	Style          int16
	Kerning        uint16
	UnderlineType  byte
	Animation      byte
	RevAuthor      byte
	UnderlineColor byte
}

type getTextEx struct {
	Cb          uint32
	Flags       uint32
	Codepage    uint32
	DefaultChar uintptr
	UsedDefChar uintptr
}

type getTextLengthEx struct {
	Flags    uint32
	Codepage uint32
}

type setTextEx struct {
	Flags    uint32
	Codepage uint32
}

type findTextEx struct {
	Range charRange
	Text  *uint16
	Found charRange
}

type minMaxInfo struct {
	Reserved, MaxSize, MaxPosition, MinTrackSize, MaxTrackSize point
}

// Couleurs (COLORREF 0x00BBGGRR).
var tokenColors = map[tokenKind]uint32{
	tokKey:     0x00803000, // bleu foncé
	tokComment: 0x005A7A5A, // vert gris
	tokString:  0x001515A3, // rouge sombre
	tokAnchor:  0x00800080, // violet
	tokMarker:  0x00606060, // gris
}

// editor : la fenêtre (une par processus, thread de l'interface).
type editor struct {
	opt  EditOptions
	hwnd uintptr
	font uintptr
	mono uintptr
	dpi  int32
	ctl  map[int]uintptr

	installed   []byte // config.yaml tel que lu à l'ouverture (ou rechargé)
	baseSHA     string // empreinte de installed : contrôle de conflit
	crlf        bool   // fins de ligne du fichier
	problems    []config.Problem
	busy        bool // application en cours
	applied     bool
	lastLines   int
	doc         unsafe.Pointer // ITextDocument (coloration hors annulation), nil si indisponible
	suspendSync bool

	mu    sync.Mutex
	queue []func()
}

var ed *editor

// EditMain ouvre l'éditeur et rend le code de sortie : 0 configuration appliquée,
// 1 fermé sans appliquer, 2 erreur.
func EditMain(opt EditOptions) int {
	runtime.LockOSThread()
	procSetProcessDpiAwarenessCtx.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
	_, _ = loadTaskDialog()                         // comctl32 v6 (styles des contrôles)
	if err := msftedit.Load(); err != nil {
		messageBox(0, EditTitle, "Contrôle RichEdit indisponible (msftedit.dll) : "+err.Error(), mbOK|mbIconError)
		return 2
	}
	release, err := opt.Lock()
	if errors.Is(err, ErrEditorOpen) {
		if h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(utf16(edClass))), 0); h != 0 {
			procShowWindow.Call(h, 9) // SW_RESTORE
			procSetForegroundWindow.Call(h)
		}
		return 1
	}
	if err != nil {
		messageBox(0, EditTitle, "Éditeur indisponible : "+err.Error(), mbOK|mbIconError)
		return 2
	}
	defer release()

	data, err := os.ReadFile(opt.ConfigFile)
	if err != nil {
		messageBox(0, EditTitle, fmt.Sprintf("Lecture de %s impossible : %v", opt.ConfigFile, err), mbOK|mbIconError)
		return 2
	}
	e, err := newEditor(opt, data)
	if err != nil {
		messageBox(0, EditTitle, "Fenêtre indisponible : "+err.Error(), mbOK|mbIconError)
		return 2
	}
	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if e.preTranslate(&m) {
			continue
		}
		if r, _, _ := procIsDialogMessageW.Call(e.hwnd, uintptr(unsafe.Pointer(&m))); r != 0 {
			continue
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	e.releaseDoc()
	if e.applied {
		return 0
	}
	return 1
}

// SessionUser : compte ouvert dans la session du processus (DOMAINE\nom), même pour
// un processus élevé avec d'autres identifiants.
func SessionUser() string {
	query := func(class uintptr) string {
		var buf *uint16
		var n uint32
		r, _, _ := procWTSQuerySessionInfoW.Call(0, 0xFFFFFFFF, class, uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)))
		if r == 0 || buf == nil {
			return ""
		}
		defer procWTSFreeMemory.Call(uintptr(unsafe.Pointer(buf)))
		return windows.UTF16PtrToString(buf)
	}
	name, domain := query(5), query(7) // WTSUserName, WTSDomainName
	if name == "" {
		return ""
	}
	if domain == "" {
		return name
	}
	return domain + `\` + name
}

var edWndProc = windows.NewCallback(func(hwnd, m, wParam, lParam uintptr) uintptr {
	if e := ed; e != nil && (e.hwnd == hwnd || e.hwnd == 0) {
		if r, ok := e.handle(hwnd, uint32(m), wParam, lParam); ok {
			return r
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wParam, lParam)
	return r
})

func registerClass(once *sync.Once, errp *error, name string, proc uintptr) error {
	once.Do(func() {
		inst, _, _ := procGetModuleHandleW.Call(0)
		cursor, _, _ := procLoadCursorW.Call(0, 32512) // IDC_ARROW
		wc := wndClassEx{Size: uint32(unsafe.Sizeof(wndClassEx{})), WndProc: proc, Instance: inst,
			Cursor: cursor, Background: colorBtnFace + 1, ClassName: utf16(name)}
		if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			*errp = fmt.Errorf("RegisterClassEx %s : %v", name, err)
		}
	})
	return *errp
}

func systemDPI() int32 {
	if procGetDpiForSystem.Find() == nil {
		if d, _, _ := procGetDpiForSystem.Call(); d != 0 {
			return int32(d)
		}
	}
	return 96
}

func newEditor(opt EditOptions, data []byte) (*editor, error) {
	if err := registerClass(&edClassOnce, &edClassErr, edClass, edWndProc); err != nil {
		return nil, err
	}
	initCommonControls()
	e := &editor{opt: opt, ctl: map[int]uintptr{}, dpi: systemDPI()}
	ed = e
	const style = wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox | wsMaximizeBox | wsThickFrame
	const exStyle = wsExControlPar | wsExAppWindow
	r := rect{0, 0, e.s(1000), e.s(720)}
	procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&r)), style, 0, exStyle)
	w, h := r.Right-r.Left, r.Bottom-r.Top
	sx, _, _ := procGetSystemMetrics.Call(0)
	sy, _, _ := procGetSystemMetrics.Call(1)
	x, y := max((int32(sx)-w)/2, 0), max((int32(sy)-h)/2, 0)
	title := EditTitle
	if opt.Host != "" {
		title += " de " + opt.Host
	}
	inst, _, _ := procGetModuleHandleW.Call(0)
	hw, _, err := procCreateWindowExW.Call(exStyle, uintptr(unsafe.Pointer(utf16(edClass))), uintptr(unsafe.Pointer(utf16(title))),
		style, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, inst, 0)
	if hw == 0 {
		ed = nil
		return nil, fmt.Errorf("CreateWindowEx : %v", err)
	}
	e.hwnd = hw
	e.font = createFont(e.s(12), "Segoe UI")
	e.mono = createFont(e.s(13), "Consolas")
	e.build()
	e.load(data)
	e.layout()
	procShowWindow.Call(hw, swShow)
	procSetForegroundWindow.Call(hw)
	procSetFocus.Call(e.ctl[idEdText])
	procSetTimer.Call(hw, edTimerGutter, 200, 0)
	return e, nil
}

func createFont(px int32, face string) uintptr {
	f, _, _ := procCreateFontW.Call(uintptr(-px), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16(face))))
	return f
}

func (e *editor) s(v int32) int32 { return v * e.dpi / 96 }

// add crée un contrôle (positions posées ensuite par layout).
func (e *editor) add(id int, class, text string, style, exStyle uint32, font uintptr) uintptr {
	inst, _, _ := procGetModuleHandleW.Call(0)
	h, _, _ := procCreateWindowExW.Call(uintptr(exStyle), uintptr(unsafe.Pointer(utf16(class))), uintptr(unsafe.Pointer(utf16(text))),
		uintptr(wsChild|wsVisible|style), 0, 0, 10, 10, e.hwnd, uintptr(id), inst, 0)
	if h != 0 && font != 0 {
		procSendMessageW.Call(h, wmSetFont, font, 1)
	}
	e.ctl[id] = h
	return h
}

func (e *editor) build() {
	info := "Configuration : " + e.opt.ConfigFile + "  ·  vérifiée en continu ; Ctrl+S : appliquer ; Ctrl+F : rechercher"
	e.add(idEdInfo, "STATIC", info, ssLeft|ssEndEllipsis|ssCenterImage, 0, e.font)
	e.add(idEdFind, "EDIT", "", esAutoHScroll|wsTabStop|wsBorder, 0, e.font)
	e.add(idEdFindNext, "BUTTON", "Suivant", bsPushButton|wsTabStop, 0, e.font)

	gutter := e.add(idEdGutter, "RICHEDIT50W", "", esMultiline|esReadOnly|esRight, 0, 0)
	text := e.add(idEdText, "RICHEDIT50W", "", esMultiline|esAutoVScroll|esAutoHScroll|esNoHideSel|esWantReturn|wsVScroll|wsHScroll|wsTabStop, wsExClientEdge, 0)
	for _, h := range []uintptr{gutter, text} {
		procSendMessageW.Call(h, emExLimitText, 0, 16<<20)
		procSendMessageW.Call(h, emSetTargetDev, 0, 1) // pas de retour à la ligne automatique
		e.monoFormat(h)
	}
	face, _, _ := procGetSysColor.Call(colorBtnFace)
	procSendMessageW.Call(gutter, emSetBkgndColor, 0, face)
	procSendMessageW.Call(text, emSetEventMask, 0, enmChange|enmUpdate|enmScroll)
	e.doc = textDocument(text)

	e.add(idEdBand, "STATIC", "", ssLeft|ssNotify, 0, e.font)
	e.add(idEdLog, "EDIT", "", esMultiline|esReadOnly|esAutoVScroll|wsVScroll, wsExClientEdge, e.mono)
	e.add(idEdVersions, "BUTTON", "Versions précédentes…", bsPushButton|wsTabStop, 0, e.font)
	if e.opt.Failed != nil {
		e.add(idEdExclude, "BUTTON", "Exclure un fichier en échec…", bsPushButton|wsTabStop, 0, e.font)
	}
	if e.opt.Simulate != nil && e.opt.Jobs != nil {
		e.add(idEdSimulate, "BUTTON", "Simuler…", bsPushButton|wsTabStop, 0, e.font)
	}
	e.add(idEdStatus, "STATIC", "", ssLeft|ssEndEllipsis|ssCenterImage, 0, e.font)
	e.add(idEdApply, "BUTTON", "Appliquer…", bsPushButton|wsTabStop, 0, e.font)
	e.add(idEdCancel, "BUTTON", "Fermer", bsPushButton|wsTabStop, 0, e.font)
}

// monoFormat : police à chasse fixe, couleur automatique, pour tout le texte et la
// saisie à venir.
func (e *editor) monoFormat(h uintptr) {
	cf := charFormat2{Mask: cfmFace | cfmSize | cfmColor, Effects: cfeAutoColor, Height: 200} // 10 pt (twips)
	cf.Size = uint32(unsafe.Sizeof(cf))
	copy(cf.FaceName[:], windows.StringToUTF16("Consolas"))
	procSendMessageW.Call(h, emSetCharFormat, scfAll, uintptr(unsafe.Pointer(&cf)))
	procSendMessageW.Call(h, emSetCharFormat, scfDefault, uintptr(unsafe.Pointer(&cf)))
}

// layout place les contrôles selon la taille de la fenêtre.
func (e *editor) layout() {
	var r rect
	procGetClientRect.Call(e.hwnd, uintptr(unsafe.Pointer(&r)))
	W, H := r.Right, r.Bottom
	m := e.s(8)
	move := func(id int, x, y, w, h int32) {
		procMoveWindow.Call(e.ctl[id], uintptr(x), uintptr(y), uintptr(max(w, 1)), uintptr(max(h, 1)), 1)
	}
	row := e.s(26)
	findW, nextW := e.s(220), e.s(80)
	move(idEdInfo, m, m, W-3*m-findW-nextW-m, row)
	move(idEdFind, W-2*m-findW-nextW, m+e.s(2), findW, row-e.s(4))
	move(idEdFindNext, W-m-nextW, m, nextW, row)

	bottomBtns := H - m - e.s(30)
	logH := e.s(110)
	logY := bottomBtns - m - logH
	bandH := e.s(36)
	bandY := logY - e.s(4) - bandH
	top := m + row + e.s(6)
	gutterW := e.s(52)
	move(idEdGutter, m, top+e.s(2), gutterW, bandY-e.s(6)-top-e.s(2))
	move(idEdText, m+gutterW+e.s(2), top, W-2*m-gutterW-e.s(2), bandY-e.s(6)-top)
	move(idEdBand, m, bandY, W-2*m, bandH)
	move(idEdLog, m, logY, W-2*m, logH)
	btnW := e.s(120)
	x := m
	for _, b := range []struct {
		id int
		w  int32
	}{{idEdVersions, e.s(170)}, {idEdExclude, e.s(210)}, {idEdSimulate, e.s(100)}} {
		if e.ctl[b.id] == 0 {
			continue
		}
		move(b.id, x, bottomBtns, b.w, e.s(30))
		x += b.w + m
	}
	move(idEdStatus, x+e.s(4), bottomBtns, W-m-2*btnW-m-x-e.s(8), e.s(30))
	move(idEdApply, W-2*m-2*btnW, bottomBtns, btnW, e.s(30))
	move(idEdCancel, W-m-btnW, bottomBtns, btnW, e.s(30))
	e.syncGutter(true)
}

// --- texte ------------------------------------------------------------------------

// load met data dans l'éditeur comme version installée de référence.
func (e *editor) load(data []byte) {
	e.installed = data
	e.baseSHA = confedit.SHA256(data)
	_, e.crlf = splitText(string(data))
	e.setText(string(data))
	e.check()
}

func (e *editor) setText(s string) { e.replaceText(s, false) }

// replaceText remplace tout le texte ; keepUndo : l'opération peut être annulée
// (Ctrl+Z), pour une modification faite par une aide.
func (e *editor) replaceText(s string, keepUndo bool) {
	h := e.ctl[idEdText]
	mask, _, _ := procSendMessageW.Call(h, emSetEventMask, 0, 0)
	lines, _ := splitText(s)
	st := setTextEx{Flags: 0, Codepage: 1200} // ST_DEFAULT : vide la pile d'annulation
	if keepUndo {
		st.Flags = 1 // ST_KEEPUNDO
	}
	procSendMessageW.Call(h, emSetTextEx, uintptr(unsafe.Pointer(&st)), uintptr(unsafe.Pointer(utf16(strings.Join(lines, "\r\n")))))
	e.monoFormat(h)
	procSendMessageW.Call(h, emSetEventMask, 0, mask)
	e.colorize()
	e.syncGutter(true)
}

// rawText : contenu du contrôle (fins de ligne « \r »).
func (e *editor) rawText() string {
	h := e.ctl[idEdText]
	gl := getTextLengthEx{Flags: 8 | 2, Codepage: 1200} // GTL_NUMCHARS | GTL_PRECISE
	n, _, _ := procSendMessageW.Call(h, emGetTextLenEx, uintptr(unsafe.Pointer(&gl)), 0)
	buf := make([]uint16, int(n)+1)
	gt := getTextEx{Cb: uint32(len(buf) * 2), Codepage: 1200}
	procSendMessageW.Call(h, emGetTextEx, uintptr(unsafe.Pointer(&gt)), uintptr(unsafe.Pointer(&buf[0])))
	return windows.UTF16ToString(buf)
}

// text : contenu à installer, avec les fins de ligne du fichier. Identique à la
// version installée au saut de ligne final près : la version installée telle quelle.
func (e *editor) text() []byte {
	lines, _ := splitText(e.rawText())
	s := joinText(lines, e.crlf)
	inst := string(e.installed)
	if strings.TrimRight(s, "\r\n") == strings.TrimRight(inst, "\r\n") {
		return e.installed
	}
	nl := "\n"
	if e.crlf {
		nl = "\r\n"
	}
	s = strings.TrimRight(s, "\r\n") + nl
	return []byte(s)
}

func (e *editor) modified() bool { return !bytes.Equal(e.text(), e.installed) }

// --- numéros de ligne -------------------------------------------------------------

func (e *editor) lineCount() int {
	n, _, _ := procSendMessageW.Call(e.ctl[idEdText], emGetLineCount, 0, 0)
	return int(n)
}

// syncGutter met les numéros à jour (si le nombre de lignes change) et aligne leur
// défilement sur celui du texte.
func (e *editor) syncGutter(force bool) {
	if e.suspendSync {
		return
	}
	g := e.ctl[idEdGutter]
	n := e.lineCount()
	if force || n != e.lastLines {
		e.lastLines = n
		var b strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "%d ", i)
			if i < n {
				b.WriteString("\r\n")
			}
		}
		st := setTextEx{Codepage: 1200}
		procSendMessageW.Call(g, emSetTextEx, uintptr(unsafe.Pointer(&st)), uintptr(unsafe.Pointer(utf16(b.String()))))
		e.monoFormat(g)
	}
	first, _, _ := procSendMessageW.Call(e.ctl[idEdText], emGetFirstVis, 0, 0)
	gfirst, _, _ := procSendMessageW.Call(g, emGetFirstVis, 0, 0)
	if d := int(first) - int(gfirst); d != 0 {
		procSendMessageW.Call(g, emLineScroll, 0, uintptr(d))
	}
}

// --- coloration -------------------------------------------------------------------

// textDocument rend l'interface ITextDocument du contrôle (pour suspendre
// l'annulation pendant la coloration), ou nil.
func textDocument(h uintptr) unsafe.Pointer {
	var ole unsafe.Pointer
	if r, _, _ := procSendMessageW.Call(h, emGetOleIface, 0, uintptr(unsafe.Pointer(&ole))); r == 0 || ole == nil {
		return nil
	}
	defer comCall(ole, 2) // Release
	var doc unsafe.Pointer
	if hr := comCall(ole, 0, uintptr(unsafe.Pointer(&iidITextDocument)), uintptr(unsafe.Pointer(&doc))); hr != 0 {
		return nil
	}
	return doc
}

// comCall appelle la méthode n° idx de la table virtuelle de obj.
func comCall(obj unsafe.Pointer, idx int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, idx*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

func (e *editor) releaseDoc() {
	if e.doc != nil {
		comCall(e.doc, 2)
		e.doc = nil
	}
}

// colorize colore clés, chaînes, ancres et commentaires. Sans ITextDocument (annulation
// impossible à suspendre), pas de coloration : Ctrl+Z ne doit défaire que la saisie.
func (e *editor) colorize() {
	if e.doc == nil {
		return
	}
	h := e.ctl[idEdText]
	const (
		idxFreeze   = 18
		idxUnfreeze = 19
		idxUndo     = 22
	)
	suspend, resume := int32(tomSuspend), int32(tomResume)
	var count int32
	comCall(e.doc, idxUndo, uintptr(suspend), 0)
	comCall(e.doc, idxFreeze, uintptr(unsafe.Pointer(&count)))
	mask, _, _ := procSendMessageW.Call(h, emSetEventMask, 0, 0)
	var sel charRange
	procSendMessageW.Call(h, emExGetSel, 0, uintptr(unsafe.Pointer(&sel)))
	var scroll point
	procSendMessageW.Call(h, emGetScrollPos, 0, uintptr(unsafe.Pointer(&scroll)))

	auto := charFormat2{Mask: cfmColor, Effects: cfeAutoColor}
	auto.Size = uint32(unsafe.Sizeof(auto))
	procSendMessageW.Call(h, emSetCharFormat, scfAll, uintptr(unsafe.Pointer(&auto)))
	lines, _ := splitText(e.rawText())
	pos := 0
	for _, l := range lines {
		for _, sp := range yamlSpans(l) {
			r := charRange{int32(pos + sp.Start), int32(pos + sp.End)}
			procSendMessageW.Call(h, emExSetSel, 0, uintptr(unsafe.Pointer(&r)))
			cf := charFormat2{Mask: cfmColor, TextColor: tokenColors[sp.Kind]}
			cf.Size = uint32(unsafe.Sizeof(cf))
			procSendMessageW.Call(h, emSetCharFormat, scfSelection, uintptr(unsafe.Pointer(&cf)))
		}
		pos += utf16Len(l) + 1 // « \r » de fin de paragraphe
	}

	procSendMessageW.Call(h, emExSetSel, 0, uintptr(unsafe.Pointer(&sel)))
	procSendMessageW.Call(h, emSetScrollPos, 0, uintptr(unsafe.Pointer(&scroll)))
	procSendMessageW.Call(h, emSetEventMask, 0, mask)
	comCall(e.doc, idxUnfreeze, uintptr(unsafe.Pointer(&count)))
	comCall(e.doc, idxUndo, uintptr(resume), 0)
}

// --- vérification -----------------------------------------------------------------

// check vérifie le texte (hors ligne) et met à jour le bandeau et le bouton.
func (e *editor) check() {
	e.problems = nil
	if e.opt.Check != nil {
		e.problems = e.opt.Check(e.text())
	}
	switch {
	case len(e.problems) == 0 && !e.modified():
		e.setBand("Configuration installée, sans erreur. Modifiez-la puis « Appliquer… ».")
	case len(e.problems) == 0:
		e.setBand("Aucune erreur détectée. « Appliquer… » lancera la vérification complète (validate) avant d'installer.")
	default:
		p := e.problems[0]
		more := ""
		if n := len(e.problems); n > 1 {
			more = fmt.Sprintf("   (+%d autre(s) : voir en bas)", n-1)
		}
		e.setBand("Erreur " + p.String() + more + "   — cliquer pour y aller")
		e.setLog(problemsText(e.problems))
	}
	e.enable()
}

func problemsText(ps []config.Problem) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.String() + "\r\n")
	}
	return b.String()
}

func (e *editor) setBand(s string) {
	procSetWindowTextW.Call(e.ctl[idEdBand], uintptr(unsafe.Pointer(utf16(s))))
}
func (e *editor) status(s string) {
	procSetWindowTextW.Call(e.ctl[idEdStatus], uintptr(unsafe.Pointer(utf16(s))))
}

func (e *editor) setLog(s string) {
	procSetWindowTextW.Call(e.ctl[idEdLog], uintptr(unsafe.Pointer(utf16(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")))))
}

func (e *editor) appendLog(s string) {
	h := e.ctl[idEdLog]
	n, _, _ := procGetWindowTextLengthW.Call(h)
	procSendMessageW.Call(h, emSetSel, n, n)
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
	procSendMessageW.Call(h, emReplaceSel, 0, uintptr(unsafe.Pointer(utf16(s))))
}

func (e *editor) logText() string {
	h := e.ctl[idEdLog]
	n, _, _ := procGetWindowTextLengthW.Call(h)
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return strings.ReplaceAll(windows.UTF16ToString(buf), "\r\n", "\n")
}

func (e *editor) enable() {
	on := func(id int, v bool) {
		b := uintptr(0)
		if v {
			b = 1
		}
		procEnableWindow.Call(e.ctl[id], b)
	}
	on(idEdApply, !e.busy && len(e.problems) == 0 && e.modified())
	on(idEdVersions, !e.busy)
	on(idEdExclude, !e.busy)
	on(idEdSimulate, !e.busy && len(e.problems) == 0)
	on(idEdCancel, !e.busy)
	ro := uintptr(0)
	if e.busy {
		ro = 1
	}
	procSendMessageW.Call(e.ctl[idEdText], emSetReadOnly, ro, 0)
}

// gotoPos place le curseur ligne / colonne (à partir de 1).
func (e *editor) gotoPos(line, col int) {
	h := e.ctl[idEdText]
	start, _, _ := procSendMessageW.Call(h, emLineIndex, uintptr(max(line-1, 0)), 0)
	if int32(start) < 0 {
		return
	}
	cp := int32(start) + int32(max(col-1, 0))
	r := charRange{cp, cp}
	procSendMessageW.Call(h, emExSetSel, 0, uintptr(unsafe.Pointer(&r)))
	procSendMessageW.Call(h, emScrollCaret, 0, 0)
	procSetFocus.Call(h)
	e.syncGutter(false)
}

// --- clavier ----------------------------------------------------------------------

func keyDown(vk uintptr) bool {
	s, _, _ := procGetKeyState.Call(vk)
	return int16(s) < 0
}

// preTranslate traite les raccourcis avant IsDialogMessage ; vrai si le message est
// consommé.
func (e *editor) preTranslate(m *msg) bool {
	if m.Message != wmKeyDown {
		return false
	}
	ctrl := keyDown(vkControl)
	switch {
	case ctrl && m.WParam == 'S':
		if !e.busy {
			e.apply()
		}
		return true
	case ctrl && m.WParam == 'F':
		procSetFocus.Call(e.ctl[idEdFind])
		procSendMessageW.Call(e.ctl[idEdFind], emSetSel, 0, ^uintptr(0))
		return true
	case m.WParam == vkF3, m.Hwnd == e.ctl[idEdFind] && m.WParam == vkReturn:
		e.findNext()
		return true
	}
	if m.Hwnd != e.ctl[idEdText] || e.busy {
		return false
	}
	switch {
	case m.WParam == vkReturn && !ctrl:
		procSendMessageW.Call(m.Hwnd, emReplaceSel, 1, uintptr(unsafe.Pointer(utf16("\r"+indentOf(e.currentLine())))))
		return true
	case m.WParam == vkTab && !ctrl && !keyDown(vkShift):
		procSendMessageW.Call(m.Hwnd, emReplaceSel, 1, uintptr(unsafe.Pointer(utf16("  "))))
		return true
	}
	return false
}

// currentLine : texte de la ligne du curseur, jusqu'au curseur.
func (e *editor) currentLine() string {
	h := e.ctl[idEdText]
	var sel charRange
	procSendMessageW.Call(h, emExGetSel, 0, uintptr(unsafe.Pointer(&sel)))
	line, _, _ := procSendMessageW.Call(h, emExLineFromChar, 0, uintptr(sel.Min))
	start, _, _ := procSendMessageW.Call(h, emLineIndex, line, 0)
	n := int(sel.Min) - int(int32(start))
	if n <= 0 {
		return ""
	}
	buf := make([]uint16, n+2)
	buf[0] = uint16(len(buf)) // EM_GETLINE : taille du tampon dans le premier mot
	got, _, _ := procSendMessageW.Call(h, emGetLine, line, uintptr(unsafe.Pointer(&buf[0])))
	if int(got) < n {
		n = int(got)
	}
	return string(utf16Decode(buf[:n]))
}

func utf16Decode(u []uint16) []rune { return []rune(windows.UTF16ToString(append(u, 0))) }

func (e *editor) findNext() {
	h := e.ctl[idEdFind]
	n, _, _ := procGetWindowTextLengthW.Call(h)
	if n == 0 {
		procSetFocus.Call(h)
		return
	}
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	t := e.ctl[idEdText]
	var sel charRange
	procSendMessageW.Call(t, emExGetSel, 0, uintptr(unsafe.Pointer(&sel)))
	ft := findTextEx{Range: charRange{sel.Max, -1}, Text: &buf[0]}
	r, _, _ := procSendMessageW.Call(t, emFindTextExW, frDown, uintptr(unsafe.Pointer(&ft)))
	if int32(r) < 0 { // pas trouvé après le curseur : depuis le début
		ft = findTextEx{Range: charRange{0, -1}, Text: &buf[0]}
		r, _, _ = procSendMessageW.Call(t, emFindTextExW, frDown, uintptr(unsafe.Pointer(&ft)))
	}
	if int32(r) < 0 {
		e.status("« " + windows.UTF16ToString(buf) + " » introuvable")
		return
	}
	e.status("")
	procSendMessageW.Call(t, emExSetSel, 0, uintptr(unsafe.Pointer(&ft.Found)))
	procSendMessageW.Call(t, emScrollCaret, 0, 0)
	procSetFocus.Call(t)
	e.syncGutter(false)
}

// --- messages ---------------------------------------------------------------------

func (e *editor) handle(hwnd uintptr, m uint32, wParam, lParam uintptr) (uintptr, bool) {
	switch m {
	case wmCommand:
		id, code := int(wParam&0xFFFF), int(wParam>>16&0xFFFF)
		switch {
		case id == idEdText && code == enChange:
			procSetTimer.Call(e.hwnd, edTimerCheck, 800, 0)
			procSetTimer.Call(e.hwnd, edTimerColor, 400, 0)
			e.syncGutter(false)
		case id == idEdText && (code == enUpdate || code == enVScroll):
			e.syncGutter(false)
		case id == idEdBand && code == stnClicked:
			if len(e.problems) > 0 {
				e.gotoPos(e.problems[0].Line, e.problems[0].Column)
			}
		case id == idEdFindNext:
			e.findNext()
		case id == idEdApply:
			e.apply()
		case id == idEdVersions:
			e.versions()
		case id == idEdExclude:
			e.excludeFailed()
		case id == idEdSimulate:
			e.simulate()
		case id == idEdCancel || id == 2: // IDCANCEL (Échap)
			e.close()
		}
		return 0, true
	case wmTimer:
		switch wParam {
		case edTimerCheck:
			procKillTimer.Call(e.hwnd, edTimerCheck)
			e.check()
		case edTimerColor:
			procKillTimer.Call(e.hwnd, edTimerColor)
			e.colorize()
		case edTimerGutter:
			e.syncGutter(false)
		}
		return 0, true
	case wmSize:
		e.layout()
		return 0, true
	case wmGetMinMaxInfo:
		mi := *(**minMaxInfo)(unsafe.Pointer(&lParam))
		mi.MinTrackSize = point{e.s(900), e.s(480)}
		return 0, true
	case wmInvoke:
		e.drain()
		return 0, true
	case wmClose:
		e.close()
		return 0, true
	case wmQueryEndSess:
		return 1, true
	case wmEndSession:
		if wParam != 0 { // session fermée : rien n'est écrit
			procDestroyWindow.Call(e.hwnd)
		}
		return 0, true
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0, true
	}
	return 0, false
}

func (e *editor) close() {
	if e.busy {
		e.status("Patientez : opération en cours (application ou simulation).")
		return
	}
	if e.modified() && messageBox(e.hwnd, EditTitle, "Fermer sans appliquer ? Les modifications seront perdues.", mbYesNo|mbIconWarning) != idYes {
		return
	}
	procDestroyWindow.Call(e.hwnd)
}

// invoke exécute f sur le thread de l'interface ; appelable depuis toute goroutine.
func (e *editor) invoke(f func()) {
	e.mu.Lock()
	e.queue = append(e.queue, f)
	e.mu.Unlock()
	procPostMessageW.Call(e.hwnd, wmInvoke, 0, 0)
}

func (e *editor) drain() {
	for {
		e.mu.Lock()
		if len(e.queue) == 0 {
			e.mu.Unlock()
			return
		}
		f := e.queue[0]
		e.queue = e.queue[1:]
		e.mu.Unlock()
		f()
	}
}

// uiCall exécute f sur le thread de l'interface et attend son résultat (saisies
// demandées par l'application en cours).
func uiCall[T any](e *editor, f func() T) T {
	ch := make(chan T, 1)
	e.invoke(func() { ch <- f() })
	return <-ch
}

// logWriter recopie le rapport de validate dans le panneau du bas.
type logWriter struct{ e *editor }

func (w logWriter) Write(p []byte) (int, error) {
	s := string(p)
	w.e.invoke(func() { w.e.appendLog(s) })
	return len(p), nil
}

// --- application ------------------------------------------------------------------

// apply montre les différences, puis lance l'application.
func (e *editor) apply() {
	e.check()
	if len(e.problems) > 0 {
		e.gotoPos(e.problems[0].Line, e.problems[0].Column)
		return
	}
	next := e.text()
	if !e.modified() {
		e.status("Aucune modification à appliquer.")
		return
	}
	var plan []string
	if e.opt.Plan != nil {
		plan = e.opt.Plan(e.installed, next)
	}
	summary := diffSummary(e.installed, next, plan)
	if showDiff(e.hwnd, "Appliquer cette configuration ?", summary, e.installed, next,
		[]dlgButton{{resOK, "Appliquer"}, {resBack, "Revenir à l'édition"}}) != resOK {
		return
	}
	e.run(EditRequest{Text: next, ExpectedSHA: e.baseSHA})
}

// diffSummary : en-tête de la fenêtre des différences.
func diffSummary(cur, next []byte, plan []string) string {
	a, r := confedit.Stats(confedit.Diff(string(cur), string(next)))
	s := fmt.Sprintf("%d ligne(s) ajoutée(s), %d retirée(s).", a, r)
	if len(plan) > 0 {
		s += "\r\nEnsuite : " + strings.Join(plan, " ; ") + "."
	}
	return s
}

// run applique dans une goroutine (validate peut durer) ; la fenêtre reste lisible,
// le texte en lecture seule.
func (e *editor) run(req EditRequest) {
	e.busy = true
	e.enable()
	e.setLog("")
	e.status("Vérification complète (validate) en cours…")
	req.Log = logWriter{e}
	req.AskSecret = func(prompt string) (string, error) {
		return uiCall(e, func() secretAnswer { return askSecretDialog(e.hwnd, prompt, "", false) }).result()
	}
	req.AskAWSKeys = func(name string) (string, error) {
		return uiCall(e, func() secretAnswer { return askSecretDialog(e.hwnd, name, "", true) }).result()
	}
	req.WaitStatus = func() {
		e.invoke(func() { e.status("Sauvegarde en cours : l'application attend sa fin…") })
	}
	go func() {
		summary, err := e.opt.Apply(req)
		if err == nil && e.opt.Notify != nil {
			e.opt.Notify(summary)
		}
		e.invoke(func() { e.done(req, summary, err) })
	}()
}

// done traite le résultat de l'application (thread de l'interface).
func (e *editor) done(req EditRequest, summary string, err error) {
	e.busy = false
	e.enable()
	e.status("")
	var conflict *ConflictError
	var invalid *InvalidError
	switch {
	case err == nil:
		e.applied = true
		messageBox(e.hwnd, EditTitle, summary, mbOK|mbIconInfo)
		procDestroyWindow.Call(e.hwnd)
	case errors.As(err, &invalid):
		e.problems = invalid.Problems
		e.setLog(invalid.Msg + " :\r\n" + problemsText(invalid.Problems))
		if len(invalid.Problems) > 0 {
			p := invalid.Problems[0]
			e.setBand("Refusé : " + p.String())
			e.gotoPos(p.Line, p.Column)
		}
		e.enable()
	case errors.As(err, &conflict):
		e.conflict(conflict.Current)
	case errors.Is(err, ErrApplyBusy):
		if messageBox(e.hwnd, EditTitle, "Une sauvegarde est en cours : elle lit la configuration au départ et la garde jusqu'au bout.\n\nAttendre sa fin puis appliquer ?", mbYesNo|mbIconInfo) == idYes {
			req.Wait = true
			e.run(req)
		}
	case errors.Is(err, ErrApplyValidate) && !req.Offline && onlyReachabilityFailures(e.logText()):
		if messageBox(e.hwnd, EditTitle, "La configuration est correcte, mais l'accès au bucket ou au bilan a échoué (réseau ?). Voir le détail en bas.\n\n"+
			"Appliquer quand même, sans tester l'accès au bucket ?\n(Refusé si la section profile change.)", mbYesNo|mbIconWarning) == idYes {
			req.Offline = true
			e.run(req)
		}
	case errors.Is(err, ErrApplyValidate):
		e.setBand("La vérification complète a échoué : voir le détail en bas. Rien n'a été modifié.")
		messageBox(e.hwnd, EditTitle, "La vérification complète (validate) a échoué : voir le détail en bas de la fenêtre.\n\nRien n'a été modifié.", mbOK|mbIconError)
	default:
		e.setBand("Non appliquée : " + err.Error())
		messageBox(e.hwnd, EditTitle, "Configuration non appliquée :\n\n"+err.Error(), mbOK|mbIconError)
	}
}

// conflict : la configuration installée a changé pendant l'édition.
func (e *editor) conflict(current []byte) {
	mine := e.text()
	switch showDiff(e.hwnd, "La configuration installée a changé",
		"Elle a été modifiée depuis l'ouverture de l'éditeur (install, import ou autre édition). Différences entre la version installée maintenant et la vôtre :",
		current, mine, []dlgButton{{resOK, "Remplacer par ma version"}, {resAlt, "Recharger la version installée"}, {resBack, "Revenir à l'édition"}}) {
	case resOK:
		e.installed, e.baseSHA = current, confedit.SHA256(current)
		e.check()
		e.apply()
	case resAlt:
		e.load(current)
		e.status("Version installée rechargée ; vos modifications ont été abandonnées.")
	}
}

// versions : liste des copies, ouverture de l'une d'elles dans l'éditeur.
func (e *editor) versions() {
	bs, err := confedit.Backups(e.opt.ConfigFile)
	if err != nil || len(bs) == 0 {
		messageBox(e.hwnd, EditTitle, "Aucune version précédente (config.yaml.<date>.bak).", mbOK|mbIconInfo)
		return
	}
	labels := make([]string, len(bs))
	for i, b := range bs {
		labels[i] = b.Time.Format("02/01/2006 15:04:05") + "    " + b.Path
	}
	i := pickDialog(e.hwnd, "Versions précédentes", "Copies gardées à chaque modification (20 au plus). La version ouverte remplace le texte de l'éditeur ; « Appliquer… » la remettra en place.", labels, "Ouvrir dans l'éditeur")
	if i < 0 {
		return
	}
	data, err := os.ReadFile(bs[i].Path)
	if err != nil {
		messageBox(e.hwnd, EditTitle, "Lecture impossible : "+err.Error(), mbOK|mbIconError)
		return
	}
	if e.modified() && messageBox(e.hwnd, EditTitle, "Remplacer le texte en cours par cette version ? Vos modifications seront perdues.", mbYesNo|mbIconWarning) != idYes {
		return
	}
	e.setText(string(data))
	e.check()
	e.status("Version du " + bs[i].Time.Format("02/01/2006 15:04") + " ouverte : « Appliquer… » pour la remettre en place.")
}

// --- aides (lot 2) --------------------------------------------------------------

// excludeFailed propose d'exclure un fichier en échec à la dernière sauvegarde : le
// motif est ajouté au texte (annulable par Ctrl+Z), à appliquer ensuite.
func (e *editor) excludeFailed() {
	files, when := e.opt.Failed(e.text())
	if len(files) == 0 {
		msg := "Aucun fichier en échec à la dernière sauvegarde."
		if !when.IsZero() {
			msg = "Aucun fichier en échec à la sauvegarde du " + when.Local().Format("02/01/2006 15:04") + "."
		}
		messageBox(e.hwnd, EditTitle, msg, mbOK|mbIconInfo)
		return
	}
	labels := make([]string, len(files))
	for i, f := range files {
		target := f.Pattern
		if target == "" {
			target = "(" + f.Problem + ")"
		}
		labels[i] = f.Job + "   " + f.Path + "   →   " + target
	}
	header := "Fichiers en échec ou ignorés (verrouillés, illisibles) à la dernière sauvegarde"
	if !when.IsZero() {
		header += " (" + when.Local().Format("02/01/2006 15:04") + ")"
	}
	header += ". Le motif choisi est ajouté aux exclusions de son job ; « Appliquer… » l'installera."
	i := pickDialog(e.hwnd, "Exclure un fichier en échec", header, labels, "Ajouter l'exclusion")
	if i < 0 {
		return
	}
	f := files[i]
	if f.Pattern == "" {
		messageBox(e.hwnd, EditTitle, "Pas de motif possible pour ce fichier : "+f.Problem, mbOK|mbIconWarning)
		return
	}
	res, err := confedit.AddExclude(e.text(), f.Job, f.Pattern)
	if errors.Is(err, confedit.ErrAlreadyExcluded) {
		messageBox(e.hwnd, EditTitle, "« "+f.Pattern+" » est déjà dans les exclusions de "+f.Job+".", mbOK|mbIconInfo)
		return
	}
	if err != nil {
		messageBox(e.hwnd, EditTitle, "Exclusion non ajoutée : "+err.Error()+"\n\nL'ajouter à la main dans exclude du job "+f.Job+" : - \""+f.Pattern+"\"", mbOK|mbIconWarning)
		return
	}
	if len(res.Shared) > 0 && messageBox(e.hwnd, EditTitle, "Le motif va dans la liste &"+res.Anchor+", reprise aussi par : "+strings.Join(res.Shared, ", ")+
		".\n\nCe fichier sera donc exclu de ces jobs aussi. Continuer ?", mbYesNo|mbIconWarning) != idYes {
		return
	}
	e.replaceText(string(res.Text), true)
	e.check()
	e.gotoPos(res.Line, 1)
	e.status(fmt.Sprintf("Exclusion ajoutée ligne %d (Ctrl+Z pour la retirer) ; « Appliquer… » pour l'installer.", res.Line))
}

// simulate simule un job choisi avec le texte en cours (rien n'est écrit).
func (e *editor) simulate() {
	e.check()
	if len(e.problems) > 0 {
		e.gotoPos(e.problems[0].Line, e.problems[0].Column)
		return
	}
	text := e.text()
	jobs := e.opt.Jobs(text)
	if len(jobs) == 0 {
		return
	}
	i := pickDialog(e.hwnd, "Simuler un job", "aws s3 sync --dryrun avec le texte en cours d'édition : envois et suppressions prévus, sans rien copier ni supprimer, sans toucher à l'état de l'icône. Peut durer plusieurs minutes (liste du bucket).", jobs, "Simuler")
	if i < 0 {
		return
	}
	job := jobs[i]
	e.busy = true
	e.enable()
	e.setLog("")
	e.status("Simulation de " + job + " en cours…")
	go func() {
		summary, err := e.opt.Simulate(text, job, logWriter{e})
		e.invoke(func() {
			e.busy = false
			e.enable()
			if err != nil {
				e.status("")
				messageBox(e.hwnd, EditTitle, "Simulation impossible :\n\n"+err.Error(), mbOK|mbIconWarning)
				return
			}
			e.status(summary)
		})
	}()
}

// --- boîtes modales -----------------------------------------------------------------

type dlgButton struct {
	id    int
	label string
}

// dialog : fenêtre modale simple (différences, saisie d'un secret, choix d'une version).
type dialog struct {
	hwnd     uintptr
	dpi      int32
	font     uintptr
	ctl      map[int]uintptr
	result   int
	done     bool
	onCmd    func(id, code int) bool // vrai : traité
	onClose  func(result int)        // avant destruction (lecture des champs)
	defaultB int
}

var dialogs = map[uintptr]*dialog{}

var dlgWndProc = windows.NewCallback(func(hwnd, m, wParam, lParam uintptr) uintptr {
	d := dialogs[hwnd]
	if d != nil {
		switch uint32(m) {
		case wmCommand:
			id, code := int(wParam&0xFFFF), int(wParam>>16&0xFFFF)
			if d.onCmd != nil && d.onCmd(id, code) {
				return 0
			}
			switch {
			case id == 1 && d.defaultB != 0: // IDOK (Entrée)
				d.finish(d.defaultB)
			case id == 2: // IDCANCEL (Échap)
				d.finish(resCancel)
			case id >= resOK:
				d.finish(id)
			}
			return 0
		case wmClose:
			d.finish(resCancel)
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wParam, lParam)
	return r
})

func (d *dialog) finish(r int) {
	if d.done {
		return
	}
	d.result, d.done = r, true
	if d.onClose != nil {
		d.onClose(r)
	}
}

func (d *dialog) s(v int32) int32 { return v * d.dpi / 96 }

func newDialog(owner uintptr, title string, w, h int32) (*dialog, error) {
	if err := registerClass(&dlgClassOnce, &dlgClassErr, dlgClass, dlgWndProc); err != nil {
		return nil, err
	}
	d := &dialog{dpi: systemDPI(), ctl: map[int]uintptr{}}
	const style = wsOverlapped | wsCaption | wsSysMenu
	r := rect{0, 0, d.s(w), d.s(h)}
	procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&r)), style, 0, wsExDlgModal|wsExControlPar)
	var or rect
	procGetClientRect.Call(owner, uintptr(unsafe.Pointer(&or)))
	sx, _, _ := procGetSystemMetrics.Call(0)
	sy, _, _ := procGetSystemMetrics.Call(1)
	ww, hh := r.Right-r.Left, r.Bottom-r.Top
	inst, _, _ := procGetModuleHandleW.Call(0)
	hw, _, err := procCreateWindowExW.Call(wsExDlgModal|wsExControlPar, uintptr(unsafe.Pointer(utf16(dlgClass))), uintptr(unsafe.Pointer(utf16(title))),
		style, uintptr(max((int32(sx)-ww)/2, 0)), uintptr(max((int32(sy)-hh)/2, 0)), uintptr(ww), uintptr(hh), owner, 0, inst, 0)
	if hw == 0 {
		return nil, fmt.Errorf("CreateWindowEx : %v", err)
	}
	d.hwnd = hw
	d.font = createFont(d.s(12), "Segoe UI")
	dialogs[hw] = d
	return d, nil
}

func (d *dialog) add(id int, class, text string, style, exStyle uint32, x, y, w, h int32) uintptr {
	inst, _, _ := procGetModuleHandleW.Call(0)
	hc, _, _ := procCreateWindowExW.Call(uintptr(exStyle), uintptr(unsafe.Pointer(utf16(class))), uintptr(unsafe.Pointer(utf16(text))),
		uintptr(wsChild|wsVisible|style), uintptr(d.s(x)), uintptr(d.s(y)), uintptr(d.s(w)), uintptr(d.s(h)), d.hwnd, uintptr(id), inst, 0)
	if hc != 0 && d.font != 0 {
		procSendMessageW.Call(hc, wmSetFont, d.font, 1)
	}
	d.ctl[id] = hc
	return hc
}

// buttons aligne les boutons à droite, en bas.
func (d *dialog) buttons(bs []dlgButton, width, y int32) {
	x := width - 12
	for i := len(bs) - 1; i >= 0; i-- {
		w := int32(80 + 7*len([]rune(bs[i].label)))
		x -= w
		d.add(bs[i].id, "BUTTON", bs[i].label, bsPushButton|wsTabStop, 0, x, y, w, 28)
		x -= 8
	}
	if len(bs) > 0 {
		d.defaultB = bs[0].id
	}
}

// runModal affiche la boîte, désactive son propriétaire et attend sa fermeture.
func (d *dialog) runModal(owner uintptr, focus uintptr) int {
	procEnableWindow.Call(owner, 0)
	procShowWindow.Call(d.hwnd, swShow)
	procSetForegroundWindow.Call(d.hwnd)
	if focus != 0 {
		procSetFocus.Call(focus)
	}
	var m msg
	for !d.done {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			procPostQuitMessage.Call(0)
			d.finish(resCancel)
			break
		}
		if r, _, _ := procIsDialogMessageW.Call(d.hwnd, uintptr(unsafe.Pointer(&m))); r != 0 {
			continue
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	procEnableWindow.Call(owner, 1)
	procDestroyWindow.Call(d.hwnd)
	delete(dialogs, d.hwnd)
	procSetForegroundWindow.Call(owner)
	return d.result
}

// showDiff montre les différences entre cur et next (lignes +/- colorées) et rend le
// bouton choisi.
func showDiff(owner uintptr, title, header string, cur, next []byte, bs []dlgButton) int {
	d, err := newDialog(owner, title, 860, 560)
	if err != nil {
		return resCancel
	}
	d.add(idDlgLabel, "STATIC", header, ssLeft, 0, 12, 10, 836, 52)
	h := d.add(idDlgText, "RICHEDIT50W", "", esMultiline|esReadOnly|esAutoVScroll|esAutoHScroll|wsVScroll|wsHScroll, wsExClientEdge, 12, 66, 836, 440)
	procSendMessageW.Call(h, emSetTargetDev, 0, 1)
	procSendMessageW.Call(h, emExLimitText, 0, 16<<20)
	lines := confedit.Diff(string(cur), string(next))
	var b strings.Builder
	var marks []struct {
		at, n int
		color uint32
	}
	pos := 0
	shown := 0
	for i, l := range lines {
		// Contexte : 3 lignes autour de chaque changement.
		near := false
		for k := max(i-3, 0); k <= min(i+3, len(lines)-1); k++ {
			if lines[k].Kind != confedit.Same {
				near = true
				break
			}
		}
		if !near {
			continue
		}
		no := l.NewNo
		if l.Kind == confedit.Removed {
			no = l.OldNo
		}
		row := fmt.Sprintf("%c %4d  %s", l.Kind, no, l.Text)
		if shown > 0 {
			b.WriteString("\r")
			pos++
		}
		switch l.Kind {
		case confedit.Added:
			marks = append(marks, struct {
				at, n int
				color uint32
			}{pos, utf16Len(row), 0x00207020})
		case confedit.Removed:
			marks = append(marks, struct {
				at, n int
				color uint32
			}{pos, utf16Len(row), 0x002020B0})
		}
		b.WriteString(row)
		pos += utf16Len(row)
		shown++
	}
	if shown == 0 {
		b.WriteString("(aucune différence)")
	}
	st := setTextEx{Codepage: 1200}
	procSendMessageW.Call(h, emSetTextEx, uintptr(unsafe.Pointer(&st)), uintptr(unsafe.Pointer(utf16(b.String()))))
	cf := charFormat2{Mask: cfmFace | cfmSize | cfmColor, Effects: cfeAutoColor, Height: 190}
	cf.Size = uint32(unsafe.Sizeof(cf))
	copy(cf.FaceName[:], windows.StringToUTF16("Consolas"))
	procSendMessageW.Call(h, emSetCharFormat, scfAll, uintptr(unsafe.Pointer(&cf)))
	for _, mk := range marks {
		r := charRange{int32(mk.at), int32(mk.at + mk.n)}
		procSendMessageW.Call(h, emExSetSel, 0, uintptr(unsafe.Pointer(&r)))
		c := charFormat2{Mask: cfmColor, TextColor: mk.color}
		c.Size = uint32(unsafe.Sizeof(c))
		procSendMessageW.Call(h, emSetCharFormat, scfSelection, uintptr(unsafe.Pointer(&c)))
	}
	zero := charRange{}
	procSendMessageW.Call(h, emExSetSel, 0, uintptr(unsafe.Pointer(&zero)))
	d.buttons(bs, 860, 518)
	return d.runModal(owner, d.ctl[bs[0].id])
}

// secretAnswer : réponse d'une saisie de secret.
type secretAnswer struct {
	value string
	err   error
}

func (a secretAnswer) result() (string, error) { return a.value, a.err }

// askSecretDialog demande un secret (aws : identifiant et clé secrète).
func askSecretDialog(owner uintptr, prompt, _ string, aws bool) secretAnswer {
	h := int32(170)
	if aws {
		h = 220
	}
	d, err := newDialog(owner, "Kura – secret à enregistrer", 520, h)
	if err != nil {
		return secretAnswer{err: err}
	}
	label := "Le secret « " + strings.TrimSpace(strings.TrimSuffix(prompt, ":")) + " » n'est pas encore dans le coffre de ce poste. Il y sera enregistré (jamais dans config.yaml)."
	if aws {
		label = "Les clés d'accès « " + prompt + " » ne sont pas encore dans le coffre de ce poste. Elles y seront enregistrées (jamais dans config.yaml)."
	}
	d.add(idDlgLabel, "STATIC", label, ssLeft, 0, 12, 10, 496, 48)
	y := int32(64)
	if aws {
		d.add(0, "STATIC", "Identifiant (Access Key ID) :", ssLeft, 0, 12, y+4, 190, 20)
		d.add(idDlgEdit1, "EDIT", "", esAutoHScroll|wsTabStop|wsBorder, 0, 206, y, 302, 24)
		y += 36
		d.add(0, "STATIC", "Clé secrète :", ssLeft, 0, 12, y+4, 190, 20)
		d.add(idDlgEdit2, "EDIT", "", esAutoHScroll|esPassword|wsTabStop|wsBorder, 0, 206, y, 302, 24)
	} else {
		d.add(0, "STATIC", "Valeur (non affichée) :", ssLeft, 0, 12, y+4, 190, 20)
		d.add(idDlgEdit1, "EDIT", "", esAutoHScroll|esPassword|wsTabStop|wsBorder, 0, 206, y, 302, 24)
	}
	var a secretAnswer
	read := func(id int) string {
		hc := d.ctl[id]
		n, _, _ := procGetWindowTextLengthW.Call(hc)
		buf := make([]uint16, n+1)
		procGetWindowTextW.Call(hc, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		return strings.TrimSpace(windows.UTF16ToString(buf))
	}
	d.onClose = func(r int) {
		if r != resOK {
			a.err = errors.New("saisie annulée")
			return
		}
		if aws {
			a.value = read(idDlgEdit1) + "\n" + read(idDlgEdit2)
		} else {
			a.value = read(idDlgEdit1)
		}
	}
	d.buttons([]dlgButton{{resOK, "Enregistrer"}, {resBack, "Annuler"}}, 520, h-40)
	r := d.runModal(owner, d.ctl[idDlgEdit1])
	if r != resOK && a.err == nil {
		a.err = errors.New("saisie annulée")
	}
	return a
}

// pickDialog : choix d'un élément dans une liste ; -1 si fermé.
func pickDialog(owner uintptr, title, header string, items []string, okLabel string) int {
	d, err := newDialog(owner, title, 640, 420)
	if err != nil {
		return -1
	}
	d.add(idDlgLabel, "STATIC", header, ssLeft, 0, 12, 10, 616, 40)
	list := d.add(idDlgList, "LISTBOX", "", lbsNotify|wsVScroll|wsTabStop|wsBorder, wsExClientEdge, 12, 54, 616, 310)
	for _, it := range items {
		procSendMessageW.Call(list, lbAddString, 0, uintptr(unsafe.Pointer(utf16(it))))
	}
	procSendMessageW.Call(list, lbSetCurSel, 0, 0)
	sel := -1
	d.onCmd = func(id, code int) bool {
		if id == idDlgList && code == lbnDblClk {
			d.finish(resOK)
			return true
		}
		return id == idDlgList
	}
	d.onClose = func(r int) {
		if r == resOK {
			i, _, _ := procSendMessageW.Call(list, lbGetCurSel, 0, 0)
			sel = int(int32(i))
		}
	}
	d.buttons([]dlgButton{{resOK, okLabel}, {resBack, "Fermer"}}, 640, 380)
	d.runModal(owner, list)
	return sel
}

//go:build windows

package tray

import (
	"unsafe"
)

// Bouclier UAC devant « Modifier la configuration… » : l'entrée demande l'élévation,
// comme dans les menus de Windows.

var (
	procSHGetStockIconInfo = shell32.NewProc("SHGetStockIconInfo")
	procDrawIconEx         = user32.NewProc("DrawIconEx")
	procSetMenuItemInfoW   = user32.NewProc("SetMenuItemInfoW")
	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
)

const (
	siidShield     = 77
	shgsiIcon      = 0x000000100
	shgsiSmallIcon = 0x000000001
	diNormal       = 0x0003
	miimBitmap     = 0x00000080
)

type shStockIconInfo struct {
	Size      uint32
	Icon      uintptr
	SysIndex  int32
	IconIndex int32
	Path      [260]uint16
}

type menuItemInfo struct {
	Size, Mask, Type, State, ID uint32
	SubMenu                     uintptr
	Checked, Unchecked          uintptr
	ItemData                    uintptr
	TypeData                    *uint16
	Cch                         uint32
	Item                        uintptr
}

// shieldBitmap rend le bouclier en bitmap 32 bits (à libérer par DeleteObject), ou 0.
func shieldBitmap() uintptr {
	if procSHGetStockIconInfo.Find() != nil {
		return 0
	}
	info := shStockIconInfo{}
	info.Size = uint32(unsafe.Sizeof(info))
	if r, _, _ := procSHGetStockIconInfo.Call(siidShield, shgsiIcon|shgsiSmallIcon, uintptr(unsafe.Pointer(&info))); r != 0 || info.Icon == 0 {
		return 0
	}
	defer procDestroyIcon.Call(info.Icon)
	size, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	if size == 0 || size > 256 {
		size = 16
	}
	bi := bitmapInfoHeader{Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: int32(size), Height: -int32(size), Planes: 1, BitCount: 32}
	screen, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, screen)
	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(screen, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 {
		return 0
	}
	dc, _, _ := procCreateCompatibleDC.Call(screen)
	if dc == 0 {
		procDeleteObject.Call(bmp)
		return 0
	}
	old, _, _ := procSelectObject.Call(dc, bmp)
	procDrawIconEx.Call(dc, 0, 0, info.Icon, size, size, 0, 0, diNormal)
	procSelectObject.Call(dc, old)
	procDeleteDC.Call(dc)
	return bmp
}

// setMenuBitmap pose bmp devant l'entrée id du menu.
func setMenuBitmap(menu uintptr, id int, bmp uintptr) {
	if bmp == 0 {
		return
	}
	mi := menuItemInfo{Mask: miimBitmap, Item: bmp}
	mi.Size = uint32(unsafe.Sizeof(mi))
	procSetMenuItemInfoW.Call(menu, uintptr(id), 0, uintptr(unsafe.Pointer(&mi)))
}

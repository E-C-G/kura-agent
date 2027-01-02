//go:build windows

package power

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procPowerCreateRequest = kernel32.NewProc("PowerCreateRequest")
	procPowerSetRequest    = kernel32.NewProc("PowerSetRequest")
)

const (
	powerRequestContextVersion      = 0
	powerRequestContextSimpleString = 1

	powerRequestSystemRequired    = 1
	powerRequestExecutionRequired = 3
)

// reasonContext : REASON_CONTEXT, dont l'union (Detailed) est plus grande que le texte simple.
type reasonContext struct {
	version uint32
	flags   uint32
	reason  *uint16
	_       [2]uintptr
}

// KeepAwake empêche la mise en veille automatique jusqu'à release (ou la fin du
// processus). L'écran peut s'éteindre et la session se verrouiller. Windows passe outre
// pour une veille demandée par l'utilisateur (capot fermé, bouton, menu Démarrer) et,
// en veille moderne sur batterie, cinq minutes après le délai de veille.
// La raison s'affiche dans « powercfg /requests ».
func KeepAwake(reason string) (release func(), err error) {
	text, err := windows.UTF16PtrFromString(reason)
	if err != nil {
		return func() {}, err
	}
	rc := reasonContext{version: powerRequestContextVersion, flags: powerRequestContextSimpleString, reason: text}
	r, _, e := procPowerCreateRequest.Call(uintptr(unsafe.Pointer(&rc)))
	runtime.KeepAlive(&rc)
	h := windows.Handle(r)
	if h == windows.InvalidHandle || h == 0 {
		return func() {}, fmt.Errorf("PowerCreateRequest : %w", e)
	}
	// SystemRequired : pas de veille automatique. ExecutionRequired : en veille moderne,
	// le processus n'est pas suspendu.
	for _, kind := range []uintptr{powerRequestSystemRequired, powerRequestExecutionRequired} {
		if ok, _, e := procPowerSetRequest.Call(uintptr(h), kind); ok == 0 {
			windows.CloseHandle(h)
			return func() {}, fmt.Errorf("PowerSetRequest(%d) : %w", kind, e)
		}
	}
	// Fermer l'objet lève ses demandes.
	var once sync.Once
	return func() { once.Do(func() { windows.CloseHandle(h) }) }, nil
}

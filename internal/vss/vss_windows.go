//go:build windows

package vss

// Appel direct de l'API VSS (IVssBackupComponents de vssapi.dll) par ses tables de
// méthodes COM, sans module ni outil externe, sur le modèle de l'implémentation de
// restic (internal/fs/vss_windows.go). Windows n'est publié qu'en amd64 : les GUID
// passés par valeur le sont par adresse (convention d'appel x64).

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modvssapi   = windows.NewLazySystemDLL("vssapi.dll")
	modole32    = windows.NewLazySystemDLL("ole32.dll")
	modoleaut32 = windows.NewLazySystemDLL("oleaut32.dll")

	procCoInitializeSecurity = modole32.NewProc("CoInitializeSecurity")
	procCoCreateInstance     = modole32.NewProc("CoCreateInstance")
	procSysFreeString        = modoleaut32.NewProc("SysFreeString")
)

// Noms exportés par vssapi.dll : la forme C++ (Windows 7 et suivants) puis la forme
// « Internal » des versions récentes.
var (
	createNames = []string{"?CreateVssBackupComponents@@YAJPEAPEAVIVssBackupComponents@@@Z", "CreateVssBackupComponentsInternal"}
	freeNames   = []string{"VssFreeSnapshotProperties", "VssFreeSnapshotPropertiesInternal"}
)

func findProc(names []string) (*windows.LazyProc, error) {
	if err := modvssapi.Load(); err != nil {
		return nil, fmt.Errorf("vssapi.dll : %w", err)
	}
	for _, n := range names {
		p := modvssapi.NewProc(n)
		if p.Find() == nil {
			return p, nil
		}
	}
	return nil, fmt.Errorf("vssapi.dll : fonction %s introuvable", names[len(names)-1])
}

// Contexte des clichés : sans writers, non persistant, libération automatique.
const (
	ctxBackup          = 0x0
	ctxFileShareBackup = 0x10 // VSS_VOLSNAP_ATTR_NO_WRITERS
	btCopy             = 5    // VSS_BT_COPY
	objectSnapshotSet  = 2    // VSS_OBJECT_SNAPSHOT_SET

	asyncPending   = 0x00042309
	asyncFinished  = 0x0004230A
	asyncCancelled = 0x0004230B

	rpcETooLate     = 0x80010119
	sFalse          = 0x1
	clsctxLocal     = 0x4 // CLSCTX_LOCAL_SERVER
	clsctxInproc    = 0x1
	mgmtDiffArea    = 3 // VSS_MGMT_OBJECT_DIFF_AREA
	eAccessDenied   = 0x80070005
	snapInProgress  = 0x80042316
	maxRetryOnBusy  = 5
	retryOnBusyWait = 5 * time.Second
)

// Table de IVssBackupComponents (vsbackup.h), dans l'ordre.
type backupVtbl struct {
	queryInterface, addRef, release uintptr

	getWriterComponentsCount, getWriterComponents, initializeForBackup, setBackupState,
	initializeForRestore, setRestoreState, gatherWriterMetadata, getWriterMetadataCount,
	getWriterMetadata, freeWriterMetadata, addComponent, prepareForBackup, abortBackup,
	gatherWriterStatus, getWriterStatusCount, freeWriterStatus, getWriterStatus,
	setBackupSucceeded, setBackupOptions, setSelectedForRestore, setRestoreOptions,
	setAdditionalRestores, setPreviousBackupStamp, saveAsXML, backupComplete,
	addAlternativeLocationMapping, addRestoreSubcomponent, setFileRestoreStatus,
	addNewTarget, setRangesFilePath, preRestore, postRestore, setContext,
	startSnapshotSet, addToSnapshotSet, doSnapshotSet, deleteSnapshots, importSnapshots,
	breakSnapshotSet, getSnapshotProperties, query, isVolumeSupported,
	disableWriterClasses, enableWriterClasses, disableWriterInstances, exposeSnapshot,
	revertToSnapshot, queryRevertStatus uintptr
}

type comObject struct{ vtbl unsafe.Pointer }

type backup struct{ comObject }

func (b *backup) v() *backupVtbl { return (*backupVtbl)(b.vtbl) }

// Table de IVssAsync.
type asyncVtbl struct {
	queryInterface, addRef, release uintptr
	cancel, wait, queryStatus       uintptr
}

type unknownVtbl struct{ queryInterface, addRef, release uintptr }

func release(o *comObject) {
	if o != nil && o.vtbl != nil {
		syscall.SyscallN((*unknownVtbl)(o.vtbl).release, uintptr(unsafe.Pointer(o)))
	}
}

// hresult transforme un code de retour COM en erreur lisible.
type hresult uint32

func (h hresult) Error() string {
	if msg, ok := messages[uint32(h)]; ok {
		return fmt.Sprintf("%s (0x%08X)", msg, uint32(h))
	}
	return fmt.Sprintf("code 0x%08X", uint32(h))
}

// Codes les plus fréquents, en clair (vss.h, winerror.h).
var messages = map[uint32]string{
	eAccessDenied:  "accès refusé : l'agent doit tourner en administrateur ou sous SYSTEM",
	0x80042301:     "état incorrect de VSS",
	0x80042302:     "erreur inattendue de VSS (service arrêté ?)",
	0x80042306:     "le fournisseur de clichés a refusé",
	0x80042308:     "objet introuvable",
	0x8004230C:     "volume sans clichés",
	0x8004230E:     "volume non pris en charge par le fournisseur",
	0x8004230F:     "erreur inattendue du fournisseur de clichés",
	0x80042312:     "trop de volumes dans le jeu",
	0x80042313:     "délai de vidage des écritures dépassé",
	0x80042314:     "délai de suspension des écritures dépassé",
	0x80042315:     "erreur inattendue d'un writer",
	snapInProgress: "un autre jeu de clichés est en cours de création",
	0x80042317:     "nombre maximal de clichés atteint",
	0x80042318:     "infrastructure des writers en erreur",
	0x80042319:     "un writer ne répond pas",
	0x8004231B:     "contexte de cliché non pris en charge",
	0x8004231F:     "espace des clichés insuffisant",
	0x8004232D:     "volume non local",
	0x80070422:     "service VSS désactivé",
	0x8007042D:     "le service VSS n'a pas démarré",
}

func check(what string, r uintptr) error {
	if r == 0 {
		return nil
	}
	return fmt.Errorf("%s : %w", what, hresult(uint32(r)))
}

// waitAsync attend la fin d'une opération IVssAsync et la libère.
func waitAsync(what string, a *comObject, deadline time.Time) error {
	if a == nil {
		return fmt.Errorf("%s : pas d'opération renvoyée", what)
	}
	defer release(a)
	v := (*asyncVtbl)(a.vtbl)
	self := uintptr(unsafe.Pointer(a))
	left := time.Until(deadline)
	if left <= 0 {
		syscall.SyscallN(v.cancel, self)
		return fmt.Errorf("%s : délai dépassé", what)
	}
	ms := min(left.Milliseconds()+1, math.MaxInt32)
	// Délai écoulé : Wait renvoie HRESULT_FROM_WIN32(WAIT_TIMEOUT), l'opération est
	// encore en cours et QueryStatus le dit.
	if r, _, _ := syscall.SyscallN(v.wait, self, uintptr(ms)); r != 0 && uint32(r) != 0x80070102 {
		syscall.SyscallN(v.cancel, self)
		return check(what, r)
	}
	var status int32
	r, _, _ := syscall.SyscallN(v.queryStatus, self, uintptr(unsafe.Pointer(&status)), 0)
	if err := check(what, r); err != nil {
		return err
	}
	switch uint32(status) {
	case asyncFinished, 0:
		return nil
	case asyncPending:
		syscall.SyscallN(v.cancel, self)
		return fmt.Errorf("%s : délai dépassé", what)
	case asyncCancelled:
		return fmt.Errorf("%s : annulé", what)
	default:
		return fmt.Errorf("%s : %w", what, hresult(uint32(status)))
	}
}

// snapshotProp reprend VSS_SNAPSHOT_PROP (vss.h).
type snapshotProp struct {
	snapshotID, snapshotSetID windows.GUID
	snapshotsCount            int32
	deviceObject              *uint16
	originalVolumeName        *uint16
	originatingMachine        *uint16
	serviceMachine            *uint16
	exposedName               *uint16
	exposedPath               *uint16
	providerID                windows.GUID
	attributes                int32
	creationTimestamp         int64
	status                    int32
}

var securityOnce sync.Once

// comThread fait tourner f sur un fil système réservé, COM initialisé en
// multithread. Le fil reste réservé tant que f n'est pas finie.
func comThread(f func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil {
			if e, ok := err.(syscall.Errno); !ok || uint32(e) != sFalse {
				done <- fmt.Errorf("initialisation de COM : %w", err)
				return
			}
		}
		defer windows.CoUninitialize()
		securityOnce.Do(func() {
			// Une seule fois par processus ; RPC_E_TOO_LATE si quelqu'un l'a déjà fait.
			// Niveau « confidentialité des paquets », emprunt d'identité, comme
			// l'exemple de Microsoft pour un demandeur VSS.
			procCoInitializeSecurity.Call(0, ^uintptr(0), 0, 0, 6, 3, 0, 0x20, 0)
		})
		done <- f()
	}()
	return <-done
}

// newBackup crée un IVssBackupComponents prêt pour une sauvegarde dans le contexte donné.
func newBackup(context uint32) (*backup, error) {
	create, err := findProc(createNames)
	if err != nil {
		return nil, err
	}
	var b *backup
	r, _, _ := create.Call(uintptr(unsafe.Pointer(&b)))
	if err := check("création de IVssBackupComponents", r); err != nil {
		return nil, err
	}
	if b == nil {
		return nil, errors.New("création de IVssBackupComponents : objet nul")
	}
	ok := false
	defer func() {
		if !ok {
			release(&b.comObject)
		}
	}()
	self := uintptr(unsafe.Pointer(b))
	r, _, _ = syscall.SyscallN(b.v().initializeForBackup, self, 0)
	if err := check("InitializeForBackup", r); err != nil {
		return nil, err
	}
	r, _, _ = syscall.SyscallN(b.v().setContext, self, uintptr(context))
	if err := check("SetContext", r); err != nil {
		return nil, err
	}
	// Copie (VSS_BT_COPY) : rien ne touche à l'historique de sauvegarde des applications.
	r, _, _ = syscall.SyscallN(b.v().setBackupState, self, 0, 0, btCopy, 0)
	if err := check("SetBackupState", r); err != nil {
		return nil, err
	}
	ok = true
	return b, nil
}

// System renvoie le preneur de clichés du système.
func System() Snapshotter { return systemSnapshotter{} }

type systemSnapshotter struct{}

// winSet garde l'objet VSS sur son fil jusqu'à la libération : un cliché à libération
// automatique disparaît avec le dernier IVssBackupComponents qui le tient.
type winSet struct {
	snaps   map[string]Snapshot // clé : point de montage en minuscules
	release chan chan error
	once    sync.Once
	err     error
}

func (s *winSet) Snapshot(volume string) (Snapshot, bool) {
	sn, ok := s.snaps[strings.ToLower(withSlash(volume))]
	return sn, ok
}

func (s *winSet) Release() error {
	s.once.Do(func() {
		reply := make(chan error)
		s.release <- reply
		s.err = <-reply
	})
	return s.err
}

func withSlash(v string) string {
	v = strings.ReplaceAll(v, "/", `\`)
	if !strings.HasSuffix(v, `\`) {
		v += `\`
	}
	return v
}

func (systemSnapshotter) Create(ctx context.Context, volumes []string, timeout time.Duration) (Set, error) {
	if len(volumes) == 0 {
		return nil, errors.New("aucun volume à mettre en cliché")
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	set := &winSet{snaps: map[string]Snapshot{}, release: make(chan chan error)}
	created := make(chan error, 1)
	go comThread(func() error {
		b, setID, ids, err := createSet(volumes, deadline)
		if err != nil {
			created <- err
			return err
		}
		for i, vol := range volumes {
			dev, err := snapshotDevice(b, ids[i])
			if err != nil {
				deleteSet(b, setID)
				release(&b.comObject)
				created <- err
				return err
			}
			set.snaps[strings.ToLower(withSlash(vol))] = Snapshot{Volume: withSlash(vol), Device: strings.TrimRight(dev, `\`)}
		}
		created <- nil
		reply := <-set.release
		err = deleteSet(b, setID)
		release(&b.comObject)
		reply <- err
		return err
	})
	if err := <-created; err != nil {
		return nil, err
	}
	return set, nil
}

// createSet prend le jeu : un cliché par volume, au même instant.
func createSet(volumes []string, deadline time.Time) (*backup, windows.GUID, []windows.GUID, error) {
	b, err := newBackup(ctxFileShareBackup)
	if err != nil {
		return nil, windows.GUID{}, nil, err
	}
	self := uintptr(unsafe.Pointer(b))
	var setID windows.GUID
	fail := func(err error) (*backup, windows.GUID, []windows.GUID, error) {
		syscall.SyscallN(b.v().abortBackup, self)
		release(&b.comObject)
		return nil, setID, nil, err
	}
	for attempt := 0; ; attempt++ {
		r, _, _ := syscall.SyscallN(b.v().startSnapshotSet, self, uintptr(unsafe.Pointer(&setID)))
		if uint32(r) == snapInProgress && attempt < maxRetryOnBusy && time.Now().Add(retryOnBusyWait).Before(deadline) {
			time.Sleep(retryOnBusyWait) // un autre logiciel prend un cliché : on patiente
			continue
		}
		if err := check("StartSnapshotSet", r); err != nil {
			return fail(err)
		}
		break
	}
	ids := make([]windows.GUID, len(volumes))
	var nullProvider windows.GUID
	for i, vol := range volumes {
		name, err := windows.UTF16PtrFromString(withSlash(vol))
		if err != nil {
			return fail(err)
		}
		r, _, _ := syscall.SyscallN(b.v().addToSnapshotSet, self, uintptr(unsafe.Pointer(name)),
			uintptr(unsafe.Pointer(&nullProvider)), uintptr(unsafe.Pointer(&ids[i])))
		if err := check("volume "+withSlash(vol), r); err != nil {
			return fail(err)
		}
	}
	// Sans writers, ni GatherWriterMetadata ni PrepareForBackup (VSS_E_BAD_STATE) :
	// le jeu se crée directement.
	var async *comObject
	r, _, _ := syscall.SyscallN(b.v().doSnapshotSet, self, uintptr(unsafe.Pointer(&async)))
	if err := check("DoSnapshotSet", r); err != nil {
		return fail(err)
	}
	if err := waitAsync("création du cliché", async, deadline); err != nil {
		return fail(err)
	}
	return b, setID, ids, nil
}

func snapshotDevice(b *backup, id windows.GUID) (string, error) {
	var prop snapshotProp
	r, _, _ := syscall.SyscallN(b.v().getSnapshotProperties, uintptr(unsafe.Pointer(b)),
		uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&prop)))
	if err := check("GetSnapshotProperties", r); err != nil {
		return "", err
	}
	dev := windows.UTF16PtrToString(prop.deviceObject)
	if free, err := findProc(freeNames); err == nil {
		free.Call(uintptr(unsafe.Pointer(&prop)))
	}
	if dev == "" {
		return "", errors.New("cliché sans chemin d'accès")
	}
	return dev, nil
}

// deleteSet supprime le jeu sans attendre la fin du processus (la libération
// automatique reste le secours).
func deleteSet(b *backup, setID windows.GUID) error {
	var deleted int32
	var notDeleted windows.GUID
	r, _, _ := syscall.SyscallN(b.v().deleteSnapshots, uintptr(unsafe.Pointer(b)),
		uintptr(unsafe.Pointer(&setID)), objectSnapshotSet, 1,
		uintptr(unsafe.Pointer(&deleted)), uintptr(unsafe.Pointer(&notDeleted)))
	return check("suppression du cliché", r)
}

// VolumeOf renvoie le volume qui porte path : point de montage (GetVolumePathName),
// système de fichiers, partage réseau.
func VolumeOf(path string) (Volume, error) {
	p := strings.ReplaceAll(path, "/", `\`)
	if strings.HasPrefix(p, `\\`) && !strings.HasPrefix(p, `\\?\`) {
		return Volume{Mount: p, Remote: true}, nil
	}
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return Volume{}, err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(in, &buf[0], uint32(len(buf))); err != nil {
		return Volume{}, fmt.Errorf("volume de %s : %w", path, err)
	}
	v := Volume{Mount: withSlash(windows.UTF16ToString(buf))}
	root, _ := windows.UTF16PtrFromString(v.Mount)
	if windows.GetDriveType(root) == windows.DRIVE_REMOTE {
		v.Remote = true
		return v, nil
	}
	fs := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumeInformation(root, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))); err == nil {
		v.FileSystem = windows.UTF16ToString(fs)
	}
	return v, nil
}

var writerStates = []string{"inconnu", "stable", "attente du gel", "attente du dégel",
	"attente de l'après-cliché", "attente de la fin de sauvegarde", "échec à l'identification",
	"échec à la préparation", "échec à la préparation du cliché", "échec au gel", "échec au dégel",
	"échec après le cliché", "échec à la fin de sauvegarde", "échec avant restauration",
	"échec après restauration", "échec à l'arrêt de la sauvegarde"}

// Writers liste les writers du système et leur état. Les clichés de l'agent n'en
// appellent aucun : la liste sert au diagnostic.
func Writers(timeout time.Duration) ([]Writer, error) {
	var out []Writer
	err := comThread(func() error {
		b, err := newBackup(ctxBackup)
		if err != nil {
			return err
		}
		defer release(&b.comObject)
		self := uintptr(unsafe.Pointer(b))
		deadline := time.Now().Add(timeout)
		var async *comObject
		r, _, _ := syscall.SyscallN(b.v().gatherWriterMetadata, self, uintptr(unsafe.Pointer(&async)))
		if err := check("GatherWriterMetadata", r); err != nil {
			return err
		}
		if err := waitAsync("GatherWriterMetadata", async, deadline); err != nil {
			return err
		}
		syscall.SyscallN(b.v().freeWriterMetadata, self)
		async = nil
		r, _, _ = syscall.SyscallN(b.v().gatherWriterStatus, self, uintptr(unsafe.Pointer(&async)))
		if err := check("GatherWriterStatus", r); err != nil {
			return err
		}
		if err := waitAsync("GatherWriterStatus", async, deadline); err != nil {
			return err
		}
		defer syscall.SyscallN(b.v().freeWriterStatus, self)
		var n uint32
		r, _, _ = syscall.SyscallN(b.v().getWriterStatusCount, self, uintptr(unsafe.Pointer(&n)))
		if err := check("GetWriterStatusCount", r); err != nil {
			return err
		}
		for i := uint32(0); i < n; i++ {
			var inst, id windows.GUID
			var name *uint16
			var state, failure uint32
			r, _, _ = syscall.SyscallN(b.v().getWriterStatus, self, uintptr(i), uintptr(unsafe.Pointer(&inst)),
				uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&name)), uintptr(unsafe.Pointer(&state)),
				uintptr(unsafe.Pointer(&failure)))
			if err := check("GetWriterStatus", r); err != nil {
				return err
			}
			w := Writer{Name: windows.UTF16PtrToString(name), State: fmt.Sprintf("état %d", state)}
			if int(state) < len(writerStates) {
				w.State = writerStates[state]
			}
			if failure != 0 {
				w.Failure = hresult(failure).Error()
			}
			if name != nil {
				procSysFreeString.Call(uintptr(unsafe.Pointer(name)))
			}
			out = append(out, w)
		}
		return nil
	})
	return out, err
}

var (
	clsidSnapshotMgmt   = windows.GUID{Data1: 0x0b5a2c52, Data2: 0x3eb9, Data3: 0x470a, Data4: [8]byte{0x96, 0xe2, 0x6c, 0x6d, 0x45, 0x70, 0xe4, 0x0f}}
	iidSnapshotMgmt     = windows.GUID{Data1: 0xfa7df749, Data2: 0x66e7, Data3: 0x4986, Data4: [8]byte{0xa2, 0x7f, 0xe2, 0xf0, 0x4a, 0xe5, 0x37, 0x72}}
	iidDiffSoftwareMgmt = windows.GUID{Data1: 0x214a0f28, Data2: 0xb737, Data3: 0x4026, Data4: [8]byte{0xb8, 0x47, 0x4f, 0x9e, 0x37, 0xd7, 0x95, 0x29}}
	providerSoftware    = windows.GUID{Data1: 0xb5946137, Data2: 0x7b9f, Data3: 0x4925, Data4: [8]byte{0xaf, 0x80, 0x51, 0xab, 0xd6, 0x0b, 0x20, 0xd5}}
)

type snapshotMgmtVtbl struct {
	queryInterface, addRef, release                                                     uintptr
	getProviderMgmtInterface, queryVolumesSupportedForSnapshots, querySnapshotsByVolume uintptr
}

type diffMgmtVtbl struct {
	queryInterface, addRef, release uintptr
	addDiffArea, changeDiffAreaMaximumSize, queryVolumesSupportedForDiffAreas,
	queryDiffAreasForVolume, queryDiffAreasOnVolume, queryDiffAreasForSnapshot uintptr
}

type enumVtbl struct {
	queryInterface, addRef, release uintptr
	next, skip, reset, clone        uintptr
}

// mgmtObjectProp reprend VSS_MGMT_OBJECT_PROP avec l'union lue comme VSS_DIFF_AREA_PROP.
type mgmtObjectProp struct {
	typ           int32
	_             int32
	volumeName    *uint16
	diffAreaName  *uint16
	maximumSpace  int64
	allocatedSpac int64
	usedSpace     int64
}

// ShadowStorage lit l'espace réservé aux clichés du volume (point de montage).
func ShadowStorage(volume string) (Storage, error) {
	var st Storage
	err := comThread(func() error {
		var mgmt *comObject
		r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidSnapshotMgmt)), 0,
			clsctxLocal|clsctxInproc, uintptr(unsafe.Pointer(&iidSnapshotMgmt)), uintptr(unsafe.Pointer(&mgmt)))
		if err := check("VssSnapshotMgmt", r); err != nil {
			return err
		}
		defer release(mgmt)
		var diff *comObject
		r, _, _ = syscall.SyscallN((*snapshotMgmtVtbl)(mgmt.vtbl).getProviderMgmtInterface, uintptr(unsafe.Pointer(mgmt)),
			uintptr(unsafe.Pointer(&providerSoftware)), uintptr(unsafe.Pointer(&iidDiffSoftwareMgmt)), uintptr(unsafe.Pointer(&diff)))
		if err := check("GetProviderMgmtInterface", r); err != nil {
			return err
		}
		defer release(diff)
		name, err := windows.UTF16PtrFromString(withSlash(volume))
		if err != nil {
			return err
		}
		var enum *comObject
		r, _, _ = syscall.SyscallN((*diffMgmtVtbl)(diff.vtbl).queryDiffAreasForVolume, uintptr(unsafe.Pointer(diff)),
			uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&enum)))
		if uint32(r) == sFalse {
			return nil // aucune zone de clichés pour ce volume (créée au premier cliché)
		}
		if err := check("QueryDiffAreasForVolume", r); err != nil {
			return err
		}
		if enum == nil {
			return nil
		}
		defer release(enum)
		for {
			var p mgmtObjectProp
			var fetched uint32
			r, _, _ = syscall.SyscallN((*enumVtbl)(enum.vtbl).next, uintptr(unsafe.Pointer(enum)), 1,
				uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&fetched)))
			if r != 0 && uint32(r) != sFalse {
				return check("lecture de l'espace des clichés", r)
			}
			if fetched == 0 {
				return nil
			}
			if p.typ == mgmtDiffArea {
				st.Configured = true
				st.Max, st.Used = p.maximumSpace, p.usedSpace
			}
			windows.CoTaskMemFree(unsafe.Pointer(p.volumeName))
			windows.CoTaskMemFree(unsafe.Pointer(p.diffAreaName))
			if st.Configured {
				return nil
			}
		}
	})
	return st, err
}

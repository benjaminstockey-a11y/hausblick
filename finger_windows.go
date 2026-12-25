package main

// Fingerabdruck über Windows Hello (UserConsentVerifier). Windows zeigt das Fenster selbst an und meldet nur
// „bestätigt“ oder „abgelehnt“; der Fingerabdruck verlässt Windows nie.

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	combase       = syscall.NewLazyDLL("combase.dll")
	pRoInit       = combase.NewProc("RoInitialize")
	pRoUninit     = combase.NewProc("RoUninitialize")
	pRoFactory    = combase.NewProc("RoGetActivationFactory")
	pStrNeu       = combase.NewProc("WindowsCreateString")
	pStrWeg       = combase.NewProc("WindowsDeleteString")
	winbio        = syscall.NewLazyDLL("winbio.dll")
	pBioEnum      = winbio.NewProc("WinBioEnumBiometricUnits")
	pBioFree      = winbio.NewProc("WinBioFree")
	pCreateWindow = user32.NewProc("CreateWindowExW")
	pDestroy      = user32.NewProc("DestroyWindow")
	pForeground   = user32.NewProc("SetForegroundWindow")
	pGetFore      = user32.NewProc("GetForegroundWindow")
	pWinThread    = user32.NewProc("GetWindowThreadProcessId")
	pAttach       = user32.NewProc("AttachThreadInput")
	pPeek         = user32.NewProc("PeekMessageW")
	pDispatch     = user32.NewProc("DispatchMessageW")
	pMetrics      = user32.NewProc("GetSystemMetrics")
	pThreadID     = syscall.NewLazyDLL("kernel32.dll").NewProc("GetCurrentThreadId")
)

var (
	iidStatics   = syscall.GUID{Data1: 0xAF4F3F91, Data2: 0x564C, Data3: 0x4DDC, Data4: [8]byte{0xB8, 0xB5, 0x97, 0x34, 0x47, 0x62, 0x7C, 0x65}}
	iidInterop   = syscall.GUID{Data1: 0x39E050C3, Data2: 0x4E74, Data3: 0x441A, Data4: [8]byte{0x8D, 0xC0, 0xB8, 0x11, 0x04, 0xDF, 0x94, 0x9C}}
	iidErgebnis  = syscall.GUID{Data1: 0xFD596FFD, Data2: 0x2318, Data3: 0x558F, Data4: [8]byte{0x9D, 0xBE, 0xD2, 0x1D, 0xF4, 0x37, 0x64, 0xA5}}
	iidAsyncInfo = syscall.GUID{Data1: 0x00000036, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// comObj ist ein Zeiger auf ein COM-Objekt; ruf ruft die n-te Methode seiner Tabelle auf.
type comObj struct{ tab *[16]uintptr }

// uintptrescapes hält die übergebenen Zeiger während des Aufrufs an fester Stelle im Speicher.
//
//go:uintptrescapes
func (o *comObj) ruf(n int, args ...uintptr) uint32 {
	r, _, _ := syscall.SyscallN(o.tab[n], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return uint32(r)
}
func (o *comObj) weg() {
	if o != nil {
		o.ruf(2)
	}
}

func hr(wo string, r uint32) error {
	if int32(r) < 0 {
		return fmt.Errorf("%s: 0x%08X", wo, r)
	}
	return nil
}

type hstring uintptr

func neuString(s string) (hstring, error) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var h hstring
	r, _, _ := pStrNeu.Call(uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&h)))
	return h, hr("WindowsCreateString", uint32(r))
}
func (h hstring) weg() { pStrWeg.Call(uintptr(h)) }

func fabrik(iid *syscall.GUID) (*comObj, error) {
	h, err := neuString("Windows.Security.Credentials.UI.UserConsentVerifier")
	if err != nil {
		return nil, err
	}
	defer h.weg()
	var o *comObj
	r, _, _ := pRoFactory.Call(uintptr(h), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&o)))
	if err := hr("RoGetActivationFactory", uint32(r)); err != nil {
		return nil, err
	}
	if o == nil {
		return nil, errors.New("keine Schnittstelle erhalten")
	}
	return o, nil
}

// aufFaden führt f auf einem eigenen, vorbereiteten Betriebssystem-Faden aus.
func aufFaden(f func() (int32, error)) (erg int32, err error) {
	erg = -1
	fertig := make(chan struct{})
	go func() {
		defer close(fertig)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err = combase.Load(); err != nil {
			return
		}
		if r, _, _ := pRoInit.Call(1); int32(r) >= 0 {
			defer pRoUninit.Call()
		}
		erg, err = f()
	}()
	<-fertig
	return
}

type winMsg struct {
	hwnd           uintptr
	message        uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	extra          uint32
}

// warteAsync wartet auf das Ergebnis und hält dabei das eigene Fenster bedienbar.
// Ohne eindeutiges Ergebnis kommt immer ein Fehler, nie „bestätigt“.
func warteAsync(ctx context.Context, op *comObj) (int32, error) {
	defer op.weg()
	var info *comObj
	if err := hr("IAsyncInfo", op.ruf(0, uintptr(unsafe.Pointer(&iidAsyncInfo)), uintptr(unsafe.Pointer(&info)))); err != nil || info == nil {
		return -1, errors.Join(errors.New("kein Status"), err)
	}
	defer info.weg()
	abgebrochen := false
	var seit time.Time
	for {
		var m winMsg
		for {
			if r, _, _ := pPeek.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1); r == 0 {
				break
			}
			pDispatch.Call(uintptr(unsafe.Pointer(&m)))
		}
		status := int32(-1)
		if err := hr("Status", info.ruf(7, uintptr(unsafe.Pointer(&status)))); err != nil {
			return -1, err
		}
		switch status {
		case 0:
		case 1:
			erg := int32(-1)
			if err := hr("GetResults", op.ruf(8, uintptr(unsafe.Pointer(&erg)))); err != nil {
				return -1, err
			}
			if abgebrochen { // Fenster war schon zu: auch ein spätes „bestätigt“ gilt nicht mehr
				return -1, context.Canceled
			}
			return erg, nil
		case 2:
			return -1, context.Canceled
		default:
			return -1, errors.New("Windows meldet einen Fehler bei der Prüfung")
		}
		if ctx.Err() != nil && !abgebrochen {
			abgebrochen, seit = true, time.Now()
			info.ruf(9)
		}
		if abgebrochen && time.Since(seit) > 5*time.Second {
			return -1, context.Canceled
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func bioGeraete(art uintptr) bool {
	if winbio.Load() != nil {
		return false
	}
	var liste, n uintptr
	r, _, _ := pBioEnum.Call(art, uintptr(unsafe.Pointer(&liste)), uintptr(unsafe.Pointer(&n)))
	if liste != 0 {
		pBioFree.Call(liste)
	}
	return int32(r) >= 0 && n > 0
}

func helloStand() FingerInfo {
	i := FingerInfo{Leser: bioGeraete(0x8), Gesicht: bioGeraete(0x2)}
	erg, err := aufFaden(func() (int32, error) {
		f, err := fabrik(&iidStatics)
		if err != nil {
			return -1, err
		}
		defer f.weg()
		var op *comObj
		if err := hr("CheckAvailabilityAsync", f.ruf(6, uintptr(unsafe.Pointer(&op)))); err != nil || op == nil {
			return -1, errors.Join(errors.New("keine Antwort"), err)
		}
		ctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		return warteAsync(ctx, op)
	})
	if err != nil {
		logf("Windows Hello nicht abfragbar: %v", err)
		i.Grund = "Windows Hello antwortet nicht."
		return i
	}
	switch erg {
	case 0:
		if i.Leser {
			i.Bereit = true
		} else {
			i.Grund = "Dieser Laptop hat keinen Fingerabdruckleser, oder Windows erkennt ihn nicht."
		}
	case 2:
		i.Grund = "In Windows ist noch kein Finger eingerichtet. Das geht in den Windows-Einstellungen unter Konten, Anmeldeoptionen."
	case 3:
		i.Grund = "Windows Hello ist auf diesem Laptop durch eine Richtlinie gesperrt."
	default:
		i.Grund = "Windows findet keinen Fingerabdruckleser."
	}
	return i
}

// besitzer legt ein winziges eigenes Fenster an, dem Windows die Abfrage zuordnet, und holt es nach vorn.
func besitzer() uintptr {
	kl, _ := syscall.UTF16PtrFromString("Static")
	ti, _ := syscall.UTF16PtrFromString(DisplayName + " Entriegeln")
	w, _, _ := pMetrics.Call(0)
	h, _, _ := pMetrics.Call(1)
	fenster, _, _ := pCreateWindow.Call(0x8|0x80, uintptr(unsafe.Pointer(kl)), uintptr(unsafe.Pointer(ti)), 0x80000000|0x10000000, w/2, h/2, 1, 1, 0, 0, 0, 0)
	if fenster == 0 {
		return 0
	}
	vorn, _, _ := pGetFore.Call()
	ich, _, _ := pThreadID.Call()
	anderer, _, _ := pWinThread.Call(vorn, 0)
	if anderer != 0 && anderer != ich {
		pAttach.Call(ich, anderer, 1)
		defer pAttach.Call(ich, anderer, 0)
	}
	pForeground.Call(fenster)
	return fenster
}

func helloPruefen(ctx context.Context, text string) error {
	erg, err := aufFaden(func() (int32, error) {
		h, err := neuString(text)
		if err != nil {
			return -1, err
		}
		defer h.weg()
		fenster := besitzer()
		if fenster != 0 {
			defer pDestroy.Call(fenster)
			if f, err := fabrik(&iidInterop); err == nil {
				defer f.weg()
				var op *comObj
				err := hr("RequestVerificationForWindowAsync", f.ruf(6, fenster, uintptr(h), uintptr(unsafe.Pointer(&iidErgebnis)), uintptr(unsafe.Pointer(&op))))
				if err == nil && op != nil {
					return warteAsync(ctx, op)
				}
				logf("Windows Hello mit Fenster: %v", err)
			}
		}
		// Windows 10 und einzelne Windows-11-Ausgaben kennen den Weg mit Fenster nicht.
		f, err := fabrik(&iidStatics)
		if err != nil {
			return -1, err
		}
		defer f.weg()
		var op *comObj
		if err := hr("RequestVerificationAsync", f.ruf(7, uintptr(h), uintptr(unsafe.Pointer(&op)))); err != nil || op == nil {
			return -1, errors.Join(errors.New("keine Antwort"), err)
		}
		return warteAsync(ctx, op)
	})
	if errors.Is(err, context.Canceled) {
		return errFingerAbbruch
	}
	if err != nil {
		logf("Windows Hello: %v", err)
		return errors.New("Die Fingerabfrage von Windows hat nicht geklappt. Nimm die PIN.")
	}
	logf("Windows Hello: Ergebnis %d", erg)
	switch erg {
	case 0:
		return nil
	case 5:
		return errors.New("Der Finger wurde zu oft nicht erkannt. Nimm die PIN.")
	case 6:
		return errFingerAbbruch
	case 4:
		return errors.New("Der Fingerabdruckleser ist gerade belegt. Nimm die PIN.")
	}
	return errors.New("Windows konnte den Finger nicht prüfen. Nimm die PIN.")
}

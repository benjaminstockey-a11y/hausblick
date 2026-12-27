package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32      = syscall.NewLazyDLL("user32.dll")
	pMessageBox = user32.NewProc("MessageBoxW")
)

const (
	mbOK           = 0x0
	mbYesNo        = 0x4
	mbIconError    = 0x10
	mbIconQuestion = 0x20
	mbIconInfo     = 0x40
	mbTopmost      = 0x40000
	idYes          = 6
)

func msgBox(text string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(DisplayName)
	r, _, _ := pMessageBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags|mbTopmost)
	return int(r)
}
func info(text string)     { msgBox(text, mbOK|mbIconInfo) }
func fail(text string)     { msgBox(text, mbOK|mbIconError) }
func ask(text string) bool { return msgBox(text, mbYesNo|mbIconQuestion) == idYes }

const createNoWindow = 0x08000000
const detachedProcess = 0x00000008
const newProcessGroup = 0x00000200

// hidden startet ein Hilfsprogramm ohne sichtbares Konsolenfenster.
func hidden(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd
}

// detached startet ein Programm, das unabhängig von diesem Prozess weiterläuft.
func detached(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: detachedProcess | newProcessGroup}
	return cmd.Start()
}

func powershell(script string, env ...string) error {
	cmd := hidden("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.Env = append(os.Environ(), env...)
	return cmd.Run()
}

func startMenuLink() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`, DisplayName+".lnk")
}

// createShortcuts legt Startmenü- und Desktop-Verknüpfung an (Desktop-Pfad über Windows ermittelt,
// damit auch ein auf OneDrive umgeleiteter Desktop funktioniert).
func createShortcuts(withDesktop bool) error {
	desk := "0"
	if withDesktop {
		desk = "1"
	}
	script := `$w = New-Object -ComObject WScript.Shell
$paths = @($env:PU_START)
if ($env:PU_DESK -eq '1') { $paths += (Join-Path ([Environment]::GetFolderPath('Desktop')) ($env:PU_NAME + '.lnk')) }
foreach ($p in $paths) {
  $s = $w.CreateShortcut($p)
  $s.TargetPath = $env:PU_TARGET
  $s.WorkingDirectory = $env:PU_DIR
  $s.IconLocation = $env:PU_ICON
  $s.Description = 'Kameras ansehen und Haustür bedienen'
  $s.Save()
}`
	return powershell(script,
		"PU_START="+startMenuLink(),
		"PU_DESK="+desk,
		"PU_NAME="+DisplayName,
		"PU_TARGET="+installedExe(),
		"PU_DIR="+installDir(),
		"PU_ICON="+iconPath(),
	)
}

func iconPath() string { return filepath.Join(installDir(), "app.ico") }

func removeShortcuts() {
	_ = os.Remove(startMenuLink())
	_ = powershell(`$p = Join-Path ([Environment]::GetFolderPath('Desktop')) ($env:PU_NAME + '.lnk'); if (Test-Path $p) { Remove-Item $p -Force }`, "PU_NAME="+DisplayName)
}

const uninstallKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\` + AppID

func regSet(name, typ, value string) {
	_ = hidden("reg.exe", "add", uninstallKey, "/v", name, "/t", typ, "/d", value, "/f").Run()
}

// registerUninstall trägt das Programm unter „Apps & Features“ ein.
func registerUninstall() {
	exe := installedExe()
	regSet("DisplayName", "REG_SZ", DisplayName)
	regSet("DisplayVersion", "REG_SZ", Version)
	regSet("Publisher", "REG_SZ", DisplayName)
	regSet("DisplayIcon", "REG_SZ", iconPath())
	regSet("InstallLocation", "REG_SZ", installDir())
	regSet("UninstallString", "REG_SZ", `"`+exe+`" --uninstall`)
	regSet("NoModify", "REG_DWORD", "1")
	regSet("NoRepair", "REG_DWORD", "1")
}

func unregisterUninstall() {
	_ = hidden("reg.exe", "delete", uninstallKey, "/f").Run()
}

// findBrowser sucht Edge (auf jedem Windows 10/11 vorhanden), sonst Chrome.
func findBrowser() string {
	pf, pf86, lad := os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")
	for _, p := range []string{
		filepath.Join(pf86, `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(pf, `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(lad, `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(pf, `Google\Chrome\Application\chrome.exe`),
		filepath.Join(pf86, `Google\Chrome\Application\chrome.exe`),
		filepath.Join(lad, `Google\Chrome\Application\chrome.exe`),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// openWindow öffnet die Oberfläche als eigenes App-Fenster ohne Adressleiste.
func openWindow(url string) {
	if b := findBrowser(); b != "" {
		profile := filepath.Join(os.Getenv("LOCALAPPDATA"), AppName, "Fenster")
		_ = os.MkdirAll(profile, 0o755)
		cmd := exec.Command(b,
			"--app="+url,
			"--user-data-dir="+profile,
			"--window-size=1320,860",
			"--no-first-run", "--no-default-browser-check",
			"--disable-features=Translate",
			"--autoplay-policy=no-user-gesture-required", // Ansagen auch, wenn sich das Fenster von selbst öffnet
			// Titelleiste in der Farbe der Oberfläche (--grund in stil.css) statt im Grau von Edge
			"--install-autogenerated-theme=10,20,25",
		)
		if cmd.Start() == nil {
			go cmd.Wait()
			fensterLauf.Add(1)
			go func() { defer fensterLauf.Done(); rahmenWeg() }()
			return
		}
	}
	// Notlösung: Standardbrowser
	_ = hidden("rundll32.exe", "url.dll,FileProtocolHandler", url).Start()
}

const needSetup = true

func installDir() string   { return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", AppName) }
func installedExe() string { return filepath.Join(installDir(), ExeName) }
func dataDir() string {
	d := filepath.Join(os.Getenv("APPDATA"), AppName)
	_ = os.MkdirAll(d, 0o700)
	return d
}

// Zugangsdaten werden mit der Windows-Datenschutzfunktion (DPAPI) verschlüsselt: Nur dieses
// Windows-Konto auf diesem Rechner kann sie wieder lesen.
type dataBlob struct {
	n uint32
	p *byte
}

var (
	crypt32    = syscall.NewLazyDLL("crypt32.dll")
	pProtect   = crypt32.NewProc("CryptProtectData")
	pUnprotect = crypt32.NewProc("CryptUnprotectData")
	pLocalFree = syscall.NewLazyDLL("kernel32.dll").NewProc("LocalFree")
)

func dpapi(proc *syscall.LazyProc, in []byte) ([]byte, error) {
	if len(in) == 0 {
		return nil, syscall.EINVAL
	}
	src := dataBlob{uint32(len(in)), &in[0]}
	var dst dataBlob
	r, _, err := proc.Call(uintptr(unsafe.Pointer(&src)), 0, 0, 0, 0, 1, uintptr(unsafe.Pointer(&dst)))
	if r == 0 {
		return nil, err
	}
	defer pLocalFree.Call(uintptr(unsafe.Pointer(dst.p)))
	return append([]byte(nil), unsafe.Slice(dst.p, dst.n)...), nil
}
func protect(b []byte) ([]byte, error)   { return dpapi(pProtect, b) }
func unprotect(b []byte) ([]byte, error) { return dpapi(pUnprotect, b) }

const runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

// autostart trägt HausBlick für dieses Windows-Konto in den Autostart ein oder aus.
func autostart(an bool) error {
	if an {
		return hidden("reg.exe", "add", runKey, "/v", AppID, "/t", "REG_SZ", "/d", `"`+installedExe()+`" --hintergrund`, "/f").Run()
	}
	if hidden("reg.exe", "query", runKey, "/v", AppID).Run() != nil {
		return nil // war nicht eingetragen
	}
	return hidden("reg.exe", "delete", runKey, "/v", AppID, "/f").Run()
}

var (
	pFindWindow   = user32.NewProc("FindWindowW")
	pIsIconic     = user32.NewProc("IsIconic")
	pShowWindow   = user32.NewProc("ShowWindow")
	pSetWindowPos = user32.NewProc("SetWindowPos")
	pDwmSet       = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
)

// fenster sucht das HausBlick-Fenster, 0 = keins offen.
func fenster() uintptr {
	klasse, _ := syscall.UTF16PtrFromString("Chrome_WidgetWin_1")
	titel, _ := syscall.UTF16PtrFromString(DisplayName)
	h, _, _ := pFindWindow.Call(uintptr(unsafe.Pointer(klasse)), uintptr(unsafe.Pointer(titel)))
	return h
}

var fensterLauf sync.WaitGroup

// fensterAbwarten: vor dem Beenden nötig, wenn das Programm nur kurz ein Fenster geöffnet hat.
func fensterAbwarten() { fensterLauf.Wait() }

// rahmenWeg schaltet die graue Linie um das Fenster ab (ab Windows 11, ältere lassen es einfach).
func rahmenWeg() {
	if pDwmSet.Find() != nil {
		return
	}
	for i := 0; i < 40; i++ {
		time.Sleep(250 * time.Millisecond)
		if h := fenster(); h != 0 {
			ohne := uint32(0xFFFFFFFE) // DWMWA_COLOR_NONE
			pDwmSet.Call(h, 34, uintptr(unsafe.Pointer(&ohne)), 4)
			return
		}
	}
}

// fensterZeigen holt das HausBlick-Fenster nach vorn, ohne ihm die Tastatur zu geben –
// wer gerade woanders tippt, tippt dort weiter.
func fensterZeigen() {
	h := fenster()
	if h == 0 {
		return
	}
	if r, _, _ := pIsIconic.Call(h); r != 0 {
		pShowWindow.Call(h, 4) // SW_SHOWNOACTIVATE
	}
	const flags = 0x1 | 0x2 | 0x10                        // Größe, Position und Eingabefokus unverändert
	pSetWindowPos.Call(h, ^uintptr(0), 0, 0, 0, 0, flags) // HWND_TOPMOST
	pSetWindowPos.Call(h, ^uintptr(1), 0, 0, 0, 0, flags) // HWND_NOTOPMOST
}

// browserOeffnen öffnet eine Adresse im Standardbrowser.
func browserOeffnen(u string) error {
	if hidden("rundll32.exe", "url.dll,FileProtocolHandler", u).Start() != nil {
		return errors.New("Der Browser ließ sich nicht öffnen.")
	}
	return nil
}

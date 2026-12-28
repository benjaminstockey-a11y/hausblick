package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// Geheim: Anmeldungen und PIN-Prüfwert, liegen verschlüsselt in zugang.dat.
type Geheim struct {
	Blink      *BlinkTokens `json:"blink,omitempty"`
	HardwareID string       `json:"hardwareId,omitempty"`
	Push       *PushDaten   `json:"push,omitempty"`
	Fritz      *FritzZugang `json:"fritz,omitempty"`
	Ansage     *Ansage      `json:"ansage,omitempty"`
	SBToken    string       `json:"sbToken,omitempty"`
	SBSecret   string       `json:"sbSecret,omitempty"`
	Finger     bool         `json:"finger,omitempty"`
	PinSalt    []byte       `json:"pinSalt,omitempty"`
	PinHash    []byte       `json:"pinHash,omitempty"`
	PinFehler  int          `json:"pinFehler,omitempty"`
	PinSperre  int64        `json:"pinSperre,omitempty"`
}

type Store struct {
	mu sync.Mutex
	g  Geheim
}

func secretPath() string { return filepath.Join(dataDir(), "zugang.dat") }

func loadStore() *Store {
	s := &Store{}
	b, err := os.ReadFile(secretPath())
	if err != nil {
		return s
	}
	if b, err = unprotect(b); err == nil {
		err = json.Unmarshal(b, &s.g)
	}
	if err != nil {
		logf("Zugangsdaten nicht lesbar, bitte neu anmelden: %v", err)
		s.g = Geheim{}
	}
	return s
}

func (s *Store) get() Geheim { s.mu.Lock(); defer s.mu.Unlock(); return s.g }

func (s *Store) update(f func(*Geheim)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.g)
	return s.save()
}

func (s *Store) save() error {
	b, err := json.Marshal(s.g)
	if err == nil {
		b, err = protect(b)
	}
	if err == nil {
		err = writeAtomic(secretPath(), b)
	}
	if err != nil {
		logf("Speichern der Zugangsdaten fehlgeschlagen: %v", err)
	}
	return err
}

func writeAtomic(p string, b []byte) error {
	if err := os.WriteFile(p+".neu", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".neu", p)
}

var pinRe = regexp.MustCompile(`^[0-9]{4,8}$`)

const pinRunden = 300000

func (s *Store) setPin(pin string) error {
	if !pinRe.MatchString(pin) {
		return errors.New("Die PIN muss aus 4 bis 8 Ziffern bestehen.")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	h, err := pbkdf2.Key(sha256.New, pin, salt, pinRunden, 32)
	if err != nil {
		return err
	}
	return s.update(func(g *Geheim) { g.PinSalt, g.PinHash, g.PinFehler, g.PinSperre = salt, h, 0, 0 })
}

// checkPin zählt Fehlversuche mit (auch über einen Neustart hinweg): nach 5 falschen PINs 5 Minuten Pause.
func (s *Store) checkPin(pin string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.g.PinHash) == 0 {
		return errors.New("Es ist noch keine PIN festgelegt.")
	}
	if rest := time.Until(time.Unix(s.g.PinSperre, 0)); rest > 0 {
		return fmt.Errorf("Zu viele falsche Versuche. Wieder möglich in %d Min.", int(rest.Minutes())+1)
	}
	h, err := pbkdf2.Key(sha256.New, pin, s.g.PinSalt, pinRunden, 32)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(h, s.g.PinHash) == 1 {
		if s.g.PinFehler != 0 {
			s.g.PinFehler = 0
			_ = s.save()
		}
		return nil
	}
	s.g.PinFehler++
	msg := fmt.Errorf("Falsche PIN. Noch %d Versuche.", 5-s.g.PinFehler)
	if s.g.PinFehler >= 5 {
		s.g.PinFehler = 0
		s.g.PinSperre = time.Now().Add(5 * time.Minute).Unix()
		msg = errors.New("Falsche PIN. Entriegeln ist jetzt 5 Minuten gesperrt.")
	}
	if err := s.save(); err != nil {
		return errors.New("Der Fehlversuch konnte nicht gespeichert werden. Entriegeln ist deshalb nicht möglich.")
	}
	return msg
}

/* ---------- Einstellungen (nicht geheim) ---------- */

type Einstellungen struct {
	AutoUpdate   bool     `json:"autoUpdate"`
	Bewegung     bool     `json:"bewegung"`     // Livebild bei Bewegung öffnen
	Klingel      bool     `json:"klingel"`      // Livebild und Entriegeln beim Klingeln zeigen
	Stumm        []string `json:"stumm"`        // Kameras, die keinen Bewegungsalarm auslösen
	Tuersensor   bool     `json:"tuersensor"`   // Offen/Geschlossen des Schlosses auswerten
	TuerLive     bool     `json:"tuerLive"`     // Livebild der Türklingel, wenn die Tür aufgeht
	Haustuer     string   `json:"haustuer"`     // Türklingel an der Haustür, falls mehrere im Konto sind; leer = automatisch
	FingerSofort bool     `json:"fingerSofort"` // beim Klingeln ohne Klick nach dem Finger fragen
	Hintergrund  bool     `json:"hintergrund"`  // ohne Fenster weiterlaufen und mit Windows starten
	FritzNeu     bool     `json:"fritzNeu"`     // neue Geräte im Heimnetz melden
	FritzWeg     bool     `json:"fritzWeg"`     // Ausfall gewählter Geräte melden
	FritzAnruf   bool     `json:"fritzAnruf"`   // Anrufe auf dem Festnetz anzeigen
	Gesicht      bool     `json:"gesicht"`      // bekannte Gesichter an der Haustür erkennen
	GesichtTon   bool     `json:"gesichtTon"`   // Namen über den Laptop ansagen
	FritzRiegel  bool     `json:"fritzRiegel"`  // Haustür verriegeln, wenn das letzte ausgewählte Handy das WLAN verlässt
	FritzGehen   bool     `json:"fritzGehen"`   // erinnern, wenn beim Weggehen Blink unscharf oder die Tür offen ist
}

func (e Einstellungen) wacht() bool    { return e.Bewegung || e.Klingel }
func (e Einstellungen) tuerLive() bool { return e.TuerLive && e.Tuersensor }

func settingsPath() string { return filepath.Join(dataDir(), "einstellungen.json") }
func loadSettings() Einstellungen {
	e := Einstellungen{AutoUpdate: true, Bewegung: true, Klingel: true, Tuersensor: true, TuerLive: true, FingerSofort: true, FritzNeu: true, FritzWeg: true, FritzAnruf: true, FritzGehen: true, FritzRiegel: true, GesichtTon: true}
	if b, err := os.ReadFile(settingsPath()); err == nil {
		_ = json.Unmarshal(b, &e)
	}
	if e.Stumm == nil {
		e.Stumm = []string{}
	}
	return e
}
func saveSettings(e Einstellungen) error {
	b, _ := json.MarshalIndent(e, "", "  ")
	return writeAtomic(settingsPath(), b)
}

/* ---------- Protokoll (ohne Zugangsdaten) ---------- */

var logMu sync.Mutex

func logPath() string { return filepath.Join(dataDir(), "protokoll.txt") }
func logf(f string, a ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	if st, err := os.Stat(logPath()); err == nil && st.Size() > 300<<10 {
		_ = os.Rename(logPath(), logPath()+".alt")
	}
	fh, err := os.OpenFile(logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer fh.Close()
	fmt.Fprintf(fh, "%s  %s\r\n", time.Now().Format("02.01.2006 15:04:05"), fmt.Sprintf(f, a...))
}

func gleich(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

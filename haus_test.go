//go:build dev

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type probe struct {
	t *testing.T
	a *app
	s *httptest.Server
}

func start(t *testing.T) (*Fake, *probe) {
	d := t.TempDir()
	t.Setenv("HAUSBLICK_DATEN", d)
	t.Setenv("APPDATA", d) // Windows: echte Einstellungen nicht anfassen
	t.Setenv("HAUSBLICK_TEST", "")
	f := startFake()
	a := newApp()
	s := httptest.NewServer(a.routes())
	t.Cleanup(s.Close)
	fmt.Sscanf(s.URL, "http://127.0.0.1:%d", &Port)
	return f, &probe{t, a, s}
}

func (p *probe) ruf(m, path string, body any) (ok bool, daten json.RawMessage, fehler string) {
	p.t.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(m, p.s.URL+path, bytes.NewReader(b))
	r.Header.Set("X-Key", p.a.key)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	var j struct {
		Ok     bool
		Daten  json.RawMessage
		Fehler string
	}
	json.NewDecoder(resp.Body).Decode(&j)
	return j.Ok, j.Daten, j.Fehler
}

func (p *probe) muss(m, path string, body any) json.RawMessage {
	p.t.Helper()
	ok, d, f := p.ruf(m, path, body)
	if !ok {
		p.t.Fatalf("%s %s: %s", m, path, f)
	}
	return d
}

func (p *probe) anmelden() {
	p.t.Helper()
	p.muss("POST", "/api/blink/login", map[string]string{"email": "a@b.de", "passwort": "richtig"})
	p.muss("POST", "/api/blink/code", map[string]string{"code": "123456"})
}

func TestBlinkAnmeldungUndLivebild(t *testing.T) {
	f, p := start(t)
	if ok, _, _ := p.ruf("POST", "/api/blink/login", map[string]string{"email": "a@b.de", "passwort": "falsch"}); ok {
		t.Fatal("falsches Passwort angenommen")
	}
	p.muss("POST", "/api/blink/login", map[string]string{"email": "a@b.de", "passwort": "richtig"})
	if ok, _, _ := p.ruf("POST", "/api/blink/code", map[string]string{"code": "000000"}); ok {
		t.Fatal("falscher Code angenommen")
	}
	p.muss("POST", "/api/blink/code", map[string]string{"code": "123456"})
	var cams []Kamera
	json.Unmarshal(p.muss("GET", "/api/kameras", nil), &cams)
	if len(cams) != 4 || cams[1].Akku != "low" || cams[2].Akku != "" || cams[3].Online {
		t.Fatalf("Kameras: %+v", cams)
	}
	if !strings.Contains(cams[1].Thumb, "/sedona/2/thumbnail/thumbnail.jpg?ts=1766570000") {
		t.Fatal(cams[1].Thumb)
	}
	var l struct{ ID string }
	json.Unmarshal(p.muss("POST", "/api/live/start?id=default-1", nil), &l)
	resp, err := http.Get(p.s.URL + "/api/live/strom?id=" + l.ID + "&key=" + p.a.key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if len(b) != 188*70 || b[0] != 'G' || bytes.Contains(b, []byte("Steuerdaten")) {
		t.Fatalf("Strom: %d Bytes", len(b))
	}
	time.Sleep(200 * time.Millisecond)
	f.mu.Lock()
	done, beats, h := f.Done, f.Beats, f.Header
	f.mu.Unlock()
	if done != 1 || beats < 1 {
		t.Fatalf("Ende gemeldet: %d, Lebenszeichen: %d", done, beats)
	}
	if h[3] != 0x28 || string(h[8:24]) != "G8T1000000000001" || h[27] != 42 || h[28] != 1 || h[29] != 8 ||
		string(h[34:36]) != "LT" || string(h[102:118]) != "CONN1234567890AB" || h[121] != 1 {
		t.Fatalf("Kopf falsch: %q", h)
	}
	if ok, _, msg := p.ruf("POST", "/api/live/start?id=mini-3", nil); ok || !strings.Contains(msg, "beschäftigt") {
		t.Fatal(msg)
	}
	if raw, _ := os.ReadFile(secretPath()); bytes.Contains(raw, []byte("richtig")) {
		t.Fatal("Passwort gespeichert")
	}
	log, _ := os.ReadFile(logPath())
	for _, s := range []string{"richtig", "A1", "R1", "a@b.de"} {
		if bytes.Contains(log, []byte(s)) {
			t.Fatalf("%q im Protokoll", s)
		}
	}
}

func TestErneuernUndAbmelden(t *testing.T) {
	f, p := start(t)
	p.anmelden()
	f.mu.Lock()
	f.access = "ungueltig"
	f.mu.Unlock()
	p.muss("GET", "/api/kameras", nil) // 401 → erneuern → klappt
	if loadStore().get().Blink.Refresh != "R2" {
		t.Fatal("neue Anmeldung nicht gespeichert")
	}
	f.mu.Lock()
	f.access, f.RefreshTot = "x", true
	f.mu.Unlock()
	if _, _, err := p.a.blink.call(t.Context(), "GET", "/api/v3/accounts/{acc}/homescreen", nil); !errors.Is(err, errAbgemeldet) {
		t.Fatal(err)
	}
}

func TestHaustuer(t *testing.T) {
	f, p := start(t)
	z := func() string { f.mu.Lock(); defer f.mu.Unlock(); return f.Lock }
	if ok, _, _ := p.ruf("POST", "/api/tuer/verbinden", map[string]string{"token": "tok", "secret": "falsch", "pin": "4711"}); ok {
		t.Fatal("falsches Secret angenommen")
	}
	p.muss("POST", "/api/tuer/verbinden", map[string]string{"token": "tok", "secret": "geheim", "pin": "4711"})
	var s Status
	json.Unmarshal(p.muss("GET", "/api/tuer/status?id=L1", nil), &s)
	if s.Zustand != "zu" || s.Akku != 82 || s.Tuer != "zu" {
		t.Fatalf("%+v", s)
	}
	p.muss("POST", "/api/tuer/entriegeln", map[string]string{"id": "L1", "pin": "4711"})
	time.Sleep(50 * time.Millisecond)
	if z() != "unlock" {
		t.Fatal("nicht entriegelt")
	}
	p.muss("POST", "/api/tuer/verriegeln", map[string]string{"id": "L1"})
	time.Sleep(50 * time.Millisecond)
	for i := 0; i < 5; i++ {
		if ok, _, _ := p.ruf("POST", "/api/tuer/entriegeln", map[string]string{"id": "L1", "pin": "0000"}); ok {
			t.Fatal("falsche PIN angenommen")
		}
	}
	p.a.st = loadStore() // Sperre muss einen Neustart überstehen
	if ok, _, msg := p.ruf("POST", "/api/tuer/entriegeln", map[string]string{"id": "L1", "pin": "4711"}); ok || !strings.Contains(msg, "Zu viele") {
		t.Fatal("Sperre fehlt: " + msg)
	}
	if z() != "lock" {
		t.Fatal("Tür trotz falscher PIN bewegt")
	}
}

func TestFremdeZugriffe(t *testing.T) {
	_, p := start(t)
	for _, h := range []map[string]string{{}, {"X-Key": "falsch"}, {"X-Key": p.a.key, "Origin": "https://boese.example"}} {
		r, _ := http.NewRequest("POST", p.s.URL+"/api/tuer/verriegeln", strings.NewReader("{}"))
		for k, v := range h {
			r.Header.Set(k, v)
		}
		resp, _ := http.DefaultClient.Do(r)
		if resp.StatusCode != 403 {
			t.Fatalf("%v: %d", h, resp.StatusCode)
		}
	}
	r, _ := http.NewRequest("GET", p.s.URL+"/", nil)
	r.Host = "boese.example"
	if resp, _ := http.DefaultClient.Do(r); resp.StatusCode != 403 {
		t.Fatal("fremder Hostname durchgelassen")
	}
}

func TestUpdatePruefung(t *testing.T) {
	f, _ := start(t)
	Version, RepoOwner, RepoName = "1.0.0", "o", "r"
	defer func() { RepoOwner = "" }()
	rel, err := fetchLatest()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ladeUpdate(rel); err != nil {
		t.Fatal(err)
	}
	f.ExeInhalt = []byte("MZmanipuliert")
	if _, err := ladeUpdate(rel); err == nil {
		t.Fatal("falsche Prüfsumme angenommen")
	}
	rel.URL = "https://boese.example/x.exe"
	if _, err := ladeUpdate(rel); err == nil {
		t.Fatal("fremde Adresse angenommen")
	}
	if newer("1.0.0", "1.0.0") || !newer("1.10.0", "1.9.9") || newer("1.0.0", "1.0.1") {
		t.Fatal("Versionsvergleich")
	}
}

func TestBewegung(t *testing.T) {
	f, p := start(t)
	p.anmelden()
	var got []Bewegung
	w := newWaechter(p.a.blink, func(b Bewegung) { got = append(got, b) })
	runde := func() int { got = nil; w.lokalNach = time.Time{}; w.runde(t.Context()); return len(got) }
	f.clip(1, "Einfahrt", "pir", 0)
	if runde() != 0 {
		t.Fatal("alte Aufnahme beim ersten Abruf gemeldet")
	}
	f.clip(1, "Einfahrt", "pir", 0)
	if runde() != 1 || got[0].ID != "default-1" {
		t.Fatalf("Bewegung nicht erkannt: %v", got)
	}
	if runde() != 0 {
		t.Fatal("doppelt gemeldet")
	}
	f.clip(1, "Einfahrt", "liveview", 0)
	f.clip(1, "Einfahrt", "pir", 8*time.Minute)
	if runde() != 0 {
		t.Fatal("Livebild oder veraltete Aufnahme gemeldet")
	}
	w.live("default-1", time.Now().Add(-20*time.Second), time.Now())
	f.clip(1, "Einfahrt", "", 10*time.Second)
	f.clip(2, "Garten", "pir", 0)
	if runde() != 1 || got[0].ID != "default-2" {
		t.Fatalf("eigenes Livebild nicht ausgenommen: %v", got)
	}
	// Klingeln zählt auch während des eigenen Livebilds, Bewegung nicht
	w.live("doorbell-4", time.Now().Add(-20*time.Second), time.Time{})
	f.clip(4, "Haustür", "pir", 0)
	f.clip(4, "Haustür", "button_press", 0)
	if runde() != 1 || got[0].ID != "doorbell-4" || !got[0].Klingel {
		t.Fatalf("Klingeln nicht erkannt: %v", got)
	}
	w.live("doorbell-4", time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	// USB-Speicher am Sync-Modul
	f.mu.Lock()
	f.Lokal = true
	f.mu.Unlock()
	p.a.blink.camsAt = time.Time{}
	runde()
	f.mu.Lock()
	f.Clips = []any{map[string]any{"id": "7", "camera_name": "Haustür", "created_at": time.Now().UTC().Format(time.RFC3339), "size": "9"}}
	f.mu.Unlock()
	if runde() != 1 || got[0].ID != "doorbell-4" {
		t.Fatalf("USB-Aufnahme nicht erkannt: %v", got)
	}
	if e := loadSettings(); !e.Bewegung || e.Hintergrund {
		t.Fatal("Grundeinstellung")
	}
}

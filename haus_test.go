//go:build dev

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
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
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() }) // offene Verbindungen dürfen das Ende nicht aufhalten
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
	f.Clips = []any{map[string]any{"id": "7", "camera_name": "Flur", "created_at": time.Now().UTC().Format(time.RFC3339), "size": "9"}}
	f.mu.Unlock()
	if runde() != 1 || got[0].ID != "mini-3" {
		t.Fatalf("USB-Aufnahme nicht erkannt: %v", got)
	}
	if e := loadSettings(); !e.Bewegung || e.Hintergrund {
		t.Fatal("Grundeinstellung")
	}
}

func warteBis(t *testing.T, was string, f func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("Zeitüberschreitung: " + was)
}

// Prüfwert aus der unabhängigen Bibliothek http_ece.
func TestPushEntschluesselung(t *testing.T) {
	var v struct {
		Priv, Auth               []byte
		Salt, DH, Kurz, KurzText string
		Lang                     []byte
	}
	b, err := os.ReadFile("testdata/webpush.json")
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(b, &v)
	reg := &PushReg{Priv: v.Priv, Auth: v.Auth}
	kurz, _ := base64.StdEncoding.DecodeString(v.Kurz)
	k, err := entschluessle(kurz, "dh="+v.DH+"; p256ecdsa=abc", "salt="+v.Salt, reg)
	if err != nil || string(k) != v.KurzText {
		t.Fatalf("%q %v", k, err)
	}
	m := map[string]any{}
	flach(k, m, 0)
	if m["event_type"] != "button_press" || fmt.Sprint(m["camera"]) != "4" {
		t.Fatalf("%v", m)
	}
	if l, err := entschluessle(v.Lang, "dh="+v.DH, "salt="+v.Salt, reg); err != nil || string(l) != strings.Repeat("x", 9000) {
		t.Fatal("mehrere Blöcke", err)
	}
	kurz[5] ^= 1
	if _, err := entschluessle(kurz, "dh="+v.DH, "salt="+v.Salt, reg); err == nil {
		t.Fatal("veränderte Nachricht angenommen")
	}
}

func TestPushKlingeln(t *testing.T) {
	f, p := start(t)
	registrierPause = 10 * time.Millisecond
	p.anmelden()
	var mu sync.Mutex
	var got []Bewegung
	n := func() int { mu.Lock(); defer mu.Unlock(); return len(got) }
	p.a.waechter.melden = func(b Bewegung) { mu.Lock(); got = append(got, b); mu.Unlock() }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go p.a.push.lauf(ctx, func() bool { return true })

	hole := func() string {
		r, _ := http.Get(p.a.push.beginn())
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}
	alt := hole()
	adr := hole()
	for _, x := range []string{"quatsch", alt, strings.Replace(adr, "applinks", "boese", 1), strings.Replace(adr, "https", "http", 1)} {
		if ok, _, _ := p.ruf("POST", "/api/push/adresse", map[string]string{"adresse": x}); ok {
			t.Fatalf("falsche Adresse angenommen: %s", x)
		}
	}
	p.muss("POST", "/api/push/adresse", map[string]string{"adresse": " " + adr + "\n"})
	warteBis(t, "Verbindung", p.a.push.istVerbunden)
	f.mu.Lock()
	notify, login := f.Notify, pbLese(f.Logins[0])
	f.mu.Unlock()
	if notify != "FCM1" || login.text(3) != "5123456789012345678" || login.text(5) != "17123456789012345678" || login.text(2) != "mcs.android.com" {
		t.Fatalf("Registrierung: %q %q", notify, login.text(3))
	}
	f.klingelPush("button_press", "m1", 4, time.Now())
	warteBis(t, "Klingeln", func() bool { return n() == 1 })
	if !got[0].Klingel || got[0].ID != "doorbell-4" {
		t.Fatalf("%+v", got[0])
	}
	f.klingelPush("button_press", "m1", 4, time.Now())                 // dieselbe Nachricht
	f.klingelPush("pir", "m2", 4, time.Now())                          // Bewegung zum Klingeln
	f.klingelPush("button_press", "m3", 4, time.Now().Add(-time.Hour)) // nachgereicht
	f.klingelPush("battery_low", "m4", 1, time.Now())
	f.klingelPush("pir", "m5", 1, time.Now())
	warteBis(t, "Bewegung", func() bool { return n() == 2 })
	if got[1].Klingel || got[1].ID != "default-1" {
		t.Fatalf("%+v", got[1])
	}
	// Die Abfrage findet dieselbe Aufnahme noch einmal: keine zweite Meldung
	p.a.waechter.runde(ctx)
	f.clip(4, "Haustür", "button_press", 2*time.Second)
	p.a.waechter.runde(ctx)
	if n() != 2 {
		t.Fatalf("doppelt gemeldet: %+v", got)
	}
	// Verbindung bricht ab → neu verbinden ohne neue Registrierung, gelesene Nachrichten mitteilen
	f.mu.Lock()
	f.mcsC.Close()
	f.mu.Unlock()
	warteBis(t, "Abbruch", func() bool { return !p.a.push.istVerbunden() })
	p.a.push.wecker <- struct{}{}
	warteBis(t, "Wiederverbindung", p.a.push.istVerbunden)
	f.mu.Lock()
	ids := len(pbLese(f.Logins[1])[10])
	f.mu.Unlock()
	if ids != 5 {
		t.Fatalf("gelesene Nachrichten: %d", ids)
	}
	log, _ := os.ReadFile(logPath())
	for _, s := range []string{"FCM1", "PA", "pcode", "5123456789012345678"} {
		if bytes.Contains(log, []byte(s)) {
			t.Fatalf("%q im Protokoll", s)
		}
	}
	p.muss("POST", "/api/push/trennen", map[string]string{})
	f.mu.Lock()
	ab := f.PushAb
	f.mu.Unlock()
	if ab != 1 || p.a.st.get().Push != nil || p.a.push.istVerbunden() {
		t.Fatal("nicht abgemeldet")
	}
}

func TestScharfUndStumm(t *testing.T) {
	f, p := start(t)
	p.anmelden()
	p.muss("POST", "/api/systeme/unscharf", map[string]string{})
	p.a.blink.camsAt = time.Time{}
	if n, _ := p.a.blink.systeme(); len(n) != 1 || n[0].Scharf {
		t.Fatalf("%+v", n)
	}
	p.muss("POST", "/api/systeme/scharf", map[string]string{})
	p.muss("POST", "/api/tuer/verbinden", map[string]string{"token": "tok", "secret": "geheim", "pin": "4711"})
	if ok, _, _ := p.ruf("POST", "/api/systeme/unscharf", map[string]string{"pin": "0000"}); ok || f.Unscharf {
		t.Fatal("ohne richtige PIN unscharf geschaltet")
	}
	e := loadSettings()
	e.Stumm = []string{"default-1"}
	saveSettings(e)
	h := make(chan Bewegung, 5)
	p.a.hoerer[h] = true
	p.a.bewegung(Bewegung{ID: "default-1"})
	p.a.bewegung(Bewegung{ID: "default-1", Klingel: true})
	p.a.bewegung(Bewegung{ID: "default-2"})
	if len(h) != 2 {
		t.Fatalf("stumme Kamera: %d Meldungen", len(h))
	}
}

func TestFinger(t *testing.T) {
	f, p := start(t)
	altP, altS := fingerPruefen, fingerStand
	defer func() { fingerPruefen, fingerStand = altP, altS }()
	var antwort error
	gefragt := 0
	fingerPruefen = func(context.Context, string) error { gefragt++; return antwort }
	fingerStand = func() FingerInfo { return FingerInfo{Bereit: true} }
	z := func() string { time.Sleep(50 * time.Millisecond); f.mu.Lock(); defer f.mu.Unlock(); return f.Lock }
	auf := map[string]any{"id": "L1", "finger": true}
	p.muss("POST", "/api/tuer/verbinden", map[string]string{"token": "tok", "secret": "geheim", "pin": "4711"})
	if ok, _, _ := p.ruf("POST", "/api/tuer/entriegeln", auf); ok || gefragt != 0 || z() != "lock" {
		t.Fatal("Finger ohne Einschalten angenommen")
	}
	if ok, _, _ := p.ruf("POST", "/api/finger", map[string]any{"an": true, "pin": "0000"}); ok || gefragt != 0 {
		t.Fatal("mit falscher PIN eingeschaltet")
	}
	antwort = errFingerAbbruch
	if ok, _, _ := p.ruf("POST", "/api/finger", map[string]any{"an": true, "pin": "4711"}); ok || p.a.st.get().Finger {
		t.Fatal("trotz abgelehntem Finger eingeschaltet")
	}
	antwort = nil
	p.muss("POST", "/api/finger", map[string]any{"an": true, "pin": "4711"})
	antwort = errFingerAbbruch
	if ok, _, _ := p.ruf("POST", "/api/tuer/entriegeln", auf); ok || z() != "lock" {
		t.Fatal("abgelehnter Finger entriegelt")
	}
	antwort = nil
	p.muss("POST", "/api/tuer/entriegeln", auf)
	if z() != "unlock" {
		t.Fatal("Finger entriegelt nicht")
	}
	p.muss("POST", "/api/tuer/trennen", map[string]string{})
	if p.a.st.get().Finger {
		t.Fatal("Finger bleibt nach dem Trennen an")
	}
}

// Windows gibt hier ohne Leser „nicht verfügbar“ zurück; wichtig ist, dass der Aufruf sauber durchläuft und nie bestätigt.
func TestWindowsHello(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HAUSBLICK_DATEN", d)
	t.Setenv("APPDATA", d)
	i := helloStand()
	ctx, c := context.WithTimeout(t.Context(), 3*time.Second)
	defer c()
	err := helloPruefen(ctx, "Test")
	log, _ := os.ReadFile(logPath())
	t.Logf("%+v / %v / %s", i, err, log)
	if err == nil {
		t.Fatal("ohne Finger bestätigt")
	}
	if needSetup && bytes.Contains(log, []byte("0x8")) {
		t.Fatal("Schnittstelle fehlerhaft")
	}
}

func TestHandyZugang(t *testing.T) {
	_, p := start(t)
	p.a.startGeheim = strings.Repeat("g", 40)
	s := httptest.NewServer(p.a.routes())
	defer s.Close()
	fmt.Sscanf(s.URL, "http://127.0.0.1:%d", &Port)
	hole := func(weg, cookie string) (int, string) {
		r, _ := http.NewRequest("GET", s.URL+weg, nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "start", Value: cookie})
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	for _, c := range []string{"", "falsch"} {
		if code, b := hole("/", c); code != 403 || strings.Contains(b, p.a.key) {
			t.Fatalf("fremde App bekommt die Oberfläche: %d", code)
		}
		if code, b := hole("/index.html", c); strings.Contains(b, p.a.key) || code == 200 {
			t.Fatal("index.html offen")
		}
	}
	if code, b := hole("/", p.a.startGeheim); code != 200 || !strings.Contains(b, p.a.key) {
		t.Fatal("eigene App kommt nicht hinein")
	}
	if _, b := hole("/api/owner", ""); b == ownerToken() {
		t.Fatal("Steuerweg offen")
	}
}

func TestRichtigeKlingel(t *testing.T) {
	heiz := Kamera{ID: "doorbell-9", Name: "Heizungsraum", Art: "doorbell", Online: true}
	haus := Kamera{ID: "doorbell-4", Name: "Haustür", Art: "doorbell"}
	x := Kamera{ID: "doorbell-5", Name: "Vorne", Art: "doorbell", Online: true}
	jetzt := time.Now()
	for _, p := range []struct {
		was, wahl, soll string
		cams            []Kamera
		ereignis        map[string]time.Time
	}{
		{"einzige", "", "doorbell-9", []Kamera{heiz}, nil},
		{"Name", "", "doorbell-4", []Kamera{heiz, haus}, nil},
		{"Auswahl geht vor", "doorbell-9", "doorbell-9", []Kamera{heiz, haus}, nil},
		{"Auswahl gibt es nicht mehr", "doorbell-1", "doorbell-4", []Kamera{heiz, haus}, nil},
		{"zuletzt Bewegung", "", "doorbell-5", []Kamera{heiz, x}, map[string]time.Time{"doorbell-5": jetzt}},
		{"Klingeln vor Bewegung", "", "doorbell-5", []Kamera{heiz, x}, map[string]time.Time{"kdoorbell-5": jetzt.Add(-time.Hour), "doorbell-9": jetzt}},
		{"nicht raten", "", "", []Kamera{heiz, x}, nil},
		{"keine", "", "", []Kamera{{ID: "mini-3", Art: "mini"}}, nil},
	} {
		ist := ""
		if k := haustuerKlingel(p.cams, p.wahl, p.ereignis); k != nil {
			ist = k.ID
		}
		if ist != p.soll {
			t.Errorf("%s: %q statt %q", p.was, ist, p.soll)
		}
	}
}

func TestTuerGeoeffnet(t *testing.T) {
	alt, altF := taktTuer, taktTuerFlink
	taktTuer, taktTuerFlink = 30*time.Millisecond, 30*time.Millisecond
	t.Cleanup(func() { taktTuer, taktTuerFlink = alt, altF })
	f, p := start(t)
	f.ZweiKlingeln = true
	p.anmelden()
	tuer := func(s string) { f.mu.Lock(); f.Tuer = s; f.mu.Unlock() }
	tuer("open")
	p.muss("POST", "/api/tuer/verbinden", map[string]string{"token": "tok", "secret": "geheim", "pin": "4711"})
	h := make(chan Bewegung, 8)
	p.a.mu.Lock()
	p.a.hoerer[h] = true
	p.a.mu.Unlock()
	ctx, stopp := context.WithCancel(t.Context())
	fertig := make(chan bool)
	go func() { p.a.tuerLauf(ctx); close(fertig) }()
	t.Cleanup(func() { stopp(); <-fertig })
	leer := func(was string) {
		t.Helper()
		select {
		case b := <-h:
			t.Fatalf("%s: %+v", was, b)
		case <-time.After(300 * time.Millisecond):
		}
	}
	kommt := func(was string) {
		t.Helper()
		select {
		case b := <-h:
			if !b.Tuer || b.ID != "doorbell-4" {
				t.Fatalf("%s: %+v", was, b)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nicht gemeldet: " + was)
		}
	}
	leer("beim Start schon offen")
	tuer("closed")
	leer("Schließen")
	tuer("open")
	kommt("erstes Öffnen")
	leer("steht weiter offen")
	tuer("closed")
	leer("Schließen")
	tuer("open")
	kommt("zweites Öffnen")
	e := loadSettings()
	e.TuerLive = false
	saveSettings(e)
	tuer("closed")
	time.Sleep(200 * time.Millisecond)
	tuer("open")
	leer("abgeschaltet")
}

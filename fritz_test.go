//go:build dev

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

type fritzStand struct {
	Verbunden, Erreicht, Anrufe bool
	Fehler                      string
	Geraete                     []Geraet
	Meldungen                   []Meldung
}

func (p *probe) fritz() (s fritzStand) {
	json.Unmarshal(p.muss("GET", "/api/fritz", nil), &s)
	return
}

func (p *probe) geraet(name string) Geraet {
	for _, g := range p.fritz().Geraete {
		if g.Name == name {
			return g
		}
	}
	return Geraet{}
}

var fritzRichtig = map[string]string{"adresse": "127.0.0.1", "benutzer": "hausblick", "passwort": "richtig"}

func fritzStart(t *testing.T) (*Fake, *probe) {
	a, b, c, d, e, m, erlaubt := taktFritz, wegNach, fortNach, fritzPause, rufNeu, taktMesh, fritzErlaubt
	taktMesh = 50 * time.Millisecond
	taktFritz, wegNach, fortNach, fritzPause, rufNeu = 30*time.Millisecond, 200*time.Millisecond, 400*time.Millisecond, 300*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() {
		taktFritz, wegNach, fortNach, fritzPause, rufNeu, taktMesh, fritzErlaubt = a, b, c, d, e, m, erlaubt
	})
	f, p := start(t)
	p.a.fritz.zeigen = func() {} // sonst öffnet jede Meldung unter Windows ein echtes Edge-Fenster
	ctx, stopp := context.WithCancel(t.Context())
	fertig := make(chan bool)
	go func() { p.a.fritz.lauf(ctx); close(fertig) }()
	t.Cleanup(func() { stopp(); <-fertig; time.Sleep(80 * time.Millisecond) })
	return f, p
}

// Beispiel aus RFC 7616, 3.9.1
func TestDigest(t *testing.T) {
	k := `Digest realm="http-auth@example.org", qop="auth, auth-int", algorithm=%A, nonce="7ypf/xlj9XXwfDPEoM4URrv/xwf94BcCAzFZH4GiTo0v", opaque="FQhe/qaU925kfnzjCev0ciny7QMkPqMAFRtzCUYo5tdS"`
	md, sha := strings.Replace(k, "%A", "MD5", 1), strings.Replace(k, "%A", "SHA-256", 1)
	cn := "f2/wE4q74E6zIJEtWaHKaf5wv/H5QzzpXusqGemxURZJ"
	for _, x := range []struct {
		k []string
		r string
	}{{[]string{md}, "8ca523f5e9506fed4657c9700eebdbec"}, {[]string{md, sha}, "753927fa0e85d155564e2e272a28d1802ca10daf4496794697cf8db5856cb6c1"}} {
		if a := digest(x.k, "Mufasa", "Circle of Life", "GET", "/dir/index.html", cn); !strings.Contains(a, `response="`+x.r+`"`) {
			t.Fatal(a)
		}
	}
	if digest([]string{`Basic realm="x"`}, "a", "b", "GET", "/", "c") != "" {
		t.Fatal("Kennwort darf nie offen gesendet werden")
	}
}

func TestFritzVerbindenUndNeuesGeraet(t *testing.T) {
	f, p := fritzStart(t)
	if ok, _, m := p.ruf("POST", "/api/fritz/verbinden", map[string]string{"adresse": "127.0.0.1", "benutzer": "hausblick", "passwort": "falsch"}); ok || m != errFritzLogin.Error() {
		t.Fatal("falsches Kennwort:", m)
	}
	f.mu.Lock()
	f.FRecht = false
	f.mu.Unlock()
	if ok, _, m := p.ruf("POST", "/api/fritz/verbinden", fritzRichtig); ok || m != errFritzRecht.Error() {
		t.Fatal("fehlendes Recht:", m)
	}
	if p.fritz().Verbunden {
		t.Fatal("trotz Fehler verbunden")
	}
	f.mu.Lock()
	f.FRecht = true
	f.mu.Unlock()
	p.muss("POST", "/api/fritz/verbinden", fritzRichtig)
	s := p.fritz()
	if !s.Verbunden || !s.Erreicht || len(s.Geraete) != 7 || len(s.Meldungen) != 0 {
		t.Fatalf("Ausgangsstand: %+v", s)
	}
	if g := p.geraet("PS5 & Co"); g.Art != "LAN" || g.Neu || g.Rolle != "" {
		t.Fatalf("%+v", g)
	}
	if p.geraet("Blink-Hub").Rolle != "wacht" || p.geraet("Blink-Kamera-Keller").Rolle != "" || !p.geraet("Handy-Benjamin").Zufall {
		t.Fatal("Vorschläge")
	}
	f.mu.Lock()
	f.FHosts = append(f.FHosts, &fritzHost{MAC: "84:b8:b8:00:00:01", Aktiv: "1", Name: "Fremd", Art: "802.11", Gesperrt: "1"})
	f.mu.Unlock()
	warteBis(t, "neues Gerät", func() bool { s = p.fritz(); return len(s.Meldungen) == 1 })
	if s.Meldungen[0].Art != "neu" || !strings.Contains(s.Meldungen[0].Text, "Fremd") {
		t.Fatalf("%+v", s.Meldungen)
	}
	g := p.geraet("Fremd")
	if !g.Neu || !g.Gesperrt || g.MAC != "84:B8:B8:00:00:01" {
		t.Fatalf("%+v", g)
	}
	time.Sleep(150 * time.Millisecond)
	if len(p.fritz().Meldungen) != 1 {
		t.Fatal("mehrfach gemeldet")
	}
	// Nach einem Neustart bleibt es bekannt und wird nicht wieder gemeldet.
	n := newFritz(loadStore(), func() {})
	if b := n.bekannt["84:B8:B8:00:00:01"]; !n.an() || b == nil || !b.Neu {
		t.Fatal("nicht gespeichert")
	}
	p.muss("POST", "/api/fritz/gesehen", map[string]string{"id": s.Meldungen[0].ID})
	p.muss("POST", "/api/fritz/geraet", map[string]any{"mac": g.MAC, "kenne": true})
	if p.geraet("Fremd").Neu || len(p.fritz().Meldungen) != 0 {
		t.Fatal("nicht bestätigt")
	}
	// abgeschaltet: merken, aber nicht melden
	e := loadSettings()
	e.FritzNeu = false
	saveSettings(e)
	f.mu.Lock()
	f.FHosts = append(f.FHosts, &fritzHost{MAC: "84:B8:B8:00:00:02", Aktiv: "1", Name: "Still"})
	f.mu.Unlock()
	warteBis(t, "stilles Gerät", func() bool { return p.geraet("Still").Neu })
	if len(p.fritz().Meldungen) != 0 {
		t.Fatal("trotz Abschalten gemeldet")
	}
	p.muss("POST", "/api/fritz/trennen", map[string]string{})
	if s = p.fritz(); s.Verbunden || len(s.Geraete) != 0 || p.a.st.get().Fritz != nil {
		t.Fatal("nicht getrennt")
	}
	if _, err := os.Stat(geraetePfad()); err == nil {
		t.Fatal("Geräteliste nicht gelöscht")
	}
	b, _ := os.ReadFile(logPath())
	for _, geheim := range []string{"richtig", "84:B8", "Fremd"} {
		if bytes.Contains(b, []byte(geheim)) {
			t.Fatal("Protokoll enthält", geheim)
		}
	}
}

func TestFritzAusfallUndAnwesenheit(t *testing.T) {
	f, p := fritzStart(t)
	p.muss("POST", "/api/fritz/verbinden", fritzRichtig)
	f.fritzAktiv("Blink-Hub", "0")
	f.fritzAktiv("PS5 & Co", "0")
	time.Sleep(100 * time.Millisecond)
	if len(p.fritz().Meldungen) != 0 {
		t.Fatal("zu früh gemeldet")
	}
	warteBis(t, "Ausfall", func() bool { m := p.fritz().Meldungen; return len(m) == 1 && m[0].Text == "Blink-Hub ist offline." })
	time.Sleep(300 * time.Millisecond)
	if len(p.fritz().Meldungen) != 1 {
		t.Fatal("mehrfach gemeldet")
	}
	f.fritzAktiv("Blink-Hub", "1")
	warteBis(t, "wieder da", func() bool {
		m := p.fritz().Meldungen
		return len(m) == 1 && m[0].Art == "da" && m[0].Text == "Blink-Hub ist wieder online."
	})
	ich := p.geraet("Handy-Benjamin")
	if ok, _, _ := p.ruf("POST", "/api/fritz/geraet", map[string]any{"mac": ich.MAC, "rolle": "quatsch"}); ok {
		t.Fatal("falsche Rolle angenommen")
	}
	p.muss("POST", "/api/fritz/geraet", map[string]any{"mac": ich.MAC, "rolle": "person", "person": " Benjamin "})
	if g := p.geraet("Handy-Benjamin"); g.Person != "Benjamin" || !g.Online {
		t.Fatalf("%+v", g)
	}
	f.fritzAktiv("Handy-Benjamin", "0")
	time.Sleep(150 * time.Millisecond)
	if !p.geraet("Handy-Benjamin").Online {
		t.Fatal("kurze Funkpause gilt schon als weg")
	}
	warteBis(t, "nicht im WLAN", func() bool { return !p.geraet("Handy-Benjamin").Online })
	f.fritzAktiv("Handy-Benjamin", "1")
	warteBis(t, "zurück", func() bool { return p.geraet("Handy-Benjamin").Online })
	if m := p.fritz().Meldungen; len(m) != 1 {
		t.Fatalf("Handys dürfen nichts melden: %+v", m)
	}
	b, _ := os.ReadFile(geraetePfad())
	if strings.Contains(strings.ToLower(string(b)), "zeit") {
		t.Fatal("Zeiten gespeichert")
	}
}

func TestFritzAnruf(t *testing.T) {
	f, p := fritzStart(t)
	p.muss("POST", "/api/fritz/verbinden", fritzRichtig)
	warteBis(t, "Anrufmonitor und Telefonbuch", func() bool {
		p.a.fritz.mu.Lock()
		defer p.a.fritz.mu.Unlock()
		return p.a.fritz.monitor && len(p.a.fritz.buch) == 2
	})
	anruf := func(nr, text string) {
		t.Helper()
		f.fritzRuf("27.12.26 10:00:00;RING;0;" + nr + ";6856485;SIP0;")
		warteBis(t, text, func() bool { m := p.fritz().Meldungen; return len(m) == 1 && m[0].Art == "anruf" && m[0].Text == text })
		f.fritzRuf("27.12.26 10:00:09;DISCONNECT;0;0;")
		warteBis(t, "Ende", func() bool { return len(p.fritz().Meldungen) == 0 })
	}
	warteBis(t, "Verbindung", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.rufC) > 0 })
	anruf("05732111222", "Oma & Opa (05732111222)")
	anruf("05732333444", "Oma & Opa (05732333444)")
	anruf("021199999", "021199999")
	anruf("", "Unbekannte Nummer")
	f.fritzRuf("kaputt")
	f.fritzRuf("27.12.26 10:00:00;CALL;1;10;6856485;0800;SIP0;")
	time.Sleep(100 * time.Millisecond)
	if len(p.fritz().Meldungen) != 0 {
		t.Fatal("ausgehender Anruf gemeldet")
	}
	b, _ := os.ReadFile(logPath())
	if bytes.Contains(b, []byte("05732")) {
		t.Fatal("Rufnummer im Protokoll")
	}
	e := loadSettings()
	e.FritzAnruf = false
	saveSettings(e)
	warteBis(t, "abgeschaltet", func() bool { return !p.fritz().Anrufe })
}

func TestFritzSicherheit(t *testing.T) {
	erlaubt := fritzErlaubt
	t.Cleanup(func() { fritzErlaubt = erlaubt })
	f, p := start(t) // ohne laufende Abfrage
	f.FSHA = true
	p.muss("POST", "/api/fritz/verbinden", fritzRichtig)
	z := *p.a.st.get().Fritz
	if len(z.Schluessel) != 64 {
		t.Fatal("Zertifikat nicht gemerkt")
	}
	if _, err := newFritzbox(z).geraete(t.Context()); err != nil {
		t.Fatal("gleiches Zertifikat:", err)
	}
	// anderes Zertifikat: gar keine Anmeldung senden
	z.Schluessel = strings.Repeat("0", 64)
	vorher := f.FAn
	if _, err := newFritzbox(z).geraete(t.Context()); !errors.Is(err, errFritzAndere) || f.FAn != vorher {
		t.Fatal("fremde Fritzbox:", err)
	}
	// nur Adressen im Heimnetz
	fritzErlaubt = func(ip net.IP) bool { return ip.IsPrivate() }
	if _, err := newFritzbox(z).geraete(t.Context()); !errors.Is(err, errFritzFern) {
		t.Fatal("Adresse außerhalb des Heimnetzes:", err)
	}
	if ok, _, _ := p.ruf("POST", "/api/fritz/verbinden", map[string]string{"adresse": "x/y@z", "benutzer": "a", "passwort": "b"}); ok {
		t.Fatal("ungültige Adresse angenommen")
	}
}

// Eine abgelehnte Anmeldung wird nicht im Sekundentakt wiederholt.
func TestFritzPause(t *testing.T) {
	f, p := fritzStart(t)
	z := FritzZugang{Adresse: "127.0.0.1", Benutzer: "hausblick", Passwort: "falsch"}
	p.a.fritz.mu.Lock()
	p.a.fritz.box = newFritzbox(z)
	p.a.fritz.mu.Unlock()
	warteBis(t, "abgelehnt", func() bool { return p.fritz().Fehler == errFritzLogin.Error() })
	time.Sleep(150 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FFehl != 1 {
		t.Fatal("weiter angemeldet:", f.FFehl)
	}
}

func TestRufnummer(t *testing.T) {
	for a, b := range map[string]string{"+49 (0)5732 12-34": "057321234", "004957321234": "057321234", "05732/1234": "057321234", "+44 20 1": "0044201", "1234": "1234"} {
		if rufnummer(a) != b {
			t.Fatal(a, rufnummer(a))
		}
	}
}

func TestFritzWeggehen(t *testing.T) {
	f, p := fritzStart(t)
	p.muss("POST", "/api/fritz/verbinden", fritzRichtig)
	p.muss("POST", "/api/blink/login", map[string]string{"email": "a@b.de", "passwort": "richtig"})
	p.muss("POST", "/api/blink/code", map[string]string{"code": "123456"})
	p.muss("POST", "/api/tuer/verbinden", map[string]string{"token": "tok", "secret": "geheim", "pin": "4711"})
	setze := func(schloss, tuer string, unscharf bool) {
		f.mu.Lock()
		f.Lock, f.Tuer, f.Unscharf = schloss, tuer, unscharf
		f.mu.Unlock()
		p.a.blink.camMu.Lock()
		p.a.blink.camsAt = time.Time{}
		p.a.blink.camMu.Unlock()
	}
	for _, n := range []string{"Handy-Benjamin", "Handy-Martina"} {
		f.fritzAktiv(n, "1")
		p.muss("POST", "/api/fritz/geraet", map[string]any{"mac": p.geraet(n).MAC, "rolle": "person", "person": n})
		warteBis(t, n, func() bool { return p.geraet(n).Online })
	}
	gehen := func(an string) {
		f.fritzAktiv("Handy-Benjamin", an)
		f.fritzAktiv("Handy-Martina", an)
		warteBis(t, "beide "+an, func() bool {
			return p.geraet("Handy-Benjamin").Online == (an == "1") && p.geraet("Handy-Martina").Online == (an == "1")
		})
	}
	riegel := func(an bool) {
		e := loadSettings()
		e.FritzRiegel = an
		p.muss("POST", "/api/einstellungen", e)
	}
	riegel(false)
	setze("unlocked", "closed", true)
	f.fritzAktiv("Handy-Martina", "0")
	warteBis(t, "eine weg", func() bool { return !p.geraet("Handy-Martina").Online })
	time.Sleep(100 * time.Millisecond)
	if m := p.fritz().Meldungen; len(m) != 0 {
		t.Fatalf("Es ist noch jemand da: %+v", m)
	}
	gehen("0")
	const vorn = "Kein ausgewähltes Handy ist mehr im WLAN. "
	warteBis(t, "Erinnerung", func() bool {
		m := p.fritz().Meldungen
		return len(m) == 1 && m[0].Art == "gehen" && m[0].Text == vorn+"Blink ist noch unscharf. Die Haustür ist nicht verriegelt."
	})
	gehen("1")
	warteBis(t, "erledigt", func() bool { return len(p.fritz().Meldungen) == 0 })
	setze("locked", "opened", false)
	gehen("0")
	warteBis(t, "Tür offen", func() bool {
		m := p.fritz().Meldungen
		return len(m) == 1 && m[0].Text == vorn+"Die Haustür steht offen."
	})
	gehen("1")
	setze("locked", "closed", false)
	gehen("0")
	time.Sleep(200 * time.Millisecond)
	if m := p.fritz().Meldungen; len(m) != 0 {
		t.Fatalf("Alles zu, trotzdem erinnert: %+v", m)
	}
	gehen("1")
	riegelPruef = 20 * time.Millisecond
	t.Cleanup(func() { riegelPruef = 3 * time.Second })
	riegel(true)
	schloss := func() string { f.mu.Lock(); defer f.mu.Unlock(); return f.Lock }
	for _, x := range []struct{ tuer, text, danach string }{
		{"closed", "HausBlick hat die Haustür verriegelt.", "lock"},
		{"opened", "Die Haustür steht offen.", "unlocked"},
		{"", "Die Haustür ist nicht verriegelt. Ohne Türsensor weiß HausBlick nicht, ob sie zu ist, und verriegelt sie nicht selbst.", "unlocked"},
	} {
		setze("unlocked", x.tuer, false)
		time.Sleep(100 * time.Millisecond)
		if schloss() != "unlocked" {
			t.Fatal("verriegelt, obwohl jemand da ist")
		}
		gehen("0")
		warteBis(t, x.text, func() bool { m := p.fritz().Meldungen; return len(m) == 1 && m[0].Text == vorn+x.text })
		if schloss() != x.danach {
			t.Fatal(x.text, schloss())
		}
		gehen("1")
	}
	riegel(false)
	setze("unlocked", "closed", true)
	e := loadSettings()
	e.FritzGehen = false
	p.muss("POST", "/api/einstellungen", e)
	gehen("0")
	time.Sleep(200 * time.Millisecond)
	if m := p.fritz().Meldungen; len(m) != 0 {
		t.Fatalf("ausgeschaltet, trotzdem erinnert: %+v", m)
	}
}

func TestFritzWoUndSperre(t *testing.T) {
	f, p := fritzStart(t)
	p.muss("POST", "/api/fritz/verbinden", fritzRichtig)
	warteBis(t, "Mesh", func() bool { return p.geraet("Handy-Benjamin").Ueber == "Hauptbox" })
	if g := p.geraet("Handy-Benjamin"); g.Seit != 0 {
		t.Fatal("Zeit bei bekanntem Gerät")
	}
	fremd := &fritzHost{IP: "192.168.178.139", MAC: "84:B8:B8:00:00:01", Aktiv: "1", Name: "Fremd", Art: "802.11"}
	f.mu.Lock()
	f.FHosts = append(f.FHosts, fremd)
	f.mu.Unlock()
	warteBis(t, "Repeater", func() bool { return p.geraet("Fremd").Ueber == "FRITZ!WLAN Repeater 450E" })
	if g := p.geraet("Fremd"); !g.Neu || time.Since(time.Unix(g.Seit, 0)) > time.Minute {
		t.Fatalf("%+v", g)
	}
	sperre := func(mac, pin string, an bool) string {
		_, _, fehler := p.ruf("POST", "/api/fritz/sperre", map[string]any{"mac": mac, "pin": pin, "an": an})
		return fehler
	}
	zahl := func() int { f.mu.Lock(); defer f.mu.Unlock(); return f.FSperrN }
	if sperre(fremd.MAC, "4711", true) == "" || sperre(fremd.MAC, "", true) == "" {
		t.Fatal("ohne festgelegte PIN gesperrt")
	}
	p.muss("POST", "/api/tuer/verbinden", map[string]string{"token": "tok", "secret": "geheim", "pin": "4711"})
	if sperre(fremd.MAC, "0000", true) == "" || sperre("00:00:00:00:00:00", "4711", true) == "" || sperre(p.geraet("Blink-Hub").MAC, "4711", true) == "" {
		t.Fatal("falsche PIN, unbekanntes oder wichtiges Gerät gesperrt")
	}
	if zahl() != 0 {
		t.Fatal("Befehl ging trotzdem an die Fritzbox")
	}
	if x := sperre(fremd.MAC, "4711", true); x != "" || !p.geraet("Fremd").Gesperrt {
		t.Fatal("nicht gesperrt: ", x)
	}
	f.mu.Lock()
	n := 0
	for _, h := range f.FHosts {
		if h.Gesperrt == "1" && h != fremd {
			n++
		}
	}
	f.mu.Unlock()
	if n != 0 {
		t.Fatal("anderes Gerät gesperrt")
	}
	if x := sperre(fremd.MAC, "4711", false); x != "" || p.geraet("Fremd").Gesperrt {
		t.Fatal("nicht freigegeben: ", x)
	}
	// Die Adresse gehört inzwischen einem anderen Gerät.
	vorher := zahl()
	f.mu.Lock()
	f.FHosts[0].IP, fremd.Aktiv = fremd.IP, "0"
	f.mu.Unlock()
	if sperre(fremd.MAC, "4711", true) == "" || zahl() != vorher {
		t.Fatal("falsches Gerät getroffen")
	}
	f.mu.Lock()
	f.FHosts[0].IP, fremd.Aktiv, f.FTaub = "192.168.178.250", "1", true
	f.mu.Unlock()
	if sperre(fremd.MAC, "4711", true) == "" {
		t.Fatal("Erfolg gemeldet, obwohl die Sperre nicht gewirkt hat")
	}
	b, _ := os.ReadFile(logPath())
	if bytes.Contains(b, []byte("84:B8")) || bytes.Contains(b, []byte("Fremd")) {
		t.Fatal("Gerät im Protokoll")
	}
}

func TestMeshWege(t *testing.T) {
	for _, x := range []string{"", "kaputt", "{}", `{"nodes":[]}`} {
		if _, err := meshWege([]byte(x)); err == nil {
			t.Fatal(x)
		}
	}
	m, err := meshWege([]byte(`{"nodes":[{"uid":"n-1","is_meshed":true,"mesh_role":"slave","device_name":"Büro","device_model":"FRITZ!Box 7590"},
		{"uid":"n-2","device_mac_address":"aa:bb:cc:00:00:01","node_interfaces":[{"mac_address":"","node_links":[{"state":"CONNECTED","node_1_uid":"n-2","node_2_uid":"n-1"}]}]}]}`))
	if err != nil || len(m) != 1 || m["AA:BB:CC:00:00:01"] != "Büro (Repeater)" {
		t.Fatal(m, err)
	}
}

//go:build dev

package main

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHandyWeggehen(t *testing.T) {
	f, p := fritzStart(t)
	w, q := gehWarte, riegelPruef
	gehWarte, riegelPruef = 200*time.Millisecond, 20*time.Millisecond
	var mu sync.Mutex
	var texte []string
	alt := sendeApp
	sendeApp = func(b botschaft) int64 {
		mu.Lock()
		defer mu.Unlock()
		if b.Art == "meldung" {
			texte = append(texte, b.Text+"|"+strings.Join(b.Liste, ","))
		}
		return 0
	}
	t.Cleanup(func() { gehWarte, riegelPruef, sendeApp = w, q, alt })
	h := &heim{}
	p.a.fritz.mu.Lock()
	p.a.fritz.darf = h.an
	p.a.fritz.mu.Unlock()
	p.muss("POST", "/api/tuer/verbinden", map[string]string{"token": "tok", "secret": "geheim", "pin": "4711"})
	p.a.wlan(h, true, "")
	p.muss("POST", "/api/fritz/verbinden", fritzRichtig)
	f.fritzAktiv("Handy-Benjamin", "1")
	f.fritzAktiv("Handy-Martina", "1")
	for _, n := range []string{"Handy-Benjamin", "Handy-Martina"} {
		p.muss("POST", "/api/fritz/geraet", map[string]any{"mac": p.geraet(n).MAC, "rolle": "person", "person": n})
		warteBis(t, n, func() bool { return p.geraet(n).Online })
	}
	f.mu.Lock()
	for _, x := range f.FHosts {
		if x.Name == "Handy-Benjamin" {
			x.IP = "192.168.178.77"
		}
	}
	f.mu.Unlock()
	warteBis(t, "Adresse", func() bool { return p.geraet("Handy-Benjamin").IP == "192.168.178.77" })
	gehe := func(dauer time.Duration, zurueck bool) string {
		t.Helper()
		mu.Lock()
		texte = nil
		mu.Unlock()
		p.a.wlan(h, true, "192.168.178.77")
		warteBis(t, "Fritzbox", func() bool { return p.fritz().Erreicht })
		p.a.wlan(h, false, "")
		if zurueck {
			time.Sleep(50 * time.Millisecond)
			p.a.wlan(h, true, "192.168.178.77")
		}
		time.Sleep(dauer)
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(texte, "\n")
	}
	setze := func(schloss, tuer string) { f.mu.Lock(); f.Lock, f.Tuer = schloss, tuer; f.mu.Unlock() }
	schloss := func() string { f.mu.Lock(); defer f.mu.Unlock(); return f.Lock }

	setze("unlocked", "closed")
	if m := gehe(600*time.Millisecond, false); m != "" || schloss() != "unlocked" {
		t.Fatal("Martina ist noch da: ", m, schloss())
	}
	p.a.wlan(h, true, "192.168.178.77")
	f.fritzAktiv("Handy-Martina", "0")
	warteBis(t, "Martina weg", func() bool { return !p.geraet("Handy-Martina").Online })
	mu.Lock()
	texte = nil
	mu.Unlock()
	if m := gehe(600*time.Millisecond, true); m != "" || schloss() != "unlocked" {
		t.Fatal("kurzes Funkloch: ", m, schloss())
	}
	if m := gehe(900*time.Millisecond, false); m != "Du bist nicht mehr im WLAN. HausBlick hat die Haustür verriegelt.|gehen" || schloss() != "lock" {
		t.Fatal(m, schloss())
	}
	// Kein Netz beim Weggehen: weiter versuchen, ohne dass jemand etwas tippt.
	nw := netzWarte
	netzWarte = 50 * time.Millisecond
	t.Cleanup(func() { netzWarte = nw })
	setze("unlocked", "closed")
	loch := &funkloch{bis: time.Now().Add(time.Second)}
	p.a.sb.hc.Transport = loch
	if m := gehe(2500*time.Millisecond, false); m != "Du bist nicht mehr im WLAN. HausBlick hat die Haustür verriegelt.|gehen" || schloss() != "lock" || loch.n.Load() == 0 {
		t.Fatal("Funkloch: ", m, schloss(), loch.n.Load())
	}
	p.a.sb.hc.Transport = nil
	setze("unlocked", "opened")
	if m := gehe(600*time.Millisecond, false); !strings.Contains(m, "steht offen") || schloss() != "unlocked" {
		t.Fatal(m, schloss())
	}
	// Dieses Handy ist nicht ausgewählt: nur Meldung mit Knopf, der Knopf verriegelt.
	setze("unlocked", "closed")
	p.a.wlan(h, true, "192.168.178.77")
	p.muss("POST", "/api/fritz/geraet", map[string]any{"mac": p.geraet("Handy-Benjamin").MAC, "rolle": ""})
	if m := gehe(600*time.Millisecond, false); m != "Du bist nicht mehr im WLAN. Die Haustür ist nicht verriegelt.|gehen,riegeln" || schloss() != "unlocked" {
		t.Fatal(m, schloss())
	}
	p.a.riegelKnopf()
	if schloss() != "lock" {
		t.Fatal("Knopf verriegelt nicht")
	}
	if p.fritz().Fehler != errFritzWeg.Error() {
		t.Fatal(p.fritz().Fehler)
	}
}

type funkloch struct {
	bis time.Time
	n   atomic.Int32
}

func (l *funkloch) RoundTrip(r *http.Request) (*http.Response, error) {
	if time.Now().Before(l.bis) {
		l.n.Add(1)
		return nil, errors.New("kein Netz")
	}
	return http.DefaultTransport.RoundTrip(r)
}

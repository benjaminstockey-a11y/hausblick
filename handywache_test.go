//go:build dev

package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHandyWeggehen(t *testing.T) {
	w, q := gehWarte, riegelPruef
	ft, erl := fernTakt, fritzErlaubt
	gehWarte, riegelPruef, fernTakt = 200*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond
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
	t.Cleanup(func() { gehWarte, riegelPruef, sendeApp, fernTakt, fritzErlaubt = w, q, alt, ft, erl })
	var fritzSperre atomic.Bool
	z := fritzZiele
	fritzZiele = func(ctx context.Context, host string) []string {
		if fritzSperre.Load() {
			return nil
		}
		return z(ctx, host)
	}
	t.Cleanup(func() { fritzZiele = z })
	f, p := fritzStart(t) // erst hier: Beim Aufräumen endet so zuerst der Lauf
	h := &heim{}
	p.a.fritz.mu.Lock()
	p.a.fritz.nachricht = func(m Meldung, weg bool) {
		if !weg {
			melde(m.ID, m.Text)
		}
	}
	p.a.fritz.unterwegs, p.a.fritz.luecken = func() bool { return !h.an() }, true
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
	// Martina geht später, das eigene Handy ist schon weg und fragt über VPN nach: Jetzt wird verriegelt.
	f.fritzAktiv("Handy-Benjamin", "0")
	time.Sleep(600 * time.Millisecond)
	if schloss() != "unlocked" {
		t.Fatal("zu früh verriegelt")
	}
	f.fritzAktiv("Handy-Martina", "0")
	warteBis(t, "aus der Ferne verriegelt", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return schloss() == "lock" && len(texte) == 1 && texte[0] == "Kein ausgewähltes Handy ist mehr im WLAN. HausBlick hat die Haustür verriegelt.|"+strings.Split(texte[0], "|")[1]
	})
	// Ohne VPN gehen alle zusammen: Es bleibt bei einer Meldung mit Knopf.
	f.fritzAktiv("Handy-Benjamin", "1")
	f.fritzAktiv("Handy-Martina", "1")
	p.a.wlan(h, true, "192.168.178.77")
	warteBis(t, "beide da", func() bool { return p.geraet("Handy-Benjamin").Online && p.geraet("Handy-Martina").Online })
	setze("unlocked", "closed")
	mu.Lock()
	texte = nil
	mu.Unlock()
	fritzSperre.Store(true)
	p.a.wlan(h, false, "")
	time.Sleep(700 * time.Millisecond)
	mu.Lock()
	m := strings.Join(texte, "\n")
	mu.Unlock()
	fritzSperre.Store(false)
	if m != "Du bist nicht mehr im WLAN. Ob noch jemand zu Hause ist, lässt sich von unterwegs nicht feststellen. Die Haustür ist nicht verriegelt.|gehen,riegeln" || schloss() != "unlocked" {
		t.Fatal(m, schloss())
	}
	f.fritzAktiv("Handy-Benjamin", "1")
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

func TestFritzAdressen(t *testing.T) {
	alt := fritzErlaubt
	fritzErlaubt = func(ip net.IP) bool { return ip.IsPrivate() }
	defer func() { fritzErlaubt = alt }()
	x := &fritzAdressen{}
	for _, c := range []struct {
		host, eigene, letzt string
		gefunden, soll      []string
	}{
		{"fritz.box", "", "", []string{"192.168.178.1"}, []string{"192.168.178.1"}},
		{"fritz.box", "192.168.178.77", "", []string{"45.76.93.104", "2001:db8::1"}, []string{"192.168.178.1"}},
		{"fritz.box", "10.1.2.3", "192.168.178.1", nil, []string{"192.168.178.1", "10.1.2.1"}},
		{"box.test", "192.168.178.77", "", nil, nil},
		{"192.168.178.1", "10.1.2.3", "10.0.0.1", nil, []string{"192.168.178.1"}},
	} {
		x.eigene, x.letzt = c.eigene, c.letzt
		if l := x.ziele(c.host, c.gefunden); !slices.Equal(l, c.soll) {
			t.Fatalf("%+v: %v", c, l)
		}
	}
}

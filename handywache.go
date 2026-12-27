package main

// Wache der Handy-App: arbeitet ohne Laptop. Solange das Handy im WLAN ist, fragt es die Fritzbox ab.
// Verlässt es das WLAN, entscheidet der letzte Stand der Fritzbox, ob noch jemand zu Hause ist.

import (
	"context"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	vonApp      = make(chan botschaft, 16) // Ereignisse der App: wlan, wach, riegeln
	gehWarte    = 3 * time.Minute          // kurze Funklöcher sind kein Weggehen
	standFrisch = 25 * time.Minute         // die App frischt den Stand auch im Ruhezustand etwa alle 10 Minuten auf
	netzWarte   = 20 * time.Second         // Abstand der Versuche, wenn unterwegs gerade kein Netz da ist
)

type heim struct {
	mu   sync.Mutex
	wlan bool
	ip   string
	lauf int
}

func (h *heim) an() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.wlan }

func (a *app) handyWache() {
	h := &heim{}
	a.fritz.unterwegs = func() bool { return !h.an() }
	a.fritz.luecken = true
	a.fritz.nachricht = func(m Meldung, weg bool) {
		if weg {
			sendeApp(botschaft{Art: "meldungweg", Text: m.ID})
		} else {
			melde(m.ID, m.Text)
		}
	}
	go a.fritz.lauf(context.Background())
	go func() {
		for b := range vonApp {
			switch b.Art {
			case "wlan":
				a.wlan(h, b.Ok, b.Text)
			case "wach": // Bildschirm ging an: Stand auffrischen, solange die Fritzbox erreichbar ist
				a.fritz.wecke()
			case "riegeln":
				go a.riegelKnopf()
			}
		}
	}()
}

// melde zeigt eine Benachrichtigung. Ist die Tür unverriegelt, bekommt sie den Knopf „Verriegeln“.
func melde(id, text string) {
	l := []string{id}
	if strings.Contains(text, "ist nicht verriegelt") {
		l = append(l, "riegeln")
	}
	sendeApp(botschaft{Art: "meldung", Text: text, Liste: l})
}

func (a *app) wlan(h *heim, an bool, ip string) {
	f := a.fritz
	h.mu.Lock()
	war := h.wlan
	h.wlan = an
	if an {
		h.ip = ip
		adressen.setzeEigene(ip)
	}
	ich := h.ip
	if war && !an {
		h.lauf++
	}
	n := h.lauf
	h.mu.Unlock()
	f.mu.Lock()
	zuhause := f.erreicht // nur die eigene Fritzbox besteht die Zertifikatsprüfung
	if an {
		f.misses, f.pause = 0, time.Time{}
	}
	f.fernZeit = time.Time{}
	if f.box != nil {
		f.box.hc.CloseIdleConnections() // alte Leitungen gehören zum vorigen Netz
	}
	f.mu.Unlock()
	f.wecke()
	if !war || an || !zuhause {
		return
	}
	time.AfterFunc(gehWarte, func() {
		h.mu.Lock()
		gilt := h.lauf == n
		h.mu.Unlock()
		if gilt && !a.daheim(h) {
			a.gegangen(h, ich)
		}
	})
}

// daheim: im eigenen WLAN. Ein fremdes WLAN oder der Hotspot im Auto zählt nicht, auch nicht mit VPN nach Hause.
func (a *app) daheim(h *heim) bool {
	h.mu.Lock()
	wlan, ip := h.wlan, h.ip
	h.mu.Unlock()
	f := a.fritz
	f.mu.Lock()
	defer f.mu.Unlock()
	return wlan && f.erreicht && slices.ContainsFunc(f.geraete, func(g Geraet) bool { return g.IP == ip && g.Online })
}

// gegangen läuft, wenn dieses Handy das WLAN verlassen hat. Waren die anderen da schon weg, wird verriegelt. War noch
// jemand da, fragt fern() weiter nach und verriegelt, wenn der Letzte geht. Ist die Fritzbox von unterwegs nicht
// erreichbar, bleibt offen, ob alle zusammen gegangen sind: Dann kommt eine Meldung mit Knopf.
func (a *app) gegangen(h *heim, ip string) {
	f := a.fritz
	f.mu.Lock()
	erreicht := f.erreicht
	frisch := time.Since(f.runde) < standFrisch+gehWarte
	ich := slices.ContainsFunc(f.geraete, func(g Geraet) bool { return g.IP == ip && g.Rolle == "person" })
	andere := slices.ContainsFunc(f.geraete, func(g Geraet) bool { return g.IP != ip && g.Rolle == "person" && g.Online })
	f.mu.Unlock()
	e := loadSettings()
	if (andere && erreicht) || !(e.FritzGehen || e.FritzRiegel) {
		return
	}
	if a.st.get().SBToken != "" {
		for range 24 { // Tiefgarage, Funkloch: bis zu 8 Minuten weiter versuchen
			if _, err := a.tuerStand(); err == nil {
				break
			}
			time.Sleep(netzWarte)
			if a.daheim(h) {
				return
			}
		}
	}
	text := "Du bist nicht mehr im WLAN. "
	if andere {
		text += "Ob noch jemand zu Hause ist, lässt sich von unterwegs nicht feststellen. "
	}
	if l := a.vergessenMit(frisch && ich && !andere && e.FritzRiegel, !andere); len(l) > 0 {
		logf("Meldung beim Weggehen")
		melde("gehen", text+strings.Join(l, " "))
	}
}

/* ---------- Adresse der Fritzbox ---------- */

var adressen fritzAdressen

type fritzAdressen struct {
	mu            sync.Mutex
	eigene, letzt string
}

func (x *fritzAdressen) setzeEigene(ip string) { x.mu.Lock(); x.eigene = ip; x.mu.Unlock() }
func (x *fritzAdressen) gut(ip string)         { x.mu.Lock(); x.letzt = ip; x.mu.Unlock() }

// ziele nennt die Adressen in der Reihenfolge, in der sie versucht werden. Mit privatem DNS oder über VPN führt
// „fritz.box“ oft ins Internet; dann helfen die zuletzt gute Adresse und die übliche Adresse des Routers im eigenen Netz.
func (x *fritzAdressen) ziele(host string, gefunden []string) (l []string) {
	if net.ParseIP(host) != nil {
		return []string{host}
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	dazu := func(s string) {
		if ip := net.ParseIP(s); ip != nil && ip.To4() != nil && fritzErlaubt(ip) && !slices.Contains(l, s) {
			l = append(l, s)
		}
	}
	for _, s := range gefunden {
		dazu(s)
	}
	dazu(x.letzt)
	if ip := net.ParseIP(x.eigene).To4(); ip != nil && strings.EqualFold(host, "fritz.box") {
		dazu(net.IPv4(ip[0], ip[1], ip[2], 1).String())
	}
	return
}

// riegelKnopf gehört zum Knopf in der Benachrichtigung.
func (a *app) riegelKnopf() {
	st, err := a.tuerStand()
	switch {
	case err != nil:
		melde("gehen", "Das Türschloss ist nicht erreichbar. Versuch es in der App.")
	case st.Tuer == "offen" && loadSettings().Tuersensor:
		melde("gehen", "Die Haustür steht offen und lässt sich so nicht verriegeln.")
	case st.Zustand == "zu" || a.riegelVor():
		melde("gehen", "Die Haustür ist verriegelt.")
	default:
		melde("gehen", "Das Schloss meldet nicht „verriegelt“. Sieh in der App nach.")
	}
}

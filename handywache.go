package main

// Wache der Handy-App: arbeitet ohne Laptop. Solange das Handy im WLAN ist, fragt es die Fritzbox ab.
// Verlässt es das WLAN, entscheidet der letzte Stand der Fritzbox, ob noch jemand zu Hause ist.

import (
	"context"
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
	a.fritz.darf = h.an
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
	}
	ich := h.ip
	if war && !an {
		h.lauf++
	}
	n := h.lauf
	h.mu.Unlock()
	f.mu.Lock()
	zuhause := f.erreicht // nur die eigene Fritzbox besteht die Zertifikatsprüfung, fremde WLANs zählen also nicht
	f.mu.Unlock()
	if an {
		f.mu.Lock()
		f.misses, f.pause = 0, time.Time{}
		f.mu.Unlock()
	} else {
		f.getrennt()
	}
	f.wecke()
	if !war || an || !zuhause {
		return
	}
	time.AfterFunc(gehWarte, func() {
		h.mu.Lock()
		gilt := h.lauf == n
		h.mu.Unlock()
		f.mu.Lock()
		gilt = gilt && !f.erreicht
		f.mu.Unlock()
		if gilt {
			a.gegangen(ich)
		}
	})
}

// gegangen: Ist nach dem letzten Stand noch ein ausgewähltes Handy zu Hause, passiert nichts. Selbst verriegelt wird
// nur, wenn der Stand frisch ist und dieses Handy ausgewählt ist; sonst kommt eine Meldung mit Knopf.
func (a *app) gegangen(ip string) {
	f := a.fritz
	f.mu.Lock()
	frisch := time.Since(f.runde) < standFrisch+gehWarte
	ich := slices.ContainsFunc(f.geraete, func(g Geraet) bool { return g.IP == ip && g.Rolle == "person" })
	andere := slices.ContainsFunc(f.geraete, func(g Geraet) bool { return g.IP != ip && g.Rolle == "person" && g.Online })
	f.mu.Unlock()
	e := loadSettings()
	if (frisch && andere) || !(e.FritzGehen || e.FritzRiegel) {
		return
	}
	if a.st.get().SBToken != "" {
		for range 24 { // Tiefgarage, Funkloch: bis zu 8 Minuten weiter versuchen
			if _, err := a.tuerStand(); err == nil {
				break
			}
			time.Sleep(netzWarte)
			f.mu.Lock()
			zurueck := f.erreicht
			f.mu.Unlock()
			if zurueck {
				return
			}
		}
	}
	if l := a.vergessenMit(frisch && ich && e.FritzRiegel); len(l) > 0 {
		logf("Meldung beim Weggehen")
		melde("gehen", "Du bist nicht mehr im WLAN. "+strings.Join(l, " "))
	}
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

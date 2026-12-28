package main

// Tür geht auf: 20 Sekunden Livebild der Türklingel. SwitchBot meldet das nicht von selbst, deshalb fragt
// HausBlick den Türsensor ab. Erlaubt sind 10.000 Abfragen am Tag; 15 s Takt sind 5.760.

import (
	"context"
	"maps"
	"strings"
	"time"
)

var (
	taktTuer      = 15 * time.Second
	taktTuerFlink = 3 * time.Second // kurz nach Klingeln, Bewegung an der Klingel oder Entriegeln
	tuerAlt       = 2 * time.Minute // längere Lücke (Laptop schlief): nur neuer Ausgangsstand
)

// tuerFlink fragt die nächste Minute häufiger ab, weil die Tür wahrscheinlich gleich aufgeht.
func (a *app) tuerFlink() {
	a.mu.Lock()
	a.flinkBis = time.Now().Add(time.Minute)
	a.mu.Unlock()
}

func (a *app) tuerWacht() bool {
	g := a.st.get()
	return !istHandy && loadSettings().tuerLive() && g.SBToken != "" && g.Blink != nil
}

func (a *app) tuerLauf(ctx context.Context) {
	var vorher, letzterF string
	var zuletzt, pause time.Time
	for {
		switch {
		case !a.tuerWacht():
			vorher = ""
		case time.Now().After(pause):
			st, err := a.tuerStand()
			f := ""
			if err != nil {
				f = err.Error()
				pause = time.Now().Add(time.Minute)
				if strings.Contains(f, "Tageslimit") {
					pause = time.Now().Add(30 * time.Minute)
				}
				if f != letzterF {
					logf("Türsensor: %v", err)
				}
			} else if st.Tuer != "" {
				if st.Tuer == "offen" && vorher == "zu" && time.Since(zuletzt) < tuerAlt {
					a.tuerGeoeffnet()
				}
				vorher, zuletzt = st.Tuer, time.Now()
			}
			letzterF = f
		}
		a.mu.Lock()
		takt := taktTuer
		if time.Now().Before(a.flinkBis) {
			takt = taktTuerFlink
		}
		a.mu.Unlock()
		// In kleinen Schritten warten, damit ein Klingeln den langen Takt sofort abkürzt.
		for ende := time.Now().Add(takt); time.Now().Before(ende); {
			select {
			case <-ctx.Done():
				return
			case <-time.After(min(time.Second, takt)):
			}
			a.mu.Lock()
			if f := time.Now().Add(taktTuerFlink); time.Now().Before(a.flinkBis) && ende.After(f) {
				ende = f
			}
			a.mu.Unlock()
		}
	}
}

// tuerStand fragt das erste Türschloss ab und merkt sich die Antwort für die Oberfläche.
func (a *app) tuerStand() (Status, error) {
	l, err := a.schloesser()
	if err != nil || len(l) == 0 {
		return Status{}, err
	}
	g := a.st.get()
	st, err := a.sb.status(g.SBToken, g.SBSecret, l[0].ID)
	if err == nil {
		a.mu.Lock()
		a.standID, a.stand, a.standZeit = l[0].ID, st, time.Now()
		a.mu.Unlock()
	}
	return st, err
}

func (a *app) tuerGeoeffnet() {
	k := a.klingelKamera()
	if k == nil {
		logf("Tür geöffnet, aber die Türklingel an der Haustür ist nicht bekannt (Einstellungen)")
		return
	}
	logf("Tür geöffnet: Livebild der Türklingel")
	a.bewegung(Bewegung{ID: k.ID, Name: k.Name, Zeit: time.Now(), Tuer: true})
}

// klingelKamera ist die Türklingel an der Haustür. Hängen mehrere im Konto (etwa eine alte im Keller), zählt die
// Auswahl in den Einstellungen, dann der Name, dann die, bei der zuletzt etwas los war. Geraten wird nicht.
func (a *app) klingelKamera() *Kamera {
	cams, err := a.blink.kameras(false)
	if err != nil {
		return nil
	}
	a.waechter.mu.Lock()
	ereignis := maps.Clone(a.waechter.ereignis)
	a.waechter.mu.Unlock()
	return haustuerKlingel(cams, loadSettings().Haustuer, ereignis)
}

func haustuerKlingel(cams []Kamera, wahl string, ereignis map[string]time.Time) *Kamera {
	var l []*Kamera
	for i := range cams {
		if cams[i].Art == "doorbell" {
			l = append(l, &cams[i])
		}
	}
	if len(l) == 1 {
		return l[0]
	}
	for _, k := range l {
		if k.ID == wahl {
			return k
		}
	}
	for _, wort := range []string{"haust", "eingang", "klingel", "tür", "tuer", "door"} {
		var t *Kamera
		for _, k := range l {
			if strings.Contains(strings.ToLower(k.Name), wort) && (t == nil || k.Online && !t.Online) {
				t = k
			}
		}
		if t != nil {
			return t
		}
	}
	for _, art := range []string{"k", ""} { // erst Klingeln, dann Bewegung
		var t *Kamera
		var z time.Time
		for _, k := range l {
			if e := ereignis[art+k.ID]; e.After(z) {
				t, z = k, e
			}
		}
		if t != nil {
			return t
		}
	}
	return nil
}

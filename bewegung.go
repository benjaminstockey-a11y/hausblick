package main

// Bewegungsalarm: Blink schickt eigenen Programmen keine Meldungen. HausBlick fragt deshalb regelmäßig
// nach neuen Einträgen in der Aufnahmeliste (Blink-Cloud oder USB-Speicher am Sync-Modul).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	taktCloud = 30 * time.Second // ohne Push; Blink sperrt Konten, die zu oft abfragen
	taktPush  = time.Minute      // mit Push ist die Abfrage nur noch Reserve
	taktLokal = time.Minute
)

const frisch = 2 * time.Minute // ältere Aufnahmen (z. B. nach dem Aufwachen des Laptops) lösen nichts mehr aus

type Bewegung struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Zeit    time.Time `json:"zeit"`
	Klingel bool      `json:"klingel"` // Klingelknopf gedrückt, nicht nur Bewegung
	Tuer    bool      `json:"tuer"`    // Haustür wurde geöffnet
}

type Waechter struct {
	push      func() bool          // Push-Verbindung steht
	ereignis  map[string]time.Time // zuletzt gemeldet je Kamera, "k" davor = Klingeln
	b         *Blink
	mu        sync.Mutex
	gesehen   map[string]time.Time
	quelleDa  map[string]bool         // Quelle schon einmal gelesen; der erste Abruf ist nur der Ausgangsstand
	liveZeit  map[string][2]time.Time // letztes eigenes Livebild je Kamera: Beginn, Ende
	melden    func(Bewegung)
	lokalNach time.Time
	pause     time.Time
	letzterF  string
}

func newWaechter(b *Blink, melden func(Bewegung)) *Waechter {
	return &Waechter{b: b, push: func() bool { return false }, ereignis: map[string]time.Time{}, melden: melden, gesehen: map[string]time.Time{}, quelleDa: map[string]bool{}, liveZeit: map[string][2]time.Time{}}
}

func (w *Waechter) live(id string, beginn, ende time.Time) {
	w.mu.Lock()
	w.liveZeit[id] = [2]time.Time{beginn, ende}
	w.mu.Unlock()
}

func (w *Waechter) lauf(ctx context.Context, an func() bool) {
	for {
		takt := taktCloud
		if w.push() {
			takt = taktPush
		}
		if an() && time.Now().After(w.pause) {
			w.runde(ctx)
		} else if !an() { // nach dem Einschalten wieder mit frischem Ausgangsstand beginnen
			w.quelleDa = map[string]bool{}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(takt):
		}
	}
}

func (w *Waechter) runde(ctx context.Context) {
	fehler := func(err error) {
		if err != nil && err.Error() != w.letzterF && !errors.Is(err, errAbgemeldet) {
			logf("Bewegungsabfrage: %v", err)
		}
		w.letzterF = ""
		if err != nil {
			w.letzterF = err.Error()
		}
	}
	cams, err := w.b.kameras(false)
	if err != nil {
		fehler(err)
		return
	}
	err = w.cloud(ctx, cams)
	if time.Now().After(w.lokalNach) {
		w.lokalNach = time.Now().Add(taktLokal)
		for _, m := range w.b.syncModule() {
			if e := w.lokal(ctx, m, cams); e != nil && err == nil {
				err = e
			}
		}
	}
	fehler(err)
	for k, z := range w.gesehen {
		if time.Since(z) > 24*time.Hour {
			delete(w.gesehen, k)
		}
	}
}

func (w *Waechter) cloud(ctx context.Context, cams []Kamera) error {
	seit := time.Now().Add(-10 * time.Minute).UTC().Format("2006-01-02T15:04:05-0700")
	body, code, err := w.b.call(ctx, "POST", "/api/v4/accounts/{acc}/media?"+neturl.Values{"start_time": {seit}}.Encode(), nil)
	if err != nil {
		return err
	}
	if code == http.StatusTooManyRequests {
		w.pause = time.Now().Add(5 * time.Minute)
		return errors.New("Blink bremst die Abfragen, 5 Minuten Pause")
	}
	if code != 200 {
		return fmt.Errorf("Aufnahmeliste nicht lesbar (Code %d)", code)
	}
	var j struct {
		Media []struct {
			ID       json.RawMessage `json:"id"`
			Created  time.Time       `json:"created_at"`
			DeviceID int64           `json:"device_id"`
			Name     string          `json:"device_name"`
			Network  int64           `json:"network_id"`
			Source   string          `json:"source"`
			Laenge   float64         `json:"clip_length"`
		} `json:"media"`
	}
	if err := json.Unmarshal(body, &j); err != nil {
		return fmt.Errorf("Aufnahmeliste nicht lesbar: %v", err)
	}
	for _, m := range j.Media {
		s := strings.ToLower(m.Source)
		klingel := strings.Contains(s, "button") || strings.Contains(s, "press")
		if s == "liveview" || s == "snapshot" {
			continue // selbst ausgelöst, keine Bewegung
		}
		for _, k := range cams {
			if k.Name == m.Name && (m.Network == 0 || m.Network == k.Netz) && (m.DeviceID == 0 || m.DeviceID == k.rawID) {
				if k.Art == "doorbell" {
					if _, da := w.gesehen["c"+s+string(m.ID)]; !da {
						logf("Türklingel: neuer Eintrag, Auslöser %q", m.Source)
					}
				}
				w.pruefe("c"+s+string(m.ID), "cloud", k, m.Created, time.Duration(m.Laenge*float64(time.Second)), klingel)
				break
			}
		}
	}
	w.quelleDa["cloud"] = true
	return nil
}

func nurZeichen(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			return r
		}
		return -1
	}, s)
}

// lokal liest die Aufnahmeliste vom USB-Speicher eines Sync-Moduls.
func (w *Waechter) lokal(ctx context.Context, m syncModul, cams []Kamera) error {
	p := fmt.Sprintf("/api/v1/accounts/{acc}/networks/%d/sync_modules/%d/local_storage/manifest/request", m.Netz, m.ID)
	body, code, err := w.b.call(ctx, "POST", p, nil)
	if err != nil {
		return err
	}
	var auftrag struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(body, &auftrag)
	if auftrag.ID == 0 {
		return fmt.Errorf("USB-Speicher am Sync-Modul nicht lesbar (Code %d)", code)
	}
	var j struct {
		Clips []struct {
			Camera  string    `json:"camera_name"`
			Created time.Time `json:"created_at"`
		} `json:"clips"`
	}
	for i := 0; i < 5; i++ {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Duration(i+1) * time.Second):
		}
		if body, code, err = w.b.call(ctx, "GET", fmt.Sprintf("%s/%d", p, auftrag.ID), nil); err != nil {
			return err
		}
		if err = json.Unmarshal(body, &j); err == nil && j.Clips != nil {
			break
		}
	}
	if j.Clips == nil {
		return fmt.Errorf("USB-Speicher am Sync-Modul antwortet nicht (Code %d)", code)
	}
	quelle := fmt.Sprint("lokal", m.ID)
	for _, c := range j.Clips {
		if time.Since(c.Created) > 10*time.Minute {
			continue
		}
		for _, k := range cams {
			if k.Netz == m.Netz && nurZeichen(k.Name) == nurZeichen(c.Camera) {
				w.pruefe(fmt.Sprint("l", k.ID, c.Created.Unix()), quelle, k, c.Created, 0, false)
				break
			}
		}
	}
	w.quelleDa[quelle] = true
	return nil
}

func (w *Waechter) pruefe(key, quelle string, k Kamera, zeit time.Time, laenge time.Duration, klingel bool) {
	if _, da := w.gesehen[key]; da {
		return
	}
	w.gesehen[key] = time.Now()
	alter := time.Since(zeit.Add(laenge))
	if !w.quelleDa[quelle] || alter > frisch {
		return
	}
	w.mu.Lock()
	l, hatte := w.liveZeit[k.ID]
	w.mu.Unlock()
	// Auch das eigene Livebild kann eine Aufnahme erzeugen – sonst löst es sich immer wieder selbst aus.
	if !klingel && hatte && zeit.After(l[0].Add(-5*time.Second)) && (l[1].IsZero() || zeit.Before(l[1].Add(10*time.Second))) {
		return
	}
	was := "Bewegung"
	if klingel {
		was = "Klingeln"
	}
	if !w.neu(k.ID, zeit, klingel) {
		return
	}
	logf("%s: Modell %s, Quelle %s, gemeldet %.0f s nach Beginn", was, k.Typ, quelle, time.Since(zeit).Seconds())
	w.melden(Bewegung{ID: k.ID, Name: k.Name, Zeit: zeit, Klingel: klingel})
}

// neu verhindert, dass dasselbe Ereignis zweimal kommt (Push und Abfrage) und dass die Bewegung,
// die zum Klingeln gehört, die Klingel-Anzeige überschreibt.
func (w *Waechter) neu(id string, zeit time.Time, klingel bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	nah := func(k string, d time.Duration) bool {
		l, da := w.ereignis[k]
		return da && zeit.Sub(l).Abs() < d
	}
	if klingel {
		if nah("k"+id, 20*time.Second) {
			return false
		}
		w.ereignis["k"+id] = zeit
		return true
	}
	if nah(id, 30*time.Second) || nah("k"+id, time.Minute) {
		return false
	}
	w.ereignis[id] = zeit
	return true
}

// vonPush ordnet eine Push-Nachricht einer Kamera zu und meldet sie.
func (w *Waechter) vonPush(kamera, netz, name string, zeit time.Time, klingel bool) {
	if time.Since(zeit) > frisch {
		return // nachgereichte alte Nachricht
	}
	cams, err := w.b.kameras(false)
	if err != nil {
		logf("Push ohne Kameraliste: %v", err)
		return
	}
	var treffer *Kamera
	for i, k := range cams {
		if netz != "" && netz != fmt.Sprint(k.Netz) {
			continue
		}
		if (kamera != "" && kamera == fmt.Sprint(k.rawID) && (!klingel || k.Art == "doorbell")) || (kamera == "" && name != "" && name == k.Name) {
			treffer = &cams[i]
			break
		}
	}
	if treffer == nil {
		logf("Push: Kamera nicht zugeordnet")
		return
	}
	w.mu.Lock()
	l, hatte := w.liveZeit[treffer.ID]
	w.mu.Unlock()
	if !klingel && hatte && zeit.After(l[0].Add(-5*time.Second)) && (l[1].IsZero() || zeit.Before(l[1].Add(10*time.Second))) {
		return
	}
	if !w.neu(treffer.ID, zeit, klingel) {
		return
	}
	logf("Push gemeldet: Modell %s, Klingeln %v, %.0f s nach dem Ereignis", treffer.Typ, klingel, time.Since(zeit).Seconds())
	w.melden(Bewegung{ID: treffer.ID, Name: treffer.Name, Zeit: zeit, Klingel: klingel})
}

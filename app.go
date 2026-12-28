package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	neturl "net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed all:web
var webFS embed.FS

type app struct {
	srv         *http.Server
	st          *Store
	blink       *Blink
	sb          *SwitchBot
	key         string // Schlüssel dieser Sitzung, steckt nur in der eigenen Oberfläche
	mu          sync.Mutex
	clients     int
	hadOne      bool
	lives       map[string]*Live
	tuer        []Schloss
	started     time.Time
	quit        chan struct{}
	waechter    *Waechter
	push        *Push
	fritz       *Fritz
	geoeffnet   time.Time // zuletzt von selbst ein Fenster geöffnet
	startGeheim string    // nur Handy: Zugang zur Oberfläche
	hoerer      map[chan Bewegung]bool
	flinkBis    time.Time // bis dahin den Türsensor häufiger abfragen
	standID     string    // letzte Antwort des Türschlosses
	stand       Status
	standZeit   time.Time
	once        sync.Once
}

func url() string { return fmt.Sprintf("http://127.0.0.1:%d/", Port) }

func newApp() *app {
	st := loadStore()
	a := &app{st: st, blink: newBlink(st), sb: &SwitchBot{&http.Client{Timeout: 20 * time.Second}}, key: uuid4(),
		lives: map[string]*Live{}, started: time.Now(), quit: make(chan struct{}), hoerer: map[chan Bewegung]bool{}}
	a.waechter = newWaechter(a.blink, a.bewegung)
	a.push = newPush(st, a.waechter)
	a.waechter.push = a.push.istVerbunden
	a.fritz = newFritz(st, a.zeigen)
	a.fritz.offenes = a.vergessen
	return a
}

func runApp(relaunch, still bool) {
	cleanupOld()
	devStart()
	ln, mine := listenOwn(relaunch)
	if ln == nil {
		if mine {
			if !still {
				openWindow(url())
				fensterAbwarten()
			}
			return
		}
		fail("Das Programm konnte nicht gestartet werden (kein freier Anschluss).")
		return
	}
	logf("HausBlick %s gestartet", Version)
	if relaunch {
		registerUninstall() // neue Versionsnummer in „Apps & Features“
	}
	a := newApp()
	a.srv = &http.Server{Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second}
	go a.srv.Serve(ln)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.waechter.lauf(ctx, func() bool { return loadSettings().wacht() && a.st.get().Blink != nil })
	go a.tuerLauf(ctx)
	go a.push.lauf(ctx, func() bool { return loadSettings().wacht() })
	go a.fritz.lauf(ctx)
	if !relaunch && !still { // nach einem Update lädt sich das offene Fenster selbst neu
		openWindow(url())
	}
	a.watchLifetime()
}

func (a *app) stop() { a.once.Do(func() { close(a.quit) }) }

// watchLifetime beendet das Programm, wenn 90 Sekunden lang kein Fenster mehr verbunden war.
func (a *app) watchLifetime() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	ohne := 0
	for {
		select {
		case <-a.quit:
			a.shutdown()
			return
		case <-t.C:
			a.mu.Lock()
			if a.clients == 0 && a.hadOne {
				ohne++
			} else {
				ohne = 0
			}
			bleibt := loadSettings()
			ende := ohne >= 90 || (!a.hadOne && time.Since(a.started) > 5*time.Minute)
			a.mu.Unlock()
			if ende && !(bleibt.Hintergrund && (bleibt.wacht() || bleibt.tuerLive() || a.fritz.an())) {
				a.shutdown()
				return
			}
		}
	}
}

func (a *app) shutdown() {
	a.mu.Lock()
	var wg sync.WaitGroup
	for _, l := range a.lives {
		wg.Add(1)
		go func() { defer wg.Done(); l.close() }()
	}
	a.mu.Unlock()
	wg.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = a.srv.Shutdown(ctx)
}

/* ---------- Wege ---------- */

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	static := http.FileServer(http.FS(sub))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; media-src 'self' blob:; worker-src 'self' blob:; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			if !a.darfStarten(r) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			b, _ := fs.ReadFile(sub, "index.html")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, strings.Replace(string(b), "{{KEY}}", a.key, 1))
			return
		}
		static.ServeHTTP(w, r)
	})
	if a.startGeheim == "" { // auf dem Handy steuert die App den Kern, nicht das Netz
		mux.HandleFunc("GET /api/owner", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, ownerToken()) })
		mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
			go func() { time.Sleep(200 * time.Millisecond); a.stop() }()
		})
	}
	a.handyWege(mux)
	a.fritzWege(mux)
	a.gesichtWege(mux)
	mux.HandleFunc("GET /api/alive", a.mit(a.handleAlive))
	mux.HandleFunc("GET /api/stand", a.json(func(r *http.Request) (any, error) {
		g := a.st.get()
		email := ""
		if g.Blink != nil {
			email = g.Blink.Email
		}
		return map[string]any{"handy": istHandy, "version": Version, "updates": RepoOwner != "", "blink": g.Blink != nil, "email": email,
			"switchbot": g.SBToken != "", "push": a.push.stand(), "fritz": a.fritz.an(), "finger": g.Finger, "einstellungen": loadSettings()}, nil
	}))
	mux.HandleFunc("POST /api/einstellungen", a.json(func(r *http.Request) (any, error) {
		var e Einstellungen
		if err := lese(r, &e); err != nil {
			return nil, err
		}
		alt := loadSettings()
		if err := saveSettings(e); err != nil {
			return nil, errors.New("Die Einstellung konnte nicht gespeichert werden.")
		}
		if alt.Hintergrund != e.Hintergrund {
			if err := autostart(e.Hintergrund); err != nil {
				logf("Autostart ändern: %v", err)
				_ = saveSettings(alt)
				return nil, errors.New("Der Start mit Windows konnte nicht geändert werden.")
			}
		}
		return nil, nil
	}))

	// Blink
	mux.HandleFunc("POST /api/blink/login", a.json(func(r *http.Request) (any, error) {
		var q struct{ Email, Passwort string }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		if q.Email = strings.TrimSpace(q.Email); q.Email == "" || q.Passwort == "" {
			return nil, errors.New("E-Mail und Passwort eingeben.")
		}
		err := a.blink.login(q.Email, q.Passwort)
		if errors.Is(err, errCode) {
			return map[string]bool{"code": true}, nil
		}
		return map[string]bool{"code": false}, err
	}))
	mux.HandleFunc("POST /api/blink/code", a.json(func(r *http.Request) (any, error) {
		var q struct{ Code string }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		return nil, a.blink.confirm(strings.TrimSpace(q.Code))
	}))
	mux.HandleFunc("POST /api/blink/abmelden", a.json(func(r *http.Request) (any, error) {
		if err := a.push.abmelden(); err != nil {
			return nil, err
		}
		return nil, a.blink.logout()
	}))
	mux.HandleFunc("GET /api/kameras", a.json(func(r *http.Request) (any, error) {
		cams, err := a.blink.kameras(r.URL.Query().Get("frisch") == "1")
		if err != nil {
			return nil, err
		}
		cams = slices.Clone(cams)
		if t := a.klingelKamera(); t != nil {
			for i := range cams {
				cams[i].Haustuer = cams[i].ID == t.ID
			}
		}
		return cams, nil
	}))
	mux.HandleFunc("GET /api/systeme", a.json(func(r *http.Request) (any, error) { return a.blink.systeme() }))
	mux.HandleFunc("POST /api/systeme/scharf", a.json(func(r *http.Request) (any, error) { return nil, a.blink.schaerfe(r.Context(), true) }))
	mux.HandleFunc("POST /api/systeme/unscharf", a.json(func(r *http.Request) (any, error) {
		var q struct {
			Pin    string
			Finger bool
		}
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		if len(a.st.get().PinHash) > 0 { // Alarm abschalten ist so heikel wie Entriegeln
			if err := a.bestaetige(r, q.Finger, q.Pin, "HausBlick: Blink unscharf schalten"); err != nil {
				return nil, err
			}
		}
		return nil, a.blink.schaerfe(r.Context(), false)
	}))
	mux.HandleFunc("GET /api/push", a.json(func(r *http.Request) (any, error) { return a.push.stand(), nil }))
	mux.HandleFunc("POST /api/push/seite", a.json(func(r *http.Request) (any, error) {
		if a.st.get().Blink == nil {
			return nil, errAbgemeldet
		}
		return nil, browserOeffnen(a.push.beginn())
	}))
	mux.HandleFunc("POST /api/push/adresse", a.json(func(r *http.Request) (any, error) {
		var q struct{ Adresse string }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		return nil, a.push.abschluss(q.Adresse)
	}))
	mux.HandleFunc("POST /api/push/trennen", a.json(func(r *http.Request) (any, error) { return nil, a.push.abmelden() }))
	mux.HandleFunc("POST /api/kamera/bild", a.json(func(r *http.Request) (any, error) {
		k, err := a.blink.kamera(r.URL.Query().Get("id"))
		if err != nil {
			return nil, err
		}
		return nil, a.blink.snap(r.Context(), k)
	}))
	mux.HandleFunc("GET /api/kamera/standbild", a.mit(a.handleThumb))
	mux.HandleFunc("POST /api/live/start", a.json(a.liveStart))
	mux.HandleFunc("GET /api/live/strom", a.mit(a.liveStrom))

	// Haustür
	mux.HandleFunc("POST /api/tuer/verbinden", a.json(a.tuerVerbinden))
	mux.HandleFunc("POST /api/tuer/trennen", a.json(func(r *http.Request) (any, error) {
		a.setTuer(nil)
		return nil, a.st.update(func(g *Geheim) { g.SBToken, g.SBSecret, g.PinHash, g.PinSalt, g.Finger = "", "", nil, nil, false })
	}))
	mux.HandleFunc("POST /api/tuer/pin", a.json(func(r *http.Request) (any, error) {
		var q struct{ Alt, Neu string }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		if err := a.st.checkPin(q.Alt); err != nil {
			return nil, err
		}
		return nil, a.st.setPin(q.Neu)
	}))
	mux.HandleFunc("GET /api/finger", a.json(func(r *http.Request) (any, error) {
		i := fingerStand()
		i.An = a.st.get().Finger
		return i, nil
	}))
	mux.HandleFunc("POST /api/finger", a.json(a.fingerSchalten))
	mux.HandleFunc("GET /api/tuer", a.json(func(r *http.Request) (any, error) { return a.schloesser() }))
	mux.HandleFunc("GET /api/tuer/status", a.json(func(r *http.Request) (any, error) {
		id, err := a.schlossID(r.URL.Query().Get("id"))
		if err != nil {
			return nil, err
		}
		// Die regelmäßige Abfrage der Oberfläche nimmt den Stand des Türwächters mit, das schont das Tageslimit.
		if r.URL.Query().Has("reicht") {
			a.mu.Lock()
			st, da := a.stand, a.standID == id && time.Since(a.standZeit) < taktTuer+5*time.Second
			a.mu.Unlock()
			if da {
				return st, nil
			}
		}
		g := a.st.get()
		return a.sb.status(g.SBToken, g.SBSecret, id)
	}))
	mux.HandleFunc("POST /api/tuer/verriegeln", a.json(func(r *http.Request) (any, error) { return a.tuerBefehl(r, "lock") }))
	mux.HandleFunc("POST /api/tuer/entriegeln", a.json(func(r *http.Request) (any, error) { return a.tuerBefehl(r, "unlock") }))

	mux.HandleFunc("GET /api/protokoll", a.mit(func(w http.ResponseWriter, r *http.Request) {
		b, _ := os.ReadFile(logPath())
		if len(b) > 40<<10 {
			b = b[len(b)-40<<10:]
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(b)
	}))
	mux.HandleFunc("GET /api/update/pruefen", a.json(func(r *http.Request) (any, error) {
		rel, err := fetchLatest()
		if err != nil {
			return nil, err
		}
		return map[string]any{"neu": newer(rel.Version, Version), "version": rel.Version, "text": rel.Notes}, nil
	}))
	mux.HandleFunc("POST /api/update/einspielen", a.json(a.updateApply))
	return guard(mux)
}

// guard lässt nur Anfragen an die eigene Adresse und von der eigenen Seite zu.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o := r.Header.Get("Origin")
		if r.Host != fmt.Sprintf("127.0.0.1:%d", Port) || (o != "" && o != strings.TrimSuffix(url(), "/")) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// mit verlangt den Sitzungsschlüssel, den nur die eigene Oberfläche kennt.
func (a *app) mit(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != a.key && r.URL.Query().Get("key") != a.key {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func (a *app) json(f func(*http.Request) (any, error)) http.HandlerFunc {
	return a.mit(func(w http.ResponseWriter, r *http.Request) {
		v, err := f(r)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "fehler": err.Error(), "abgemeldet": errors.Is(err, errAbgemeldet)})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "daten": v})
	})
}

func lese(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10)).Decode(v); err != nil {
		return errors.New("Die Eingabe ist nicht lesbar.")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func (a *app) handleAlive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	neu := make(chan Bewegung, 8)
	a.mu.Lock()
	a.clients++
	a.hadOne = true
	a.hoerer[neu] = true
	a.mu.Unlock()
	netz := make(chan bool, 1)
	a.fritz.mu.Lock()
	a.fritz.hoerer[netz] = true
	a.fritz.mu.Unlock()
	defer func() { a.fritz.mu.Lock(); delete(a.fritz.hoerer, netz); a.fritz.mu.Unlock() }()
	defer func() { a.mu.Lock(); a.clients--; delete(a.hoerer, neu); a.mu.Unlock() }()
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	text := ": da\n\n"
	for {
		if _, err := fmt.Fprint(w, text); err != nil {
			return
		}
		text = ": da\n\n"
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-a.quit:
			return
		case b := <-neu:
			j, _ := json.Marshal(b)
			text = "event: bewegung\ndata: " + string(j) + "\n\n"
		case <-netz:
			text = "event: netz\ndata: 1\n\n"
		case <-t.C:
		}
	}
}

// bewegung zeigt eine erkannte Bewegung an: im offenen Fenster, sonst in einem neuen.
func (a *app) bewegung(b Bewegung) {
	if k := a.klingelKamera(); !b.Tuer && k != nil && k.ID == b.ID {
		a.tuerFlink()
	}
	if e := loadSettings(); b.Tuer {
		// eigene Einstellung, schon geprüft
	} else if (b.Klingel && !e.Klingel) || (!b.Klingel && (!e.Bewegung || slices.Contains(e.Stumm, b.ID))) {
		return
	}
	a.mu.Lock()
	offen := len(a.hoerer) > 0
	for h := range a.hoerer {
		select {
		case h <- b:
		default:
		}
	}
	a.mu.Unlock()
	if offen {
		fensterZeigen()
		return
	}
	q := neturl.Values{"bewegung": {b.ID}, "zeit": {b.Zeit.UTC().Format(time.RFC3339)}}
	if b.Klingel {
		q.Set("klingel", "1")
	}
	if b.Tuer {
		q.Set("tuer", "1")
	}
	openWindow(url() + "?" + q.Encode())
}

/* ---------- Kameras ---------- */

func (a *app) handleThumb(w http.ResponseWriter, r *http.Request) {
	k, err := a.blink.kamera(r.URL.Query().Get("id"))
	if err == nil && k.Thumb == "" {
		err = errors.New("kein Bild")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	b, code, err := a.blink.call(r.Context(), "GET", k.Thumb, nil)
	if err != nil || code != 200 || !strings.HasPrefix(http.DetectContentType(b), "image/") {
		logf("Standbild nicht geladen (Code %d)", code)
		http.Error(w, "kein Bild", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(b))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write(b)
}

func (a *app) liveStart(r *http.Request) (any, error) {
	k, err := a.blink.kamera(r.URL.Query().Get("id"))
	if err != nil {
		return nil, err
	}
	l, err := a.blink.startLive(k)
	if err != nil {
		return nil, err
	}
	if r.Context().Err() != nil { // Fenster hat inzwischen abgebrochen
		go l.close()
		return nil, r.Context().Err()
	}
	a.mu.Lock()
	a.lives[l.ID] = l
	a.mu.Unlock()
	a.waechter.live(k.ID, l.started, time.Time{})
	time.AfterFunc(15*time.Second, func() { // nie abgeholt → wieder schließen
		a.mu.Lock()
		c := l.claimed
		a.mu.Unlock()
		if !c {
			a.liveEnde(l)
		}
	})
	return map[string]string{"id": l.ID}, nil
}

func (a *app) liveEnde(l *Live) {
	l.close()
	a.waechter.live(l.k.ID, l.started, time.Now())
	a.mu.Lock()
	delete(a.lives, l.ID)
	a.mu.Unlock()
}

func (a *app) liveStrom(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	l := a.lives[r.URL.Query().Get("id")]
	ok := l != nil && !l.claimed
	if ok {
		l.claimed = true
	}
	a.mu.Unlock()
	if !ok {
		http.Error(w, "beendet", http.StatusGone)
		return
	}
	defer a.liveEnde(l)
	stop := context.AfterFunc(r.Context(), l.cancel)
	defer stop()
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	n, err := l.pump(w, w.(http.Flusher).Flush)
	logf("Livebild beendet nach %.0f s, %d KB (%v)", time.Since(l.started).Seconds(), n>>10, err)
}

/* ---------- Haustür ---------- */

func (a *app) setTuer(l []Schloss) { a.mu.Lock(); a.tuer = l; a.mu.Unlock() }

func (a *app) schloesser() ([]Schloss, error) {
	a.mu.Lock()
	l := a.tuer
	a.mu.Unlock()
	if l != nil {
		return l, nil
	}
	g := a.st.get()
	if g.SBToken == "" {
		return nil, errors.New("SwitchBot ist nicht verbunden.")
	}
	l, err := a.sb.schloesser(g.SBToken, g.SBSecret)
	if err == nil {
		a.setTuer(l)
	}
	return l, err
}

func (a *app) schlossID(id string) (string, error) {
	l, err := a.schloesser()
	if err != nil {
		return "", err
	}
	for _, s := range l {
		if s.ID == id {
			return id, nil
		}
	}
	return "", errors.New("Dieses Türschloss gibt es nicht.")
}

func (a *app) tuerVerbinden(r *http.Request) (any, error) {
	var q struct{ Token, Secret, Pin string }
	if err := lese(r, &q); err != nil {
		return nil, err
	}
	q.Token, q.Secret = strings.TrimSpace(q.Token), strings.TrimSpace(q.Secret)
	if q.Token == "" || q.Secret == "" {
		return nil, errors.New("Token und Secret eingeben.")
	}
	if !pinRe.MatchString(q.Pin) {
		return nil, errors.New("Die PIN muss aus 4 bis 8 Ziffern bestehen.")
	}
	l, err := a.sb.schloesser(q.Token, q.Secret)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, errors.New("Unter diesem Konto ist kein Türschloss zu finden. Schalte in der SwitchBot-App beim Schloss den Cloud-Dienst ein.")
	}
	if err := a.st.setPin(q.Pin); err != nil {
		return nil, err
	}
	if err := a.st.update(func(g *Geheim) { g.SBToken, g.SBSecret = q.Token, q.Secret }); err != nil {
		return nil, errors.New("Die Zugangsdaten konnten nicht gespeichert werden.")
	}
	a.setTuer(l)
	return l, nil
}

func (a *app) tuerBefehl(r *http.Request, cmd string) (any, error) {
	var q struct {
		ID, Pin string
		Finger  bool
	}
	if err := lese(r, &q); err != nil {
		return nil, err
	}
	id, err := a.schlossID(q.ID)
	if err != nil {
		return nil, err
	}
	if cmd == "unlock" {
		if err := a.bestaetige(r, q.Finger, q.Pin, "HausBlick: Haustür entriegeln"); err != nil {
			return nil, err
		}
	}
	a.mu.Lock()
	a.standZeit = time.Time{} // gilt nach dem Befehl nicht mehr
	a.mu.Unlock()
	if cmd == "unlock" {
		a.tuerFlink()
	}
	g := a.st.get()
	return nil, a.sb.befehl(g.SBToken, g.SBSecret, id, cmd)
}

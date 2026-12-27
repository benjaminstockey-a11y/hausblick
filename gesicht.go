package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Bekannte Gesichter: Die Erkennung läuft im Fenster auf diesem Rechner. Gespeichert werden nur Merkmale (Zahlen),
// keine Fotos, und nur von Personen, die hier eingetragen wurden. Ein erkanntes Gesicht öffnet nie die Tür.

type Gesicht struct {
	Name     string      `json:"name"`
	Merkmale [][]float32 `json:"merkmale"`
}

// Ansage ist der Zugang zu Voice Monkey, das den Text auf einem Echo vorliest.
type Ansage struct {
	Token  string `json:"token"`
	Geraet string `json:"geraet"`
}

type gesichter struct {
	mu      sync.Mutex
	zuletzt map[string]time.Time
}

var (
	monkeyURL   = "https://api-v3.voicemonkey.io/announce"
	ansagePause = 2 * time.Minute
)

func gesichtPfad() string { return filepath.Join(dataDir(), "gesichter.dat") }

func (g *gesichter) laden() ([]Gesicht, error) {
	b, err := os.ReadFile(gesichtPfad())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err == nil {
		b, err = unprotect(b)
	}
	var l []Gesicht
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	if err != nil {
		return nil, errors.New("Die gespeicherten Gesichter sind nicht lesbar.")
	}
	return l, nil
}

func (g *gesichter) sichern(l []Gesicht) error {
	b, err := json.Marshal(l)
	if err == nil {
		b, err = protect(b)
	}
	if err == nil {
		err = writeAtomic(gesichtPfad(), b)
	}
	if err != nil {
		return errors.New("Die Gesichter konnten nicht gespeichert werden.")
	}
	return nil
}

func (g *gesichter) dazu(n Gesicht) error {
	n.Name = strings.TrimSpace(n.Name)
	if n.Name == "" || len([]rune(n.Name)) > 30 {
		return errors.New("Gib einen Namen mit höchstens 30 Zeichen ein.")
	}
	if len(n.Merkmale) == 0 {
		return errors.New("Auf den Fotos wurde kein Gesicht gefunden.")
	}
	for _, m := range n.Merkmale {
		if len(m) != 128 || slices.ContainsFunc(m, func(x float32) bool { return math.Abs(float64(x)) > 2 }) {
			return errors.New("Die Gesichtsmerkmale sind ungültig.")
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	l, err := g.laden()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(l, func(x Gesicht) bool { return strings.EqualFold(x.Name, n.Name) })
	if i < 0 {
		if len(l) >= 12 {
			return errors.New("Mehr als 12 Personen sind nicht möglich.")
		}
		l, i = append(l, Gesicht{Name: n.Name}), len(l)
	}
	if len(l[i].Merkmale)+len(n.Merkmale) > 20 {
		return errors.New("Mehr als 20 Fotos je Person sind nicht möglich.")
	}
	l[i].Merkmale = append(l[i].Merkmale, n.Merkmale...)
	return g.sichern(l)
}

func (g *gesichter) weg(name string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	l, err := g.laden()
	if err != nil { // unlesbar: dann bleibt nur, alles zu löschen
		l = nil
	}
	l = slices.DeleteFunc(l, func(x Gesicht) bool { return x.Name == name })
	if len(l) == 0 {
		if err := os.Remove(gesichtPfad()); err != nil && !os.IsNotExist(err) {
			return errors.New("Die Gesichter konnten nicht gelöscht werden.")
		}
		return nil
	}
	return g.sichern(l)
}

func sage(z Ansage, text string) error {
	b, _ := json.Marshal(map[string]string{"token": z.Token, "device": z.Geraet, "speech": text, "language": "de-DE"})
	c := http.Client{Timeout: 15 * time.Second}
	r, err := c.Post(monkeyURL, "application/json", bytes.NewReader(b))
	if err != nil {
		return errors.New("Voice Monkey ist nicht erreichbar.")
	}
	defer r.Body.Close()
	switch r.StatusCode {
	case 200:
		return nil
	case 401, 403:
		return errors.New("Voice Monkey lehnt den Token ab.")
	case 400, 404:
		return errors.New("Voice Monkey kennt dieses Gerät nicht.")
	case 429:
		return errors.New("Bei Voice Monkey ist das Kontingent für Ansagen erreicht.")
	}
	return errors.New("Voice Monkey konnte die Ansage nicht abspielen.")
}

func (a *app) gesichtWege(mux *http.ServeMux) {
	if istHandy {
		return
	}
	g := &gesichter{zuletzt: map[string]time.Time{}}
	mux.Handle("GET /gesicht/", http.FileServer(http.FS(gesichtFS)))
	mux.HandleFunc("GET /api/gesichter", a.json(func(r *http.Request) (any, error) {
		g.mu.Lock()
		defer g.mu.Unlock()
		l, err := g.laden()
		return map[string]any{"personen": append([]Gesicht{}, l...), "echo": a.st.get().Ansage != nil}, err
	}))
	mux.HandleFunc("POST /api/gesichter", a.json(func(r *http.Request) (any, error) {
		var q Gesicht
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		return nil, g.dazu(q)
	}))
	mux.HandleFunc("POST /api/gesichter/loeschen", a.json(func(r *http.Request) (any, error) {
		var q struct{ Name string }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		return nil, g.weg(q.Name)
	}))
	mux.HandleFunc("POST /api/echo/verbinden", a.json(func(r *http.Request) (any, error) {
		var q Ansage
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		q.Token, q.Geraet = strings.TrimSpace(q.Token), strings.TrimSpace(q.Geraet)
		if q.Token == "" || q.Geraet == "" {
			return nil, errors.New("Gib Token und Gerät ein.")
		}
		if err := sage(q, "HausBlick ist verbunden."); err != nil {
			return nil, err
		}
		return nil, a.st.update(func(g *Geheim) { g.Ansage = &q })
	}))
	mux.HandleFunc("POST /api/echo/trennen", a.json(func(r *http.Request) (any, error) {
		return nil, a.st.update(func(g *Geheim) { g.Ansage = nil })
	}))
	// Angesagt werden nur eingetragene Namen, jeder höchstens alle zwei Minuten. „neu“ sagt dem Fenster, ob es auch sprechen soll.
	mux.HandleFunc("POST /api/gesichter/erkannt", a.json(func(r *http.Request) (any, error) {
		var q struct{ Name string }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		g.mu.Lock()
		l, err := g.laden()
		if err == nil && !slices.ContainsFunc(l, func(x Gesicht) bool { return x.Name == q.Name }) {
			err = errors.New("Diese Person ist nicht eingetragen.")
		}
		neu := err == nil && loadSettings().Gesicht && time.Since(g.zuletzt[q.Name]) >= ansagePause
		if neu {
			g.zuletzt[q.Name] = time.Now()
		}
		g.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if z := a.st.get().Ansage; neu && z != nil {
			if err := sage(*z, q.Name+" ist an der Haustür."); err != nil {
				logf("Ansage: %v", err)
				return map[string]any{"neu": true, "fehler": err.Error()}, nil
			}
		}
		return map[string]any{"neu": neu}, nil
	}))
}

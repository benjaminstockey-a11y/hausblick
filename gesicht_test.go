//go:build dev

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestGesichter(t *testing.T) {
	_, p := start(t)
	var texte []string
	code := 401
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]string
		json.NewDecoder(r.Body).Decode(&q)
		if code == 200 && q["token"] == "tok" && q["device"] == "echo" && q["language"] == "de-DE" {
			texte = append(texte, q["speech"])
		}
		w.WriteHeader(code)
	}))
	defer s.Close()
	alt := monkeyURL
	monkeyURL = s.URL
	defer func() { monkeyURL = alt }()

	m := make([]float32, 128)
	m[0] = .5
	for _, x := range []any{
		map[string]any{"name": " ", "merkmale": [][]float32{m}},
		map[string]any{"name": "Tim", "merkmale": [][]float32{}},
		map[string]any{"name": "Tim", "merkmale": [][]float32{m[:5]}},
	} {
		if ok, _, _ := p.ruf("POST", "/api/gesichter", x); ok {
			t.Fatalf("angenommen: %v", x)
		}
	}
	p.muss("POST", "/api/gesichter", map[string]any{"name": " Tim ", "merkmale": [][]float32{m}})
	p.muss("POST", "/api/gesichter", map[string]any{"name": "tim", "merkmale": [][]float32{m, m}})
	var d struct {
		Personen []Gesicht
		Echo     bool
	}
	json.Unmarshal(p.muss("GET", "/api/gesichter", nil), &d)
	if len(d.Personen) != 1 || d.Personen[0].Name != "Tim" || len(d.Personen[0].Merkmale) != 3 || d.Echo {
		t.Fatalf("%+v", d)
	}
	neu := func() bool {
		var q struct{ Neu bool }
		json.Unmarshal(p.muss("POST", "/api/gesichter/erkannt", map[string]string{"name": "Tim"}), &q)
		return q.Neu
	}
	if neu() {
		t.Fatal("angesagt, obwohl ausgeschaltet")
	}
	e := loadSettings()
	e.Gesicht = true
	p.muss("POST", "/api/einstellungen", e)
	echo := map[string]string{"token": "tok", "geraet": "echo"}
	if ok, _, _ := p.ruf("POST", "/api/echo/verbinden", echo); ok {
		t.Fatal("falscher Token angenommen")
	}
	code = 200
	p.muss("POST", "/api/echo/verbinden", echo)
	if ok, _, _ := p.ruf("POST", "/api/gesichter/erkannt", map[string]string{"name": "Fremd"}); ok {
		t.Fatal("unbekannter Name angesagt")
	}
	if !neu() || neu() {
		t.Fatal("genau eine Ansage erwartet")
	}
	if strings.Join(texte, "|") != "HausBlick ist verbunden.|Tim ist an der Haustür." {
		t.Fatal(texte)
	}
	p.muss("POST", "/api/gesichter/loeschen", map[string]string{"name": "Tim"})
	if _, err := os.Stat(gesichtPfad()); !os.IsNotExist(err) {
		t.Fatal("Gesichter nicht gelöscht")
	}
	b, _ := os.ReadFile(logPath())
	if strings.Contains(string(b), "Tim") {
		t.Fatal("Name im Protokoll")
	}
}

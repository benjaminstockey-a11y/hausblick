package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type release struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
}

var githubBase = "https://github.com/"

func repoURL() string { return githubBase + RepoOwner + "/" + RepoName + "/" }

func fetchLatest() (*release, error) {
	if RepoOwner == "" {
		return nil, errors.New("Für dieses Programm ist noch keine Update-Quelle eingerichtet.")
	}
	quelle := "releases/latest/download/version.json"
	if istHandy {
		quelle = "releases/download/app/app.json" // eigener Stand der Handy-App
	}
	b, err := hole(repoURL()+quelle, 10*time.Second, 1<<20)
	if err != nil {
		return nil, err
	}
	var rel release
	if json.Unmarshal(b, &rel) != nil || rel.Version == "" {
		return nil, errors.New("Die Update-Information ist nicht lesbar.")
	}
	return &rel, nil
}

func hole(u string, t time.Duration, max int64) ([]byte, error) {
	resp, err := (&http.Client{Timeout: t}).Get(u)
	if err != nil {
		return nil, netzFehler("GitHub", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Die Update-Seite antwortet nicht wie erwartet (Code %d).", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max))
	if err != nil {
		return nil, errors.New("Der Download ist abgebrochen.")
	}
	return b, nil
}

func parseVer(s string) (v [3]int) {
	for i, p := range strings.SplitN(strings.TrimPrefix(strings.TrimSpace(s), "v"), ".", 3) {
		p, _, _ = strings.Cut(p, "-")
		v[i], _ = strconv.Atoi(p)
	}
	return
}

func newer(latest, current string) bool {
	l, c := parseVer(latest), parseVer(current)
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// ladeUpdate holt die neue exe und prüft Herkunft, Prüfsumme und Dateiart.
func ladeUpdate(rel *release) ([]byte, error) {
	if !newer(rel.Version, Version) {
		return nil, errors.New("Du hast schon die neueste Version.")
	}
	if !strings.HasPrefix(rel.URL, repoURL()) {
		return nil, errors.New("Die Update-Adresse ist ungültig.")
	}
	b, err := hole(rel.URL, 5*time.Minute, 100<<20)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), rel.SHA256) {
		return nil, errors.New("Die heruntergeladene Datei ist beschädigt. Das Update wurde nicht eingespielt.")
	}
	kennung := "MZ"
	if istHandy {
		kennung = "PK"
	}
	if !bytes.HasPrefix(b, []byte(kennung)) {
		return nil, errors.New("Die heruntergeladene Datei ist kein Programm.")
	}
	return b, nil
}

func (a *app) updateApply(r *http.Request) (any, error) {
	if istHandy {
		return a.handyUpdate()
	}
	rel, err := fetchLatest()
	if err != nil {
		return nil, err
	}
	b, err := ladeUpdate(rel)
	if err != nil {
		return nil, err
	}
	tmp := installedExe() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return nil, errors.New("Das Update konnte nicht gespeichert werden.")
	}
	if err := replaceFile(tmp, installedExe()); err != nil {
		os.Remove(tmp)
		return nil, errors.New("Die alte Version konnte nicht ersetzt werden.")
	}
	logf("Update auf %s eingespielt", rel.Version)
	if err := detached(installedExe(), "--relaunch"); err != nil {
		return nil, errors.New("Das Update ist installiert. Schließe HausBlick und öffne es neu.")
	}
	go func() { time.Sleep(400 * time.Millisecond); a.stop() }()
	return map[string]string{"version": rel.Version}, nil
}

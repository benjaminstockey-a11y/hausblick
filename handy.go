package main

// Gemeinsames für die Handy-App: Start und die Bitten an Android.

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const istHandy = runtime.GOOS == "android"

// waehle baut Verbindungen auf; auf dem Handy mit der Namensauflösung von Android.
var waehle = (&net.Dialer{Timeout: 12 * time.Second}).DialContext

func runHandy() {
	geheimnis, err := handyStart()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Start:", err)
		os.Exit(1)
	}
	devStart()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "Start:", err)
		os.Exit(1)
	}
	Port = ln.Addr().(*net.TCPAddr).Port
	logf("HausBlick %s auf dem Handy gestartet", Version)
	a := newApp()
	a.startGeheim = geheimnis
	a.srv = &http.Server{Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second}
	a.handyWache()
	sendeApp(botschaft{Art: "bereit", Zahl: Port})
	_ = a.srv.Serve(ln)
}

// darfStarten: Auf dem Handy können auch andere Apps 127.0.0.1 erreichen. Die Oberfläche mit dem
// Sitzungsschlüssel bekommt deshalb nur, wer das Geheimnis der eigenen App als Cookie mitschickt.
func (a *app) darfStarten(r *http.Request) bool {
	if a.startGeheim == "" {
		return true
	}
	c, err := r.Cookie("start")
	return err == nil && gleich(c.Value, a.startGeheim)
}

func (a *app) handyWege(mux *http.ServeMux) {
	bitte := func(art string) http.HandlerFunc {
		return a.json(func(*http.Request) (any, error) {
			if !istHandy {
				return nil, errors.New("Das gibt es nur in der Handy-App.")
			}
			sendeApp(botschaft{Art: art})
			return nil, nil
		})
	}
	mux.HandleFunc("POST /api/handy/kachel", bitte("kachel"))
	mux.HandleFunc("POST /api/handy/startbildschirm", bitte("startbildschirm"))
	mux.HandleFunc("POST /api/handy/wache", a.json(func(r *http.Request) (any, error) {
		var q struct{ An bool }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		e := loadSettings()
		e.Hintergrund = q.An
		if err := saveSettings(e); err != nil {
			return nil, err
		}
		sendeApp(botschaft{Art: "wache", Ok: q.An})
		return nil, nil
	}))
	mux.HandleFunc("POST /api/handy/sprich", a.json(func(r *http.Request) (any, error) {
		var q struct{ Text string }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		if len(q.Text) <= 200 {
			sendeApp(botschaft{Art: "sprich", Text: q.Text})
		}
		return nil, nil
	}))
	mux.HandleFunc("POST /api/handy/protokoll", a.json(func(*http.Request) (any, error) {
		b, _ := os.ReadFile(logPath())
		sendeApp(botschaft{Art: "kopieren", Text: string(b[max(0, len(b)-40<<10):])})
		return nil, nil
	}))
}

// handyUpdate lädt die neue App und übergibt sie Android; installiert wird erst nach Bestätigung.
func (a *app) handyUpdate() (any, error) {
	rel, err := fetchLatest()
	if err != nil {
		return nil, err
	}
	b, err := ladeUpdate(rel)
	if err != nil {
		return nil, err
	}
	p := filepath.Join(dataDir(), "update.apk")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return nil, errors.New("Das Update konnte nicht gespeichert werden.")
	}
	logf("Update auf %s geladen", rel.Version)
	sendeApp(botschaft{Art: "installieren", Text: p})
	return map[string]string{"version": rel.Version}, nil
}

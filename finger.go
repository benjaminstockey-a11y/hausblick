package main

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

type FingerInfo struct {
	Leser   bool   `json:"leser"`
	Gesicht bool   `json:"gesicht"` // Windows Hello könnte auch das Gesicht nehmen
	Bereit  bool   `json:"bereit"`
	Grund   string `json:"grund"`
	An      bool   `json:"an"`
}

var errFingerAbbruch = errors.New("Abgebrochen. Du kannst auch die PIN nehmen.")

// Variablen, damit sich der Ablauf ohne Windows testen lässt.
var (
	fingerPruefen = helloPruefen
	fingerStand   = helloStand
	fingerMu      sync.Mutex
)

// finger fragt den Fingerabdruck ab. Bricht das Fenster ab oder dauert es über eine Minute, gilt er als abgelehnt.
func (a *app) finger(r *http.Request, text string) error {
	if !a.st.get().Finger {
		return errors.New("Der Fingerabdruck ist in HausBlick nicht eingeschaltet.")
	}
	return fingerAbfrage(r, text)
}

func fingerAbfrage(r *http.Request, text string) error {
	if !fingerMu.TryLock() {
		return errors.New("Es läuft schon eine Fingerabfrage.")
	}
	defer fingerMu.Unlock()
	ctx, c := context.WithTimeout(r.Context(), time.Minute)
	defer c()
	if err := fingerPruefen(ctx, text); err != nil {
		return err
	}
	if ctx.Err() != nil { // Anfrage inzwischen zurückgezogen
		return errFingerAbbruch
	}
	return nil
}

// bestaetige verlangt Finger oder PIN.
func (a *app) bestaetige(r *http.Request, finger bool, pin, text string) error {
	if finger {
		return a.finger(r, text)
	}
	return a.st.checkPin(pin)
}

func (a *app) fingerSchalten(r *http.Request) (any, error) {
	var q struct {
		An  bool
		Pin string
	}
	if err := lese(r, &q); err != nil {
		return nil, err
	}
	if q.An {
		if err := a.st.checkPin(q.Pin); err != nil {
			return nil, err
		}
		if i := fingerStand(); !i.Bereit {
			return nil, errors.New(i.Grund)
		}
		if err := fingerAbfrage(r, "HausBlick: Fingerabdruck für die Haustür einschalten"); err != nil {
			return nil, err
		}
	}
	return nil, a.st.update(func(g *Geheim) { g.Finger = q.An })
}

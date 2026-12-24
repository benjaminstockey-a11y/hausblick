package main

// SwitchBot: offizielle Schnittstelle v1.1 (github.com/OpenWonderLabs/SwitchBotAPI).

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strconv"
	"strings"
	"time"
)

var sbBase = "https://api.switch-bot.com"

type SwitchBot struct{ hc *http.Client }

type Schloss struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Status struct {
	Zustand string `json:"zustand"` // zu, offen, falle, klemmt, bewegt, unbekannt
	Tuer    string `json:"tuer"`    // offen, zu oder leer
	Akku    int    `json:"akku"`    // -1 = unbekannt
}

func (s *SwitchBot) call(token, secret, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequest(method, sbBase+path, body)
	if err != nil {
		return err
	}
	t, nonce := strconv.FormatInt(time.Now().UnixMilli(), 10), uuid4()
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(token + t + nonce))
	r.Header.Set("Authorization", token)
	r.Header.Set("sign", base64.StdEncoding.EncodeToString(m.Sum(nil)))
	r.Header.Set("t", t)
	r.Header.Set("nonce", nonce)
	r.Header.Set("Content-Type", "application/json; charset=utf8")
	resp, err := s.hc.Do(r)
	if err != nil {
		return netzFehler("SwitchBot", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return netzFehler("SwitchBot", err)
	}
	var j struct {
		Code    int             `json:"statusCode"`
		Message string          `json:"message"`
		Body    json.RawMessage `json:"body"`
	}
	_ = json.Unmarshal(b, &j)
	if resp.StatusCode == 200 && j.Code == 100 {
		if out != nil {
			return json.Unmarshal(j.Body, out)
		}
		return nil
	}
	logf("SwitchBot lehnt ab: HTTP %d, Code %d, %s", resp.StatusCode, j.Code, j.Message)
	switch {
	case resp.StatusCode == 401:
		return errors.New("SwitchBot nimmt Token und Secret nicht an. Prüfe beide und auch die Uhrzeit des Laptops.")
	case resp.StatusCode == 429:
		return errors.New("Das Tageslimit von SwitchBot ist erreicht.")
	case j.Code == 161:
		return errors.New("Das Türschloss ist offline.")
	case j.Code == 171:
		return errors.New("Der SwitchBot-Hub ist offline.")
	case j.Message != "":
		return fmt.Errorf("SwitchBot meldet: %s", j.Message)
	}
	return fmt.Errorf("SwitchBot hat die Anfrage abgelehnt (Code %d).", resp.StatusCode)
}

func (s *SwitchBot) schloesser(token, secret string) ([]Schloss, error) {
	var d struct {
		DeviceList []struct {
			DeviceID, DeviceName, DeviceType string
			Group, Master                    *bool
		}
	}
	if err := s.call(token, secret, "GET", "/v1.1/devices", nil, &d); err != nil {
		return nil, err
	}
	out := []Schloss{}
	for _, x := range d.DeviceList {
		if !strings.Contains(x.DeviceType, "Lock") {
			continue
		}
		if x.Group != nil && *x.Group && x.Master != nil && !*x.Master {
			continue // zweites Schloss eines Doppelschlosses, wird vom ersten mitgesteuert
		}
		logf("Türschloss gefunden: %s", x.DeviceType)
		out = append(out, Schloss{x.DeviceID, x.DeviceName})
	}
	return out, nil
}

func (s *SwitchBot) status(token, secret, id string) (Status, error) {
	var d struct {
		LockState, DoorState string
		Battery              *float64
	}
	if err := s.call(token, secret, "GET", "/v1.1/devices/"+neturl.PathEscape(id)+"/status", nil, &d); err != nil {
		return Status{}, err
	}
	st := Status{Zustand: "unbekannt", Akku: -1}
	switch strings.ToLower(d.LockState) {
	case "lock", "locked":
		st.Zustand = "zu"
	case "unlock", "unlocked":
		st.Zustand = "offen"
	case "latchboltlocked", "halflocked":
		st.Zustand = "falle"
	case "jammed":
		st.Zustand = "klemmt"
	case "locking", "unlocking":
		st.Zustand = "bewegt"
	default:
		logf("Unbekannter Schlosszustand: %q", d.LockState)
	}
	switch strings.ToLower(d.DoorState) {
	case "open", "opened":
		st.Tuer = "offen"
	case "close", "closed":
		st.Tuer = "zu"
	}
	if d.Battery != nil {
		st.Akku = int(*d.Battery)
	}
	return st, nil
}

func (s *SwitchBot) befehl(token, secret, id, cmd string) error {
	logf("Haustür: Befehl %s", cmd)
	return s.call(token, secret, "POST", "/v1.1/devices/"+neturl.PathEscape(id)+"/commands",
		map[string]string{"command": cmd, "parameter": "default", "commandType": "command"}, nil)
}

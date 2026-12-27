package main

// Android: Der Programmkern läuft als eigener Prozess der App. Mit der App spricht er über Ein- und Ausgabe,
// eine JSON-Zeile je Nachricht. So kommen Schlüssel, Namensauflösung und Fingerabdruck nie über das Netz.

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
	_ "time/tzdata"
)

const needSetup = false

type botschaft struct {
	ID     int64    `json:"id,omitempty"`
	Art    string   `json:"art,omitempty"`
	Text   string   `json:"text,omitempty"`
	Zahl   int      `json:"zahl,omitempty"`
	Ok     bool     `json:"ok,omitempty"`
	Fehler string   `json:"fehler,omitempty"`
	Liste  []string `json:"liste,omitempty"`
}

var bruecke struct {
	mu     sync.Mutex
	out    *json.Encoder
	n      int64
	wartet map[int64]chan botschaft
}

var (
	datenOrdner string
	speicher    cipher.AEAD
)

func sendeApp(b botschaft) int64 { return sendeMit(b, nil) }

func sendeMit(b botschaft, antwort chan botschaft) int64 {
	bruecke.mu.Lock()
	defer bruecke.mu.Unlock()
	bruecke.n++
	b.ID = bruecke.n
	if antwort != nil {
		bruecke.wartet[b.ID] = antwort
	}
	_ = bruecke.out.Encode(b)
	return b.ID
}

// frage schickt eine Bitte an die App und wartet auf die Antwort. Ohne Antwort gibt es immer einen Fehler.
func frage(ctx context.Context, b botschaft) (botschaft, error) {
	c := make(chan botschaft, 1)
	id := sendeMit(b, c)
	defer func() { bruecke.mu.Lock(); delete(bruecke.wartet, id); bruecke.mu.Unlock() }()
	select {
	case a := <-c:
		if !a.Ok {
			if a.Fehler == "" {
				a.Fehler = "Das Handy hat die Anfrage abgelehnt."
			}
			return a, errors.New(a.Fehler)
		}
		return a, nil
	case <-ctx.Done():
		sendeApp(botschaft{Art: "ende", Zahl: int(id)})
		return botschaft{}, ctx.Err()
	}
}

// handyStart liest die Startangaben der App und liefert das Geheimnis, das nur die App-Oberfläche kennt.
func handyStart() (string, error) {
	r := bufio.NewReaderSize(os.Stdin, 64<<10)
	z, err := r.ReadBytes('\n')
	if err != nil {
		return "", err
	}
	var s struct {
		Ordner, Zone, Geheimnis string
		Schluessel              []byte
	}
	if err := json.Unmarshal(z, &s); err != nil {
		return "", errors.New("Startangaben unlesbar")
	}
	if len(s.Schluessel) != 32 || len(s.Geheimnis) < 32 || s.Ordner == "" {
		return "", errors.New("Startangaben unvollständig")
	}
	bl, err := aes.NewCipher(s.Schluessel)
	if err != nil {
		return "", err
	}
	if speicher, err = cipher.NewGCM(bl); err != nil {
		return "", err
	}
	datenOrdner = s.Ordner
	if l, err := time.LoadLocation(s.Zone); err == nil {
		time.Local = l
	}
	bruecke.out = json.NewEncoder(os.Stdout)
	bruecke.wartet = map[int64]chan botschaft{}
	go func() {
		for {
			z, err := r.ReadBytes('\n')
			if err != nil {
				os.Exit(0) // die App ist beendet
			}
			var b botschaft
			if json.Unmarshal(z, &b) != nil {
				continue
			}
			if b.Art != "" { // Ereignis der App, keine Antwort
				select {
				case vonApp <- b:
				default:
				}
				continue
			}
			bruecke.mu.Lock()
			c := bruecke.wartet[b.ID]
			delete(bruecke.wartet, b.ID)
			bruecke.mu.Unlock()
			if c != nil {
				c <- b
			}
		}
	}()
	waehle = handyWaehle
	fritzGut = adressen.gut
	fritzZiele = func(ctx context.Context, host string) []string {
		var l []string
		if net.ParseIP(host) == nil {
			c, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if a, err := frage(c, botschaft{Art: "name", Text: host}); err == nil {
				l = a.Liste
			}
		}
		return adressen.ziele(host, l)
	}
	t := http.DefaultTransport.(*http.Transport)
	t.DialContext = handyWaehle
	return s.Geheimnis, nil
}

/* ---------- Netz: Namen löst Android auf (auch bei privatem DNS oder VPN) ---------- */

var namen struct {
	mu sync.Mutex
	m  map[string]namenEintrag
}

type namenEintrag struct {
	ips []string
	bis time.Time
}

func handyWaehle(ctx context.Context, netz, adresse string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	host, port, err := net.SplitHostPort(adresse)
	if err != nil {
		return nil, err
	}
	if net.ParseIP(host) != nil {
		return d.DialContext(ctx, netz, adresse)
	}
	namen.mu.Lock()
	e := namen.m[host]
	namen.mu.Unlock()
	if time.Now().After(e.bis) {
		c, cancel := context.WithTimeout(ctx, 12*time.Second)
		a, err := frage(c, botschaft{Art: "name", Text: host})
		cancel()
		if err != nil {
			return nil, fmt.Errorf("Name %s nicht gefunden: %w", host, err)
		}
		e = namenEintrag{a.Liste, time.Now().Add(time.Minute)}
		namen.mu.Lock()
		if namen.m == nil {
			namen.m = map[string]namenEintrag{}
		}
		namen.m[host] = e
		namen.mu.Unlock()
	}
	err = fmt.Errorf("Name %s ohne Adresse", host)
	for _, ip := range e.ips {
		var c net.Conn
		if c, err = d.DialContext(ctx, netz, net.JoinHostPort(ip, port)); err == nil {
			return c, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	namen.mu.Lock()
	delete(namen.m, host)
	namen.mu.Unlock()
	return nil, err
}

/* ---------- Ersatz für die Windows-Teile ---------- */

func info(string)                      {}
func fail(t string)                    { fmt.Fprintln(os.Stderr, t) }
func installedExe() string             { return "" }
func runSetup(string)                  {}
func uninstall()                       {}
func cleanupOld()                      {}
func registerUninstall()               {}
func openWindow(string)                {}
func detached(string, ...string) error { return errors.New("nur unter Windows") }
func replaceFile(string, string) error { return errors.New("nur unter Windows") }
func fensterAbwarten()                 {}
func fensterZeigen()                   {}
func autostart(bool) error             { return nil }
func dataDir() string                  { return datenOrdner }
func browserOeffnen(u string) error    { return errors.New("auf dem Handy nicht vorgesehen") }

func protect(b []byte) ([]byte, error) {
	n := zufall(speicher.NonceSize())
	return speicher.Seal(n, n, b, []byte("hausblick")), nil
}

func unprotect(b []byte) ([]byte, error) {
	n := speicher.NonceSize()
	if len(b) < n {
		return nil, errors.New("zu kurz")
	}
	return speicher.Open(nil, b[:n], b[n:], []byte("hausblick"))
}

func helloStand() FingerInfo {
	ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
	defer c()
	if _, err := frage(ctx, botschaft{Art: "fingerstand"}); err != nil {
		return FingerInfo{Grund: err.Error()}
	}
	return FingerInfo{Leser: true, Bereit: true}
}

func helloPruefen(ctx context.Context, text string) error {
	_, err := frage(ctx, botschaft{Art: "finger", Text: text})
	if ctx.Err() != nil {
		return errFingerAbbruch
	}
	return err
}

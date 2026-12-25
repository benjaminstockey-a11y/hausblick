package main

// Livebild: Blink überträgt mit einem eigenen Verfahren („IMMI“) über eine verschlüsselte Verbindung.
// Darin steckt ein normaler MPEG-TS-Strom, der hier ausgepackt und an die Oberfläche weitergereicht wird.

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	neturl "net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const liveMax = 5*time.Minute + 15*time.Second

type Live struct {
	ID      string
	b       *Blink
	k       Kamera
	cmd     int64
	poll    time.Duration
	conn    net.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	once    sync.Once
	wmu     sync.Mutex
	started time.Time
	claimed bool
}

func ersteZahl(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if f, ok := m[k].(float64); ok {
			return int64(f)
		}
	}
	return 0
}

func (b *Blink) startLive(k Kamera) (*Live, error) {
	path := fmt.Sprintf("/api/v6/accounts/{acc}/networks/%d/cameras/%d/liveview", k.Netz, k.rawID)
	switch k.Art {
	case "mini":
		path = fmt.Sprintf("/api/v2/accounts/{acc}/networks/%d/owls/%d/liveview", k.Netz, k.rawID)
	case "doorbell":
		path = fmt.Sprintf("/api/v2/accounts/{acc}/networks/%d/doorbells/%d/liveview", k.Netz, k.rawID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), liveMax)
	body, code, err := b.call(ctx, "POST", path, map[string]any{"intent": "liveview", "motion_event_start_time": nil})
	if err == nil && code >= 300 {
		err = blinkMeldung(body, code)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	var j map[string]any
	_ = json.Unmarshal(body, &j)
	l := &Live{ID: uuid4(), b: b, k: k, ctx: ctx, cancel: cancel, started: time.Now(),
		cmd: ersteZahl(j, "command_id", "commandId"), poll: time.Duration(ersteZahl(j, "polling_interval", "pollingIntervalInSeconds")) * time.Second}
	if l.poll < time.Second {
		l.poll = time.Second
	}
	server, _ := j["server"].(string)
	token := ""
	for _, f := range []string{"liveview_token", "liveViewToken", "token"} {
		if s, _ := j[f].(string); s != "" && token == "" {
			token = s
		}
	}
	u, err := neturl.Parse(server)
	if err != nil || u.Host == "" {
		l.close()
		return nil, blinkUnerwartet("Livebild", code)
	}
	logf("Livebild: Art %s, Modell %s, Verfahren %s", k.Art, k.Typ, u.Scheme)
	if u.Scheme != "immis" {
		l.close()
		return nil, fmt.Errorf("Diese Kamera überträgt mit einem älteren Verfahren (%s), das HausBlick noch nicht kann.", u.Scheme)
	}
	if k.Serial == "" {
		k.Serial = b.serial(ctx, k)
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "443")
	}
	// Die Übertragungsserver zeigen kein öffentlich prüfbares Zertifikat; auch blinkpy prüft es nicht.
	// Die Adresse selbst kommt über die geprüfte Verbindung zu Blink.
	roh, err := waehle(ctx, "tcp", host)
	if err == nil {
		c := tls.Client(roh, &tls.Config{InsecureSkipVerify: true, ServerName: u.Hostname()})
		l.conn = c
		h, cancel := context.WithTimeout(ctx, 12*time.Second)
		err = c.HandshakeContext(h)
		cancel()
	}
	if err == nil {
		_, err = l.conn.Write(immiKopf(k.Serial, u, token))
	}
	if err != nil {
		l.close()
		return nil, netzFehler("Der Livebild-Server von Blink", err)
	}
	go l.keepalive()
	go l.pollCmd()
	return l, nil
}

// serial fragt die Seriennummer nach, falls sie in der Kameraliste fehlt.
func (b *Blink) serial(ctx context.Context, k Kamera) string {
	body, _, err := b.call(ctx, "GET", fmt.Sprintf("/network/%d/camera/%d/config", k.Netz, k.rawID), nil)
	if err != nil {
		return ""
	}
	var j struct {
		Camera []struct{ Serial string }
	}
	_ = json.Unmarshal(body, &j)
	if len(j.Camera) > 0 {
		return j.Camera[0].Serial
	}
	logf("Seriennummer der Kamera nicht gefunden")
	return ""
}

// immiKopf baut die 122 Byte lange Anmeldung für den Übertragungsserver.
func immiKopf(serial string, u *neturl.URL, token string) []byte {
	var h []byte
	feld := func(s string, n int) {
		b := make([]byte, n)
		copy(b, s)
		h = binary.BigEndian.AppendUint32(h, uint32(n))
		h = append(h, b...)
	}
	h = append(h, 0, 0, 0, 0x28)
	feld(serial, 16)
	cid, _ := strconv.ParseUint(u.Query().Get("client_id"), 10, 32)
	h = binary.BigEndian.AppendUint32(h, uint32(cid))
	h = append(h, 1, 8)
	feld(token, 64)
	p := u.Path[strings.LastIndex(u.Path, "/")+1:]
	conn, _, _ := strings.Cut(p, "__")
	feld(conn, 16)
	return append(h, 0, 0, 0, 1)
}

func (l *Live) keepalive() {
	stats := append([]byte{0x12, 0, 0, 3, 0xe8, 0, 0, 0, 0x18}, make([]byte, 24)...)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for i := 0; ; i++ {
		var p []byte
		if i%10 == 0 {
			p = append(binary.BigEndian.AppendUint32([]byte{0x0a}, uint32(i/10+1)), 0, 0, 0, 0)
		}
		_ = l.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := l.conn.Write(append(p, stats...)); err != nil {
			return
		}
		select {
		case <-l.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// pollCmd fragt den Auftrag regelmäßig ab; ohne diese Abfragen beendet Blink die Übertragung.
func (l *Live) pollCmd() {
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-time.After(l.poll):
		}
		body, _, err := l.b.call(l.ctx, "GET", fmt.Sprintf("/network/%d/command/%d", l.k.Netz, l.cmd), nil)
		if err != nil {
			continue
		}
		var s struct {
			Code int `json:"status_code"`
		}
		_ = json.Unmarshal(body, &s)
		if s.Code != 908 {
			logf("Livebild: Auftrag beendet (Status %d)", s.Code)
			return
		}
	}
}

// pump liest Pakete und gibt nur die Bilddaten weiter, bis eine Seite aufhört.
func (l *Live) pump(w io.Writer, flush func()) (n int64, err error) {
	stop := context.AfterFunc(l.ctx, func() { l.conn.Close() })
	defer stop()
	r := bufio.NewReaderSize(l.conn, 64<<10)
	kopf := make([]byte, 9)
	for {
		_ = l.conn.SetReadDeadline(time.Now().Add(25 * time.Second))
		if _, err = io.ReadFull(r, kopf); err != nil {
			return
		}
		size := binary.BigEndian.Uint32(kopf[5:])
		if size == 0 {
			continue
		}
		if size > 8<<20 {
			return n, errors.New("ungültiges Paket")
		}
		p := make([]byte, size)
		if _, err = io.ReadFull(r, p); err != nil {
			return
		}
		if kopf[0] != 0 || p[0] != 0x47 {
			continue
		}
		if n == 0 {
			logf("Livebild: erstes Bildpaket nach %.1f s", time.Since(l.started).Seconds())
		}
		if _, err = w.Write(p); err != nil {
			return
		}
		flush()
		n += int64(size)
	}
}

func (l *Live) close() {
	l.once.Do(func() {
		l.cancel()
		if l.conn != nil {
			l.conn.Close()
		}
		if l.cmd != 0 { // Blink sagen, dass Schluss ist – schont den Kamera-Akku
			ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
			defer c()
			_, _, _ = l.b.call(ctx, "POST", fmt.Sprintf("/network/%d/command/%d/done/", l.k.Netz, l.cmd), nil)
		}
	})
}

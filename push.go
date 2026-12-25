package main

// Schnelles Klingeln: HausBlick empfängt dieselben Push-Nachrichten wie die Blink-App. Blink schickt sie nur an
// Android-Anmeldungen, deshalb gibt es dafür eine zweite Sitzung, die der Nutzer auf der Blink-Seite anlegt.
// Weg einer Nachricht: Blink → Firebase (Google) → dauerhafte Verbindung zu mtalk.google.com → HausBlick.
// Verfahren nach ha-blink-live-events und @eneris/push-receiver (beide MIT-Lizenz).

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	gcmBase = "https://android.clients.google.com"
	fisBase = "https://firebaseinstallations.googleapis.com"
	regBase = "https://fcmregistrations.googleapis.com"
	mcsAddr = "mtalk.google.com:5228"
	mcsTLS  *tls.Config // nil = normale Zertifikatsprüfung
)

// Öffentliche Kennungen der Blink-App bei Firebase, keine Geheimnisse.
const (
	fbProjekt = "blink-6c1ea"
	fbApp     = "1:351117235468:android:14fb3ef63df2a7c2"
	fbKey     = "AIzaSyBcgwrpglzCZJPUNNeQQnpBbJAFlas_XAI"
	fcmSender = "BDOU99-h67HcA6JeFXHbSNMu7e2yNNu3RzoMj8TM4W88jITfq7ZmPvIM1Iv-4_l2LxQcYwhqby2xGpWwzjfAnG4"

	pushRedirect = "https://applinks.blink.com/signin/callback"
	pushUA       = "Blink/60.0 (HausBlick)"
)

type PushReg struct { // Anmeldung dieses Rechners bei Google
	Priv     []byte `json:"priv"`
	Auth     []byte `json:"auth"`
	Android  uint64 `json:"android"`
	Security uint64 `json:"security"`
	Token    string `json:"token"`
}

type PushDaten struct {
	Sitzung  BlinkTokens `json:"sitzung"`
	Hardware string      `json:"hardware"`
	Client   string      `json:"client"`
	Reg      *PushReg    `json:"reg,omitempty"`
	IDs      []string    `json:"ids,omitempty"` // zuletzt empfangene Nachrichten
}

type Push struct {
	st        *Store
	hc        *http.Client
	w         *Waechter
	mu        sync.Mutex
	pend      *pushPend
	verbunden bool
	fehler    string
	bekannt   string // Token, das Blink in diesem Programmlauf schon kennt
	wecker    chan struct{}
	trenne    context.CancelFunc
	tokMu     sync.Mutex
}

type pushPend struct {
	hardware, state, verifier string
	at                        time.Time
}

var errPushNeu = errors.New("Blink hat die Anmeldung für das schnelle Klingeln beendet. Richte es neu ein.")
var errPushAlt = errors.New("Blink nimmt diese Programmversion für das schnelle Klingeln nicht mehr an.")

func newPush(st *Store, w *Waechter) *Push {
	return &Push{st: st, w: w, hc: &http.Client{Timeout: 25 * time.Second}, wecker: make(chan struct{}, 1)}
}

func zufall(n int) []byte { b := make([]byte, n); rand.Read(b); return b }

var b64 = base64.RawURLEncoding

func (p *Push) stand() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return map[string]any{"an": p.st.get().Push != nil, "verbunden": p.verbunden, "fehler": p.fehler}
}

/* ---------- Anmeldung ---------- */

// beginn liefert die Adresse der Blink-Anmeldeseite.
func (p *Push) beginn() string {
	q := &pushPend{hardware: uuid4(), state: b64.EncodeToString(zufall(32)), verifier: b64.EncodeToString(zufall(64)), at: time.Now()}
	p.mu.Lock()
	p.pend = q
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(q.verifier))
	return oauthBase + "/oauth/v2/authorize?" + neturl.Values{"client_id": {"android"}, "redirect_uri": {pushRedirect},
		"response_type": {"code"}, "scope": {"client"}, "state": {q.state}, "code_challenge": {b64.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"}, "prompt": {"login"}, "hardware_id": {q.hardware}, "app_brand": {"blink"},
		"app_version": {"Version 60.0"}, "device_brand": {"HausBlick"}, "device_model": {"HausBlick"},
		"device_os_version": {"Android 14"}, "dark_mode": {"false"}}.Encode()
}

func (p *Push) abschluss(adresse string) error {
	p.mu.Lock()
	q := p.pend
	p.mu.Unlock()
	if q == nil || time.Since(q.at) > 30*time.Minute {
		return errors.New("Die Anmeldung ist abgelaufen. Öffne die Blink-Seite noch einmal.")
	}
	u, err := neturl.Parse(strings.TrimSpace(adresse))
	if err != nil || u.Scheme != "https" || u.Host != "applinks.blink.com" || u.Path != "/signin/callback" || u.Query().Get("code") == "" {
		return errors.New("Das ist nicht die richtige Adresse. Sie beginnt mit https://applinks.blink.com/signin/callback?")
	}
	if u.Query().Get("state") != q.state {
		return errors.New("Diese Adresse gehört zu einem älteren Versuch. Öffne die Blink-Seite noch einmal.")
	}
	haupt := p.st.get().Blink
	if haupt == nil {
		return errAbgemeldet
	}
	t, code, err := p.token(neturl.Values{"grant_type": {"authorization_code"}, "redirect_uri": {pushRedirect}, "code": {u.Query().Get("code")},
		"code_verifier": {q.verifier}, "client_id": {"android"}, "hardware_id": {q.hardware}, "scope": {"client"}, "app_brand": {"blink"}})
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.pend = nil // der Code gilt nur einmal
	p.mu.Unlock()
	if t == nil {
		logf("Push-Anmeldung abgelehnt: Status %d", code)
		return errors.New("Blink hat den Code nicht angenommen, er gilt nur wenige Minuten. Öffne die Blink-Seite noch einmal.")
	}
	t.Tier, t.Account = haupt.Tier, haupt.Account
	d := &PushDaten{Sitzung: *t, Hardware: q.hardware}
	kopf := map[string]string{"Authorization": "Bearer " + t.Access, "User-Agent": pushUA, "Accept": "application/json"}
	resp, body, err := do(p.hc, "GET", restURL(t.Tier)+"/api/v2/users/info", nil, kopf)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUpgradeRequired {
		return errPushAlt
	}
	var info struct {
		Account json.Number `json:"account_id"`
		Client  json.Number `json:"client_id"`
	}
	_ = json.Unmarshal(body, &info)
	if resp.StatusCode != 200 || info.Client == "" || info.Client == "0" {
		return blinkUnerwartet("schnelles Klingeln", resp.StatusCode)
	}
	if info.Account.String() != strconv.FormatInt(haupt.Account, 10) {
		return errors.New("Du hast dich mit einem anderen Blink-Konto angemeldet als in HausBlick.")
	}
	d.Client = info.Client.String()
	if p.st.get().Push != nil { // alte Sitzung bei Blink nicht liegen lassen
		_ = p.abmelden()
	}
	if err := p.st.update(func(g *Geheim) { g.Push = d }); err != nil {
		return errors.New("Die Anmeldung konnte nicht gespeichert werden.")
	}
	logf("Schnelles Klingeln: bei Blink angemeldet")
	p.setze(false, "")
	p.mu.Lock()
	p.bekannt = ""
	p.mu.Unlock()
	select {
	case p.wecker <- struct{}{}:
	default:
	}
	return nil
}

func (p *Push) token(f neturl.Values) (*BlinkTokens, int, error) {
	resp, body, err := do(p.hc, "POST", oauthBase+"/oauth/token", f, map[string]string{"User-Agent": pushUA, "Accept": "application/json"})
	if err != nil {
		return nil, 0, err
	}
	var j struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		In      int64  `json:"expires_in"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(body, &j) != nil || j.Access == "" {
		return nil, resp.StatusCode, nil
	}
	if j.In == 0 {
		j.In = 3600
	}
	return &BlinkTokens{Access: j.Access, Refresh: j.Refresh, Expires: time.Now().Unix() + j.In}, 200, nil
}

func (p *Push) zugang(alt string) (*PushDaten, error) {
	p.tokMu.Lock()
	defer p.tokMu.Unlock()
	d := p.st.get().Push
	if d == nil {
		return nil, errPushNeu
	}
	if d.Sitzung.Access != alt && d.Sitzung.Expires-time.Now().Unix() > 60 {
		return d, nil
	}
	t, code, err := p.token(neturl.Values{"grant_type": {"refresh_token"}, "refresh_token": {d.Sitzung.Refresh},
		"client_id": {"android"}, "scope": {"client"}, "hardware_id": {d.Hardware}})
	if err != nil {
		return nil, err
	}
	if t == nil {
		if code == 400 || code == 401 || code == 403 {
			return nil, errPushNeu
		}
		return nil, fmt.Errorf("Blink ist gerade gestört (Code %d)", code)
	}
	n := *d
	if t.Refresh == "" {
		t.Refresh = d.Sitzung.Refresh
	}
	t.Tier, t.Account = d.Sitzung.Tier, d.Sitzung.Account
	n.Sitzung = *t
	_ = p.st.update(func(g *Geheim) {
		if g.Push != nil {
			n.Reg, n.IDs = g.Push.Reg, g.Push.IDs
			g.Push = &n
		}
	})
	return &n, nil
}

// anBlink schickt eine Anfrage als Push-Sitzung.
func (p *Push) anBlink(ctx context.Context, path string, payload any) error {
	alt := ""
	for versuch := 0; ; versuch++ {
		d, err := p.zugang(alt)
		if err != nil {
			return err
		}
		path := strings.NewReplacer("{client}", neturl.PathEscape(d.Client), "{acc}", strconv.FormatInt(d.Sitzung.Account, 10)).Replace(path)
		b, _ := json.Marshal(payload)
		r, err := http.NewRequestWithContext(ctx, "POST", restURL(d.Sitzung.Tier)+path, bytes.NewReader(b))
		if err != nil {
			return err
		}
		for k, v := range map[string]string{"Authorization": "Bearer " + d.Sitzung.Access, "Client-Id": d.Client, "User-Agent": pushUA, "Accept": "application/json", "Content-Type": "application/json"} {
			r.Header.Set(k, v)
		}
		resp, err := p.hc.Do(r)
		if err != nil {
			return netzFehler("Blink", err)
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		switch {
		case resp.StatusCode == 401 && versuch == 0:
			alt = d.Sitzung.Access
			continue
		case resp.StatusCode == 401:
			return errPushNeu
		case resp.StatusCode == http.StatusUpgradeRequired:
			return errPushAlt
		case resp.StatusCode >= 400:
			return fmt.Errorf("Blink lehnt ab (Code %d)", resp.StatusCode)
		}
		return nil
	}
}

func (p *Push) abmelden() error {
	if p.st.get().Push != nil {
		ctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		if err := p.anBlink(ctx, "/api/v4/account/{acc}/client/{client}/logout", nil); err != nil {
			logf("Schnelles Klingeln abmelden: %v", err)
		}
		c()
	}
	err := p.st.update(func(g *Geheim) { g.Push = nil })
	p.mu.Lock()
	if p.trenne != nil {
		p.trenne()
	}
	p.verbunden, p.fehler, p.bekannt = false, "", ""
	p.mu.Unlock()
	return err
}

/* ---------- Dauerverbindung ---------- */

func (p *Push) setze(da bool, fehler string) {
	p.mu.Lock()
	p.verbunden, p.fehler = da, fehler
	p.mu.Unlock()
}

func (p *Push) istVerbunden() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.verbunden }

func (p *Push) lauf(ctx context.Context, an func() bool) {
	pause := 5 * time.Second
	for ctx.Err() == nil {
		warten := 5 * time.Second
		if p.st.get().Push != nil && an() {
			c, cancel := context.WithCancel(ctx)
			p.mu.Lock()
			p.trenne = cancel
			p.mu.Unlock()
			beginn := time.Now()
			err := p.verbinde(c)
			cancel()
			if p.st.get().Push != nil && ctx.Err() == nil {
				if time.Since(beginn) > 2*time.Minute {
					pause = 5 * time.Second
				}
				warten, pause = pause, min(pause*2, 10*time.Minute)
				logf("Schnelles Klingeln getrennt: %v", err)
				p.setze(false, "Verbindung unterbrochen. Neuer Versuch läuft.")
				if errors.Is(err, errPushNeu) {
					_ = p.st.update(func(g *Geheim) { g.Push = nil })
					p.setze(false, err.Error())
				} else if errors.Is(err, errPushAlt) {
					p.setze(false, err.Error())
					warten = 12 * time.Hour
				}
			}
		}
		select {
		case <-ctx.Done():
		case <-p.wecker:
			pause = 5 * time.Second
		case <-time.After(warten):
		}
	}
}

func (p *Push) verbinde(ctx context.Context) error {
	d := p.st.get().Push
	if d == nil {
		return errPushNeu
	}
	reg := d.Reg
	if reg == nil {
		var err error
		if reg, err = p.registriere(ctx); err != nil {
			return err
		}
		_ = p.st.update(func(g *Geheim) {
			if g.Push != nil {
				n := *g.Push
				n.Reg = reg
				g.Push = &n
			}
		})
	}
	raw, err := (&tls.Dialer{NetDialer: &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}, Config: mcsTLS}).DialContext(ctx, "tcp", mcsAddr)
	if err != nil {
		return err
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	conn := &mcs{c: raw}
	if err := conn.anmelden(reg, d.IDs); err != nil {
		return err
	}
	fertig := make(chan struct{})
	defer close(fertig)
	go func() { // Lebenszeichen; ein Zeitsprung heißt, der Laptop hat geschlafen und die Leitung ist tot
		letzte, zuletzt := time.Now().Round(0), time.Now()
		for {
			select {
			case <-fertig:
				return
			case <-time.After(20 * time.Second):
			}
			jetzt := time.Now().Round(0)
			if jetzt.Sub(letzte) > time.Minute {
				raw.Close()
				return
			}
			letzte = jetzt
			if time.Since(zuletzt) > 2*time.Minute {
				zuletzt = time.Now()
				_ = conn.sende(0, pbInt(2, conn.gelesen()))
			}
		}
	}()
	r := bufio.NewReader(raw)
	_ = raw.SetReadDeadline(time.Now().Add(30 * time.Second))
	if v, err := r.ReadByte(); err != nil {
		return err
	} else if v < 38 {
		return fmt.Errorf("unbekannte Version %d", v)
	}
	for {
		_ = raw.SetReadDeadline(time.Now().Add(5 * time.Minute))
		tag, body, err := leseMCS(r)
		if err != nil {
			return err
		}
		conn.zaehle()
		switch tag {
		case 0:
			_ = conn.sende(1, pbInt(2, conn.gelesen()))
		case 3: // Anmeldung beantwortet
			if f := pbLese(body); len(f[3]) > 0 {
				_ = p.st.update(func(g *Geheim) {
					if g.Push != nil {
						n := *g.Push
						n.Reg = nil // Google kennt uns nicht mehr → neu registrieren
						g.Push = &n
					}
				})
				return errors.New("Google hat die Anmeldung abgelehnt")
			}
			p.mu.Lock()
			neu := p.bekannt != reg.Token
			p.mu.Unlock()
			if neu {
				if err := p.anBlink(ctx, "/clients/{client}/update", map[string]string{"app_version": "60.0 (29834864)", "os_version": "14",
					"client_name": "HausBlick", "notification_key": reg.Token}); err != nil {
					return err
				}
				p.mu.Lock()
				p.bekannt = reg.Token
				p.mu.Unlock()
			}
			logf("Schnelles Klingeln verbunden")
			p.setze(true, "")
		case 4:
			return errors.New("vom Server beendet")
		case 8:
			p.nachricht(ctx, reg, body)
		}
	}
}

func (p *Push) nachricht(ctx context.Context, reg *PushReg, body []byte) {
	f := pbLese(body)
	id := f.text(9)
	d := p.st.get().Push
	if d == nil {
		return
	}
	for _, x := range d.IDs {
		if x == id && id != "" {
			return
		}
	}
	if id != "" {
		_ = p.st.update(func(g *Geheim) {
			if g.Push != nil {
				n := *g.Push
				n.IDs = append(append([]string{}, n.IDs...), id)
				n.IDs = n.IDs[max(0, len(n.IDs)-50):]
				g.Push = &n
			}
		})
	}
	kopf := map[string]string{}
	for _, a := range f[7] {
		e := pbLese(a.b)
		kopf[e.text(1)] = e.text(2)
	}
	klar, err := entschluessle(f.bytes(21), kopf["crypto-key"], kopf["encryption"], reg)
	if err != nil {
		logf("Push-Nachricht nicht lesbar: %v", err)
		return
	}
	m := map[string]any{}
	flach(klar, m, 0)
	t := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k]; ok && v != nil {
				if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
					return s
				}
			}
		}
		return ""
	}
	typ, kat := strings.ToLower(t("event_type", "type")), strings.ToLower(t("category"))
	logf("Push von Blink: Art %q, Gruppe %q", typ, kat)
	if q := strings.ToLower(t("return_receipt")); (q == "true" || q == "1") && t("unique_id", "transaction_id") != "" {
		tid := t("unique_id", "transaction_id")
		go func() {
			if err := p.anBlink(ctx, "/api/v2/notification", map[string]string{"transaction_id": tid, "status": "RECEIVED"}); err != nil {
				logf("Push-Empfang bestätigen: %v", err)
			}
		}()
	}
	klingel := typ == "button_press"
	if !klingel && typ != "pir" && typ != "cv_motion" && !(kat == "motion" && (typ == "cloud_motion" || typ == "cam2sm_motion")) {
		return
	}
	zeit, err := time.Parse(time.RFC3339, t("created_at"))
	if err != nil {
		zeit = time.Now()
		if ms := f.zahl(18); ms > 0 {
			zeit = time.UnixMilli(int64(ms))
		}
	}
	p.w.vonPush(t("camera_id", "camera", "device_id", "target_id"), t("network_id", "network"), t("camera_name", "device_name"), zeit, klingel)
}

// flach sammelt alle Felder ein; Blink verpackt sie je nach Weg mehrfach, teils als Text.
func flach(v any, out map[string]any, tiefe int) {
	if tiefe > 5 {
		return
	}
	var b []byte
	switch x := v.(type) {
	case []byte:
		b = x
	case string:
		b = []byte(x)
	}
	if b != nil {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		v = nil
		if d.Decode(&v) != nil {
			return
		}
	}
	m, _ := v.(map[string]any)
	for k, x := range m {
		switch k {
		case "data", "payload", "message", "notification":
			flach(x, out, tiefe+1)
		default:
			if _, da := out[k]; !da {
				out[k] = x
			}
		}
	}
}

/* ---------- Registrierung bei Google ---------- */

func (p *Push) google(ctx context.Context, u, art string, kopf map[string]string, body []byte) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", art)
	for k, v := range kopf {
		r.Header.Set(k, v)
	}
	resp, err := p.hc.Do(r)
	if err != nil {
		return nil, netzFehler("Google", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err == nil && resp.StatusCode != 200 {
		err = fmt.Errorf("Google lehnt die Registrierung ab (%s, Code %d)", r.URL.Host, resp.StatusCode)
	}
	return b, err
}

// nur der Fehlername, nie die ganze Antwort (sie könnte das Token enthalten)
var googleGrund = regexp.MustCompile(`Error=[A-Za-z_]{1,40}`)

var registrierPause = 1500 * time.Millisecond

func (p *Push) registriere(ctx context.Context) (*PushReg, error) {
	chrome := cat(pbInt(1, 1), pbText(2, "94.0.4606.51"), pbInt(3, 1))
	geraet := cat(pbInt(2, 0), pbInt(9, 0), pbInt(12, 3), pbBytes(13, chrome))
	b, err := p.google(ctx, gcmBase+"/checkin", "application/x-protobuf", nil,
		cat(pbBytes(4, geraet), pbInt(7, 0), pbText(12, "Europe/Berlin"), pbInt(14, 3), pbInt(20, 0), pbInt(22, 0)))
	if err != nil {
		return nil, err
	}
	f := pbLese(b)
	reg := &PushReg{Android: f.zahl(7), Security: f.zahl(8), Auth: zufall(16)}
	if reg.Android == 0 || reg.Security == 0 {
		return nil, errors.New("Google hat keine Gerätekennung vergeben")
	}
	aid := strconv.FormatUint(reg.Android, 10)
	anfrage := []byte(neturl.Values{"app": {"org.chromium.linux"}, "X-subtype": {"wp:receiver.push.com#" + strings.ToLower(uuid4())}, "device": {aid}, "sender": {fcmSender}}.Encode())
	gcm := ""
	for versuch := 1; gcm == ""; versuch++ {
		b, err = p.google(ctx, gcmBase+"/c2dm/register3", "application/x-www-form-urlencoded",
			map[string]string{"Authorization": "AidLogin " + aid + ":" + strconv.FormatUint(reg.Security, 10)}, anfrage)
		if err != nil {
			return nil, err
		}
		antwort := strings.TrimSpace(string(b))
		if t, ok := strings.CutPrefix(antwort, "token="); ok && t != "" {
			gcm = t
			break
		}
		// Neue Kennungen lehnt Google anfangs oft ab (PHONE_REGISTRATION_ERROR): mit derselben Kennung nachfassen.
		grund := googleGrund.FindString(antwort)
		logf("Google-Registrierung, Versuch %d: %s", versuch, grund)
		if versuch >= 10 {
			return nil, fmt.Errorf("Google hat kein Empfangs-Token vergeben (%s)", grund)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(registrierPause):
		}
	}
	fid := zufall(17)
	fid[0] = 0x70 | fid[0]&0x0f
	leer := base64.StdEncoding.EncodeToString([]byte(`{"heartbeats":[],"version":2}`))
	j, _ := json.Marshal(map[string]string{"appId": fbApp, "authVersion": "FIS_v2", "fid": b64.EncodeToString(fid)[:22], "sdkVersion": "w:0.6.6"})
	b, err = p.google(ctx, fisBase+"/v1/projects/"+fbProjekt+"/installations", "application/json", map[string]string{"x-firebase-client": leer, "x-goog-api-key": fbKey}, j)
	if err != nil {
		return nil, err
	}
	var inst struct{ AuthToken struct{ Token string } }
	if json.Unmarshal(b, &inst); inst.AuthToken.Token == "" {
		return nil, errors.New("Firebase-Anmeldung ohne Ergebnis")
	}
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	reg.Priv = priv.Bytes()
	j, _ = json.Marshal(map[string]any{"web": map[string]string{"auth": b64.EncodeToString(reg.Auth),
		"endpoint": "https://fcm.googleapis.com/fcm/send/" + gcm, "p256dh": b64.EncodeToString(priv.PublicKey().Bytes())}})
	b, err = p.google(ctx, regBase+"/v1/projects/"+fbProjekt+"/registrations", "application/json",
		map[string]string{"x-goog-api-key": fbKey, "x-goog-firebase-installations-auth": inst.AuthToken.Token}, j)
	if err != nil {
		return nil, err
	}
	var erg struct{ Token string }
	if json.Unmarshal(b, &erg); erg.Token == "" {
		return nil, errors.New("Firebase-Registrierung ohne Ergebnis")
	}
	reg.Token = erg.Token
	return reg, nil
}

/* ---------- Entschlüsselung (Web Push, „aesgcm“) ---------- */

func kopfWert(h, name string) []byte {
	for _, t := range strings.FieldsFunc(h, func(r rune) bool { return r == ';' || r == ',' }) {
		if k, v, ok := strings.Cut(strings.TrimSpace(t), "="); ok && k == name {
			v = strings.NewReplacer("+", "-", "/", "_", "=", "", `"`, "").Replace(v)
			b, _ := b64.DecodeString(v)
			return b
		}
	}
	return nil
}

func webpushSchluessel(geheim, auth, salt, empf, send []byte) (cipher.AEAD, []byte, error) {
	ikm, err := hkdf.Key(sha256.New, geheim, auth, "Content-Encoding: auth\x00", 32)
	if err != nil {
		return nil, nil, err
	}
	ctx := "P-256\x00" + string(binary.BigEndian.AppendUint16(nil, uint16(len(empf)))) + string(empf) +
		string(binary.BigEndian.AppendUint16(nil, uint16(len(send)))) + string(send)
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aesgcm\x00"+ctx, 16)
	if err != nil {
		return nil, nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00"+ctx, 12)
	if err != nil {
		return nil, nil, err
	}
	bl, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	g, err := cipher.NewGCM(bl)
	return g, nonce, err
}

func entschluessle(roh []byte, cryptoKey, encryption string, reg *PushReg) ([]byte, error) {
	dh, salt := kopfWert(cryptoKey, "dh"), kopfWert(encryption, "salt")
	pub, err := ecdh.P256().NewPublicKey(dh)
	if err != nil || len(salt) != 16 {
		return nil, errors.New("Schlüsselangaben fehlen")
	}
	priv, err := ecdh.P256().NewPrivateKey(reg.Priv)
	if err != nil {
		return nil, err
	}
	geheim, err := priv.ECDH(pub)
	if err != nil {
		return nil, err
	}
	g, nonce, err := webpushSchluessel(geheim, reg.Auth, salt, priv.PublicKey().Bytes(), dh)
	if err != nil {
		return nil, err
	}
	const satz = 4096 + 16
	var out []byte
	for i := uint64(0); len(roh) > 0; i++ {
		n := min(satz, len(roh))
		iv := bytes.Clone(nonce)
		binary.BigEndian.PutUint64(iv[4:], binary.BigEndian.Uint64(iv[4:])^i)
		t, err := g.Open(nil, iv, roh[:n], nil)
		if err != nil {
			return nil, errors.New("Entschlüsselung fehlgeschlagen")
		}
		if len(t) < 2 || int(binary.BigEndian.Uint16(t))+2 > len(t) {
			return nil, errors.New("ungültige Füllung")
		}
		out = append(out, t[2+int(binary.BigEndian.Uint16(t)):]...)
		roh = roh[n:]
	}
	return out, nil
}

/* ---------- Übertragungsformat (Protocol Buffers über MCS) ---------- */

type mcs struct {
	c  net.Conn
	mu sync.Mutex
	n  uint64
}

func (m *mcs) zaehle()         { m.mu.Lock(); m.n++; m.mu.Unlock() }
func (m *mcs) gelesen() uint64 { m.mu.Lock(); defer m.mu.Unlock(); return m.n }

func (m *mcs) sende(tag byte, body []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.c.SetWriteDeadline(time.Now().Add(15 * time.Second))
	_, err := m.c.Write(append(binary.AppendUvarint([]byte{tag}, uint64(len(body))), body...))
	return err
}

func (m *mcs) anmelden(reg *PushReg, ids []string) error {
	aid := strconv.FormatUint(reg.Android, 10)
	b := cat(pbText(1, "chrome-94.0.4606.51"), pbText(2, "mcs.android.com"), pbText(3, aid), pbText(4, aid),
		pbText(5, strconv.FormatUint(reg.Security, 10)), pbText(6, "android-"+strconv.FormatUint(reg.Android, 16)),
		pbBytes(8, cat(pbText(1, "new_vc"), pbText(2, "1"))))
	for _, id := range ids {
		b = append(b, pbText(10, id)...)
	}
	b = append(b, cat(pbInt(12, 0), pbInt(14, 1), pbInt(16, 2), pbInt(17, 1))...)
	if _, err := m.c.Write([]byte{41}); err != nil {
		return err
	}
	return m.sende(2, b)
}

func leseMCS(r *bufio.Reader) (byte, []byte, error) {
	tag, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return 0, nil, err
	}
	if n > 4<<20 {
		return 0, nil, errors.New("Nachricht zu groß")
	}
	b := make([]byte, n)
	_, err = io.ReadFull(r, b)
	return tag, b, err
}

func cat(t ...[]byte) []byte { return bytes.Join(t, nil) }
func pbInt(n int, v uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(n)<<3), v)
}
func pbBytes(n int, v []byte) []byte {
	return append(binary.AppendUvarint(binary.AppendUvarint(nil, uint64(n)<<3|2), uint64(len(v))), v...)
}
func pbText(n int, s string) []byte { return pbBytes(n, []byte(s)) }

type pbWert struct {
	v uint64
	b []byte
}
type pbFelder map[int][]pbWert

func (f pbFelder) zahl(n int) uint64 {
	if len(f[n]) == 0 {
		return 0
	}
	return f[n][0].v
}
func (f pbFelder) bytes(n int) []byte {
	if len(f[n]) == 0 {
		return nil
	}
	return f[n][0].b
}
func (f pbFelder) text(n int) string { return string(f.bytes(n)) }

func pbLese(b []byte) pbFelder {
	f := pbFelder{}
	for len(b) > 0 {
		k, n := binary.Uvarint(b)
		if n <= 0 {
			break
		}
		b = b[n:]
		w := pbWert{}
		switch k & 7 {
		case 0:
			if w.v, n = binary.Uvarint(b); n <= 0 {
				return f
			}
			b = b[n:]
		case 1:
			if len(b) < 8 {
				return f
			}
			w.v, b = binary.LittleEndian.Uint64(b), b[8:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || l > uint64(len(b)-n) {
				return f
			}
			w.b, b = b[n:n+int(l)], b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return f
			}
			w.v, b = uint64(binary.LittleEndian.Uint32(b)), b[4:]
		default:
			return f
		}
		f[int(k>>3)] = append(f[int(k>>3)], w)
	}
	return f
}

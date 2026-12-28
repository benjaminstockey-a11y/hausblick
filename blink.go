package main

// Anbindung an Blink. Blink bietet keine offizielle Schnittstelle für eigene Programme; Anmeldung und
// Adressen folgen dem quelloffenen Projekt blinkpy (MIT-Lizenz, github.com/fronzbot/blinkpy).

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	neturl "net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	oauthBase = "https://api.oauth.blink.com"
	restProd  = "https://rest-prod.immedia-semi.com"
	restURL   = func(tier string) string { return "https://rest-" + tier + ".immedia-semi.com" }
)

const (
	redirectURI = "immedia-blink://applinks.blink.com/signin/callback"
	uaBrowser   = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1"
	uaToken     = "Blink/2511191620 CFNetwork/3860.200.71 Darwin/25.1.0"
	uaRest      = "27.0ANDROID_28373244"
)

type BlinkTokens struct {
	Access  string `json:"access"`
	Refresh string `json:"refresh"`
	Expires int64  `json:"expires"`
	Tier    string `json:"tier"`
	Account int64  `json:"account"`
	Email   string `json:"email"`
}

type Kamera struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Art      string `json:"art"` // default, mini, doorbell
	Typ      string `json:"typ"`
	Netz     int64  `json:"-"`
	Serial   string `json:"-"`
	Thumb    string `json:"thumb"`
	Online   bool   `json:"online"`
	Wacht    bool   `json:"wacht"`    // Bewegungserkennung an und System scharf
	Akku     string `json:"akku"`     // ok, low oder leer (Netzbetrieb)
	Haustuer bool   `json:"haustuer"` // Türklingel an der Haustür
	rawID    int64
}

type Blink struct {
	st      *Store
	hc      *http.Client
	tokMu   sync.Mutex
	camMu   sync.Mutex
	cams    []Kamera
	module  []syncModul
	netze   []Netz
	camsAt  time.Time
	loginMu sync.Mutex
	pend    *pending
}

type Netz struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Scharf bool   `json:"scharf"`
}

type syncModul struct{ ID, Netz int64 }

func (b *Blink) syncModule() []syncModul {
	b.camMu.Lock()
	defer b.camMu.Unlock()
	return b.module
}

type pending struct {
	hc             *http.Client
	csrf, verifier string
	email, hwid    string
	at             time.Time
}

var (
	errAbgemeldet = errors.New("Die Blink-Anmeldung ist abgelaufen. Bitte neu anmelden.")
	errCode       = errors.New("code")
)

func newBlink(st *Store) *Blink { return &Blink{st: st, hc: &http.Client{Timeout: 20 * time.Second}} }

func uuid4() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return strings.ToUpper(fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]))
}

/* ---------- Anmeldung ---------- */

var csrfRe = regexp.MustCompile(`(?is)<script\b([^>]*\bid=["']oauth-args["'][^>]*)>(.*?)</script>`)

func noRedirect(c *http.Client) *http.Client {
	n := *c
	n.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &n
}

func do(c *http.Client, method, u string, form neturl.Values, h map[string]string) (*http.Response, []byte, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r, err := http.NewRequest(method, u, body)
	if err != nil {
		return nil, nil, err
	}
	for k, v := range h {
		r.Header.Set(k, v)
	}
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.Do(r)
	if err != nil {
		return nil, nil, netzFehler("Blink", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp, b, err
}

func netzFehler(wer string, err error) error {
	var ue *neturl.Error
	if errors.As(err, &ue) {
		err = ue.Err // Adresse weglassen
	}
	logf("%s nicht erreichbar: %v", wer, err)
	return fmt.Errorf("%s ist nicht erreichbar. Prüfe die Internetverbindung.", wer)
}

func seite() map[string]string {
	return map[string]string{"User-Agent": uaBrowser, "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", "Accept-Language": "en-US,en;q=0.9"}
}
func formKopf() map[string]string {
	return map[string]string{"User-Agent": uaBrowser, "Accept": "*/*", "Origin": oauthBase, "Referer": oauthBase + "/oauth/v2/signin"}
}

// login meldet an. errCode heißt: Blink hat einen Bestätigungscode verschickt, weiter mit confirm.
func (b *Blink) login(email, pass string) error {
	b.loginMu.Lock()
	defer b.loginMu.Unlock()
	hw := b.st.get().HardwareID
	if hw == "" {
		hw = uuid4()
		if err := b.st.update(func(g *Geheim) { g.HardwareID = hw }); err != nil {
			return errors.New("Die Einstellungen konnten nicht gespeichert werden.")
		}
	}
	jar, _ := cookiejar.New(nil)
	p := &pending{hc: &http.Client{Timeout: 25 * time.Second, Jar: jar}, email: email, hwid: hw, at: time.Now()}
	raw := make([]byte, 32)
	rand.Read(raw)
	p.verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(p.verifier))
	q := neturl.Values{"app_brand": {"blink"}, "app_version": {"50.1"}, "client_id": {"ios"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"device_brand": {"Apple"}, "device_model": {"iPhone16,1"}, "device_os_version": {"26.1"},
		"hardware_id": {hw}, "redirect_uri": {redirectURI}, "response_type": {"code"}, "scope": {"client"}}
	resp, _, err := do(p.hc, "GET", oauthBase+"/oauth/v2/authorize?"+q.Encode(), nil, seite())
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return blinkUnerwartet("Anmeldung Schritt 1", resp.StatusCode)
	}
	resp, body, err := do(p.hc, "GET", oauthBase+"/oauth/v2/signin", nil, seite())
	if err != nil {
		return err
	}
	if m := csrfRe.FindSubmatch(body); m != nil {
		var args map[string]any
		_ = json.Unmarshal(m[2], &args)
		p.csrf, _ = args["csrf-token"].(string)
	}
	if p.csrf == "" {
		return blinkUnerwartet("Anmeldung Schritt 2", resp.StatusCode)
	}
	resp, body, err = do(noRedirect(p.hc), "POST", oauthBase+"/oauth/v2/signin",
		neturl.Values{"username": {email}, "password": {pass}, "csrf-token": {p.csrf}}, formKopf())
	if err != nil {
		return err
	}
	logf("Blink-Anmeldung: Status %d", resp.StatusCode)
	switch {
	case resp.StatusCode == 412:
		b.pend = p
		return errCode
	case resp.StatusCode == 202:
		var j map[string]any
		_ = json.Unmarshal(body, &j)
		if j["tsv_state"] != nil || j["tsv_methods"] != nil || j["next_time_in_secs"] != nil {
			b.pend = p
			return errCode
		}
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return b.finish(p)
	case resp.StatusCode == 429:
		return errors.New("Blink nimmt gerade keine weiteren Anmeldungen an. Warte etwa eine Stunde.")
	case resp.StatusCode == 400 || resp.StatusCode == 401 || resp.StatusCode == 403:
		return errors.New("Blink hat die Anmeldung abgelehnt. Prüfe E-Mail und Passwort.")
	}
	return blinkUnerwartet("Anmeldung Schritt 3", resp.StatusCode)
}

func blinkUnerwartet(wo string, code int) error {
	logf("Blink, %s: unerwartete Antwort %d", wo, code)
	return fmt.Errorf("Blink antwortet anders als erwartet (%s, Code %d). Möglicherweise hat Blink etwas umgestellt.", wo, code)
}

func (b *Blink) confirm(code string) error {
	b.loginMu.Lock()
	defer b.loginMu.Unlock()
	p := b.pend
	if p == nil || time.Since(p.at) > 15*time.Minute {
		b.pend = nil
		return errors.New("Die Anmeldung ist abgelaufen. Bitte noch einmal von vorn.")
	}
	resp, body, err := do(p.hc, "POST", oauthBase+"/oauth/v2/2fa/verify",
		neturl.Values{"2fa_code": {code}, "csrf-token": {p.csrf}, "remember_me": {"false"}}, formKopf())
	if err != nil {
		return err
	}
	var j struct{ Status string }
	_ = json.Unmarshal(body, &j)
	logf("Blink-Bestätigungscode: Status %d", resp.StatusCode)
	if resp.StatusCode != 201 || j.Status != "auth-completed" {
		return errors.New("Der Code wurde nicht angenommen. Prüfe die Ziffern oder fordere einen neuen an.")
	}
	b.pend = nil
	return b.finish(p)
}

func (b *Blink) finish(p *pending) error {
	resp, _, err := do(noRedirect(p.hc), "GET", oauthBase+"/oauth/v2/authorize", nil, formKopf())
	if err != nil {
		return err
	}
	loc, _ := neturl.Parse(resp.Header.Get("Location"))
	code := ""
	if loc != nil {
		code = loc.Query().Get("code")
	}
	if code == "" {
		return blinkUnerwartet("Anmeldung Schritt 4", resp.StatusCode)
	}
	t, status, err := b.token(p.hc, neturl.Values{"app_brand": {"blink"}, "client_id": {"ios"}, "code": {code},
		"code_verifier": {p.verifier}, "grant_type": {"authorization_code"}, "hardware_id": {p.hwid},
		"redirect_uri": {redirectURI}, "scope": {"client"}})
	if err != nil {
		return err
	}
	if t == nil {
		return blinkUnerwartet("Anmeldung Schritt 5", status)
	}
	resp, body, err := do(b.hc, "GET", restProd+"/api/v1/users/tier_info", nil,
		map[string]string{"Authorization": "Bearer " + t.Access, "User-Agent": uaRest})
	if err != nil {
		return err
	}
	var ti struct {
		Tier    string `json:"tier"`
		Account int64  `json:"account_id"`
	}
	if json.Unmarshal(body, &ti) != nil || !regexp.MustCompile(`^[a-z0-9-]+$`).MatchString(ti.Tier) || ti.Account == 0 {
		return blinkUnerwartet("Kontodaten", resp.StatusCode)
	}
	t.Tier, t.Account, t.Email = ti.Tier, ti.Account, p.email
	b.camMu.Lock()
	b.cams = nil
	b.camMu.Unlock()
	logf("Blink angemeldet (Region %s)", t.Tier)
	b.tokMu.Lock()
	defer b.tokMu.Unlock()
	return b.st.update(func(g *Geheim) { g.Blink = t })
}

func (b *Blink) token(c *http.Client, f neturl.Values) (*BlinkTokens, int, error) {
	resp, body, err := do(c, "POST", oauthBase+"/oauth/token", f, map[string]string{"User-Agent": uaToken, "Accept": "*/*"})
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

// tokens liefert gültige Zugangsdaten und erneuert sie bei Bedarf (alt = abgelehntes Token).
func (b *Blink) tokens(alt string) (*BlinkTokens, error) {
	b.tokMu.Lock()
	defer b.tokMu.Unlock()
	g := b.st.get()
	if g.Blink == nil {
		return nil, errAbgemeldet
	}
	cur := *g.Blink
	if cur.Access != alt && cur.Expires-time.Now().Unix() > 60 {
		return &cur, nil
	}
	t, status, err := b.token(b.hc, neturl.Values{"grant_type": {"refresh_token"}, "refresh_token": {cur.Refresh},
		"client_id": {"ios"}, "scope": {"client"}, "hardware_id": {g.HardwareID}})
	if err != nil {
		return nil, err
	}
	if t == nil {
		logf("Blink-Anmeldung erneuern: Status %d", status)
		if status == 400 || status == 401 || status == 403 {
			_ = b.st.update(func(g *Geheim) { g.Blink = nil })
			return nil, errAbgemeldet
		}
		return nil, fmt.Errorf("Blink ist gerade gestört (Code %d). Versuch es später noch einmal.", status)
	}
	if t.Refresh == "" {
		t.Refresh = cur.Refresh
	}
	t.Tier, t.Account, t.Email = cur.Tier, cur.Account, cur.Email
	_ = b.st.update(func(g *Geheim) { g.Blink = t })
	return t, nil
}

func (b *Blink) logout() error {
	b.camMu.Lock()
	b.cams = nil
	b.camMu.Unlock()
	return b.st.update(func(g *Geheim) { g.Blink = nil })
}

/* ---------- Abfragen ---------- */

func (b *Blink) call(ctx context.Context, method, path string, payload any) ([]byte, int, error) {
	alt := ""
	for versuch := 0; ; versuch++ {
		t, err := b.tokens(alt)
		if err != nil {
			return nil, 0, err
		}
		p := strings.ReplaceAll(path, "{acc}", strconv.FormatInt(t.Account, 10))
		var body io.Reader
		if payload != nil {
			j, _ := json.Marshal(payload)
			body = bytes.NewReader(j)
		}
		r, err := http.NewRequestWithContext(ctx, method, restURL(t.Tier)+p, body)
		if err != nil {
			return nil, 0, err
		}
		r.Header.Set("Authorization", "Bearer "+t.Access)
		r.Header.Set("Content-Type", "application/json")
		resp, err := b.hc.Do(r)
		if err != nil {
			return nil, 0, netzFehler("Blink", err)
		}
		out, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if err != nil {
			return nil, 0, netzFehler("Blink", err)
		}
		if resp.StatusCode == 401 && versuch == 0 {
			alt = t.Access
			continue
		}
		return out, resp.StatusCode, nil
	}
}

func blinkMeldung(body []byte, code int) error {
	var m struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &m)
	logf("Blink lehnt ab: %d %s", code, m.Message)
	if strings.Contains(strings.ToLower(m.Message), "busy") {
		return errors.New("Die Kamera ist gerade beschäftigt. Warte einen Moment und versuch es noch einmal.")
	}
	if m.Message != "" {
		return fmt.Errorf("Blink meldet: %s", m.Message)
	}
	return fmt.Errorf("Blink hat die Anfrage abgelehnt (Code %d).", code)
}

type rohKamera struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Network   int64           `json:"network_id"`
	Type      string          `json:"type"`
	Status    string          `json:"status"`
	Battery   string          `json:"battery"`
	Thumbnail json.RawMessage `json:"thumbnail"`
	Serial    string          `json:"serial"`
	Enabled   bool            `json:"enabled"`
}

func (b *Blink) kameras(frisch bool) ([]Kamera, error) {
	b.camMu.Lock()
	defer b.camMu.Unlock()
	alter := time.Since(b.camsAt)
	if b.cams != nil && (alter < 5*time.Second || (!frisch && alter < 50*time.Second)) {
		return b.cams, nil
	}
	body, code, err := b.call(context.Background(), "GET", "/api/v3/accounts/{acc}/homescreen", nil)
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, blinkMeldung(body, code)
	}
	var h struct {
		Cameras, Owls, Doorbells []rohKamera
		Networks                 []struct {
			ID    int64
			Name  string
			Armed bool
		}
		Module []struct {
			ID      int64  `json:"id"`
			Netz    int64  `json:"network_id"`
			Enabled bool   `json:"local_storage_enabled"`
			Status  string `json:"local_storage_status"`
		} `json:"sync_modules"`
	}
	if err := json.Unmarshal(body, &h); err != nil {
		logf("Kameraliste nicht lesbar: %v", err)
		return nil, errors.New("Die Kameraliste von Blink ist nicht lesbar.")
	}
	scharf := map[int64]bool{}
	b.netze = []Netz{}
	for _, n := range h.Networks {
		b.netze = append(b.netze, Netz{n.ID, n.Name, n.Armed})
		scharf[n.ID] = n.Armed
	}
	b.module = nil
	for _, m := range h.Module {
		if m.Enabled && m.Status == "active" {
			b.module = append(b.module, syncModul{m.ID, m.Netz})
		}
	}
	out := []Kamera{}
	add := func(l []rohKamera, art string) {
		for _, c := range l {
			k := Kamera{ID: art + "-" + strconv.FormatInt(c.ID, 10), rawID: c.ID, Name: c.Name, Art: art, Typ: c.Type, Netz: c.Network, Serial: c.Serial}
			k.Online = c.Status == "" || c.Status == "online" || c.Status == "done"
			k.Wacht = c.Enabled && scharf[c.Network]
			if art != "mini" {
				k.Akku = strings.ToLower(c.Battery)
			}
			k.Thumb = thumbPath(strings.Trim(string(c.Thumbnail), `"`), k)
			out = append(out, k)
		}
	}
	add(h.Cameras, "default")
	add(h.Owls, "mini")
	add(h.Doorbells, "doorbell")
	if len(out) != len(b.cams) {
		for _, k := range out {
			logf("Kamera gefunden: Art %s, Modell %s, online %v, Akku %q", k.Art, k.Typ, k.Online, k.Akku)
		}
	}
	b.cams, b.camsAt = out, time.Now()
	return out, nil
}

func thumbPath(t string, k Kamera) string {
	if t == "" || t == "null" {
		return ""
	}
	if _, err := strconv.ParseInt(t, 10, 64); err == nil {
		return fmt.Sprintf("/api/v3/media/accounts/{acc}/networks/%d/%s/%d/thumbnail/thumbnail.jpg?ts=%s&ext=", k.Netz, k.Typ, k.rawID, t)
	}
	t = strings.ReplaceAll(t, `\u0026`, "&")
	if u, err := neturl.Parse(t); err != nil || u.IsAbs() || !strings.HasPrefix(t, "/") {
		return "" // nur Pfade auf dem Blink-Server selbst
	}
	if strings.HasSuffix(t, "&ext=") {
		return t
	}
	return t + ".jpg"
}

func (b *Blink) kamera(id string) (Kamera, error) {
	l, err := b.kameras(false)
	if err != nil {
		return Kamera{}, err
	}
	for _, k := range l {
		if k.ID == id {
			return k, nil
		}
	}
	return Kamera{}, errors.New("Diese Kamera gibt es nicht mehr.")
}

func (k Kamera) pfad() string {
	switch k.Art {
	case "mini":
		return fmt.Sprintf("/api/v1/accounts/{acc}/networks/%d/owls/%d", k.Netz, k.rawID)
	case "doorbell":
		return fmt.Sprintf("/api/v1/accounts/{acc}/networks/%d/doorbells/%d", k.Netz, k.rawID)
	}
	return fmt.Sprintf("/network/%d/camera/%d", k.Netz, k.rawID)
}

// snap lässt die Kamera ein neues Standbild aufnehmen und wartet, bis es fertig ist.
func (b *Blink) snap(ctx context.Context, k Kamera) error {
	body, code, err := b.call(ctx, "POST", k.pfad()+"/thumbnail", nil)
	if err != nil {
		return err
	}
	if code >= 300 {
		return blinkMeldung(body, code)
	}
	var c struct {
		ID  int64 `json:"id"`
		Net int64 `json:"network_id"`
	}
	_ = json.Unmarshal(body, &c)
	if c.Net == 0 {
		c.Net = k.Netz
	}
	for i := 0; c.ID != 0 && i < 40; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		body, _, err := b.call(ctx, "GET", fmt.Sprintf("/network/%d/command/%d", c.Net, c.ID), nil)
		if err != nil {
			return err
		}
		var s struct {
			Complete bool `json:"complete"`
			Code     int  `json:"status_code"`
		}
		_ = json.Unmarshal(body, &s)
		if s.Code != 0 && s.Code != 908 {
			return errors.New("Die Kamera konnte kein neues Bild aufnehmen.")
		}
		if s.Complete {
			b.camMu.Lock()
			b.camsAt = time.Time{}
			b.camMu.Unlock()
			return nil
		}
	}
	if c.ID == 0 {
		return errors.New("Blink hat keinen Auftrag für ein neues Bild angelegt.")
	}
	return errors.New("Die Kamera antwortet nicht.")
}

func (b *Blink) systeme() ([]Netz, error) {
	if _, err := b.kameras(false); err != nil {
		return nil, err
	}
	b.camMu.Lock()
	defer b.camMu.Unlock()
	return b.netze, nil
}

// schaerfe schaltet alle Blink-Systeme des Kontos scharf oder unscharf und wartet auf die Bestätigung.
func (b *Blink) schaerfe(ctx context.Context, an bool) error {
	netze, err := b.systeme()
	if err != nil {
		return err
	}
	was := "disarm"
	if an {
		was = "arm"
	}
	for _, n := range netze {
		if n.Scharf == an {
			continue
		}
		body, code, err := b.call(ctx, "POST", fmt.Sprintf("/api/v1/accounts/{acc}/networks/%d/state/%s", n.ID, was), nil)
		if err != nil {
			return err
		}
		if code >= 300 {
			return blinkMeldung(body, code)
		}
		logf("Blink-System: %s", was)
		var c struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(body, &c)
		fertig := c.ID == 0
		for i := 0; !fertig && i < 20; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			if body, _, err = b.call(ctx, "GET", fmt.Sprintf("/network/%d/command/%d", n.ID, c.ID), nil); err != nil {
				return err
			}
			var s struct{ Complete bool }
			_ = json.Unmarshal(body, &s)
			fertig = s.Complete
		}
		if !fertig {
			return errors.New("Blink bestätigt das Umschalten nicht. Prüfe den Zustand in der Blink-App.")
		}
	}
	b.camMu.Lock()
	b.camsAt = time.Time{}
	b.camMu.Unlock()
	return nil
}

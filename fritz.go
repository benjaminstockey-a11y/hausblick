package main

// Fritzbox: neue Geräte melden, Ausfälle melden, zeigen wer im WLAN ist, Anrufe anzeigen, ans Abschließen erinnern.
// HausBlick liest nur. Einzige Ausnahme ist die Internetsperre eines Geräts, und die nur mit Finger oder PIN.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"html"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	fritzPort    = "49443" // Schnittstelle für Programme, verschlüsselt
	fritzRufPort = "1012"  // Anrufmonitor, wird am Telefon mit #96*5* eingeschaltet
	taktFritz    = 30 * time.Second
	wegNach      = 3 * time.Minute // so lange offline gilt ein Gerät als ausgefallen
	fortNach     = 5 * time.Minute // Handys schlafen: erst dann „nicht im WLAN“
	fritzPause   = 10 * time.Minute
	rufNeu       = time.Minute
	taktMesh     = 2 * time.Minute
	riegelPruef  = 3 * time.Second
	fernTakt     = 5 * time.Minute // von unterwegs selten fragen, das schont Akku und Datenvolumen
	// „fritz.box“ gibt es auch im Internet. Verbunden wird deshalb nur mit Adressen im eigenen Netz.
	fritzErlaubt = func(ip net.IP) bool { return ip.IsPrivate() }
)

type FritzZugang struct {
	Adresse    string   `json:"adresse"`
	Benutzer   string   `json:"benutzer"`
	Passwort   string   `json:"passwort"`
	Schluessel string   `json:"schluessel"` // Fingerabdruck des Zertifikats von der Einrichtung
	Namen      []string `json:"namen,omitempty"`
}

var (
	errFritzFern      = errors.New("Die Fritzbox ist nicht erreichbar. " + wahl(istHandy, "Ist das Handy im WLAN zu Hause?", "Ist der Laptop im Heimnetz?"))
	errFritzWeg       = errors.New("Die Fritzbox ist nur zu Hause im WLAN erreichbar.")
	errFritzLogin     = errors.New("Die Fritzbox lehnt die Anmeldung ab. Prüfe Benutzername und Kennwort und ob in der Fritzbox „Zugriff für Apps erlauben“ eingeschaltet ist.")
	errFritzRecht     = errors.New("Diesem Fritzbox-Benutzer fehlt ein Recht. Schalte bei ihm „FRITZ!Box Einstellungen“ ein.")
	errFritzAndere    = errors.New("Diese Fritzbox weist sich anders aus als bei der Einrichtung. HausBlick hat das Kennwort nicht gesendet. Ist es deine, trenne sie in den Einstellungen und verbinde sie neu.")
	errFritzTaste     = errors.New("Die Fritzbox verlangt dafür eine Bestätigung am Gerät. Sperre es bitte direkt in der Fritzbox.")
	errFritzUnlesbar  = errors.New("Die Antwort der Fritzbox ist nicht lesbar.")
	errFritzGetrennt  = errors.New("Die Fritzbox ist nicht verbunden.")
	errFritzSpeichern = errors.New("Die Angaben konnten nicht gespeichert werden.")
)

/* ---------- Verbindung ---------- */

func fritzWaehle(ctx context.Context, _, adresse string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, a string, _ syscall.RawConn) error {
		h, _, _ := net.SplitHostPort(a)
		if ip := net.ParseIP(h); ip == nil || !fritzErlaubt(ip) {
			return errors.New("Adresse liegt nicht im Heimnetz")
		}
		return nil
	}}
	host, port, err := net.SplitHostPort(adresse)
	if err != nil {
		return nil, err
	}
	err = errors.New("keine Adresse gefunden")
	for _, z := range fritzZiele(ctx, host) {
		var c net.Conn
		if c, err = d.DialContext(ctx, "tcp4", net.JoinHostPort(z, port)); err == nil {
			fritzGut(z)
			return c, nil
		}
	}
	return nil, err
}

// Auf dem Handy löst Android den Namen auf, und die letzte gute Adresse hilft unterwegs über VPN.
var (
	fritzZiele = func(_ context.Context, host string) []string { return []string{host} }
	fritzGut   = func(string) {}
)

type fritzbox struct {
	z  FritzZugang
	hc *http.Client
}

// newFritzbox prüft das Zertifikat selbst: Die Fritzbox stellt es sich meist selbst aus. Beim ersten Mal wird
// sein Fingerabdruck gemerkt (z.Schluessel leer), danach muss er stimmen, bevor eine Anmeldung gesendet wird.
func newFritzbox(z FritzZugang) *fritzbox {
	f := &fritzbox{z: z}
	var mu sync.Mutex
	f.hc = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: fritzWaehle, IdleConnTimeout: 20 * time.Second, TLSClientConfig: &tls.Config{InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				c := cs.PeerCertificates[0]
				s := sha256.Sum256(c.RawSubjectPublicKeyInfo)
				mu.Lock()
				defer mu.Unlock()
				if f.z.Schluessel == "" {
					f.z.Schluessel, f.z.Namen = hex.EncodeToString(s[:]), c.DNSNames
					return nil
				}
				if gleich(f.z.Schluessel, hex.EncodeToString(s[:])) || amtlich(cs, f.z.Namen) {
					return nil
				}
				return errFritzAndere
			}}}}
	return f
}

// amtlich: Mit MyFRITZ! hat die Box ein öffentlich geprüftes Zertifikat, das regelmäßig erneuert wird.
func amtlich(cs tls.ConnectionState, namen []string) bool {
	zw := x509.NewCertPool()
	for _, c := range cs.PeerCertificates[1:] {
		zw.AddCert(c)
	}
	for _, n := range namen {
		if strings.HasSuffix(n, ".myfritz.net") {
			if _, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{DNSName: n, Intermediates: zw}); err == nil {
				return true
			}
		}
	}
	return false
}

func (f *fritzbox) hole(ctx context.Context, methode, weg, aktion, inhalt string) ([]byte, int, error) {
	anmeldung := ""
	for versuch := 0; ; versuch++ {
		r, err := http.NewRequestWithContext(ctx, methode, "https://"+net.JoinHostPort(f.z.Adresse, fritzPort)+weg, strings.NewReader(inhalt))
		if err != nil {
			return nil, 0, errFritzFern
		}
		if aktion != "" {
			r.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
			r.Header.Set("SOAPAction", aktion)
		}
		if anmeldung != "" {
			r.Header.Set("Authorization", anmeldung)
		}
		resp, err := f.hc.Do(r)
		if err != nil {
			if errors.Is(err, errFritzAndere) {
				return nil, 0, errFritzAndere
			}
			return nil, 0, errFritzFern
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil {
			return nil, 0, errFritzFern
		}
		if resp.StatusCode != http.StatusUnauthorized {
			return b, resp.StatusCode, nil
		}
		if versuch > 0 {
			return nil, resp.StatusCode, errFritzLogin
		}
		if anmeldung = digest(resp.Header.Values("WWW-Authenticate"), f.z.Benutzer, f.z.Passwort, methode, weg, hex.EncodeToString(zufall(8))); anmeldung == "" {
			return nil, resp.StatusCode, errFritzLogin
		}
	}
}

var digestRe = regexp.MustCompile(`(\w+)=(?:"([^"]*)"|([^\s,]+))`)

// digest beantwortet die Anmeldefrage; das Kennwort selbst geht dabei nie über die Leitung.
func digest(koepfe []string, benutzer, passwort, methode, weg, cnonce string) string {
	beste, sha := map[string]string(nil), false
	for _, k := range koepfe {
		if len(k) < 7 || !strings.EqualFold(k[:7], "digest ") {
			continue
		}
		m := map[string]string{}
		for _, t := range digestRe.FindAllStringSubmatch(k[7:], -1) {
			m[strings.ToLower(t[1])] = t[2] + t[3]
		}
		switch strings.ToUpper(m["algorithm"]) {
		case "", "MD5":
			if beste == nil {
				beste = m
			}
		case "SHA-256":
			beste, sha = m, true
		}
	}
	if beste == nil {
		return ""
	}
	h := func(s string) string {
		var x hash.Hash = md5.New()
		if sha {
			x = sha256.New()
		}
		io.WriteString(x, s)
		return hex.EncodeToString(x.Sum(nil))
	}
	ha1, ha2 := h(benutzer+":"+beste["realm"]+":"+passwort), h(methode+":"+weg)
	aus := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s"`, strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(benutzer), beste["realm"], beste["nonce"], weg)
	if slices.Contains(strings.FieldsFunc(beste["qop"], func(r rune) bool { return r == ',' || r == ' ' }), "auth") {
		aus += fmt.Sprintf(`, qop=auth, nc=00000001, cnonce="%s", response="%s"`, cnonce, h(ha1+":"+beste["nonce"]+":00000001:"+cnonce+":auth:"+ha2))
	} else {
		aus += fmt.Sprintf(`, response="%s"`, h(ha1+":"+beste["nonce"]+":"+ha2))
	}
	if beste["algorithm"] != "" {
		aus += ", algorithm=" + beste["algorithm"]
	}
	if beste["opaque"] != "" {
		aus += fmt.Sprintf(`, opaque="%s"`, beste["opaque"])
	}
	return aus
}

// frage ruft eine lesende Funktion der Fritzbox auf und liefert ein Feld der Antwort.
func (f *fritzbox) frage(ctx context.Context, weg, dienst, aktion, angaben, feld string) (string, error) {
	urn := "urn:dslforum-org:service:" + dienst
	b, code, err := f.hole(ctx, "POST", weg, urn+"#"+aktion, `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:`+aktion+` xmlns:u="`+urn+`">`+angaben+`</u:`+aktion+`></s:Body></s:Envelope>`)
	if err != nil {
		return "", err
	}
	if code != 200 {
		if nr := xmlFeld(b, "errorCode"); nr == "606" || code == http.StatusForbidden {
			return "", errFritzRecht
		} else if nr == "866" {
			return "", errFritzTaste
		} else {
			return "", fmt.Errorf("Die Fritzbox meldet einen Fehler (Code %d %s).", code, nr)
		}
	}
	return xmlFeld(b, feld), nil
}

func xmlFeld(b []byte, name string) string {
	_, r, da := bytes.Cut(b, []byte("<"+name+">"))
	w, _, zu := bytes.Cut(r, []byte("</"+name+">"))
	if !da || !zu {
		return ""
	}
	return html.UnescapeString(strings.TrimSpace(string(w)))
}

// datei holt eine Liste, deren Adresse die Fritzbox genannt hat – immer von derselben Fritzbox.
func (f *fritzbox) datei(ctx context.Context, adresse string, ziel any) error {
	u, err := neturl.Parse(adresse)
	if err != nil || !strings.HasPrefix(u.Path, "/") {
		return errFritzUnlesbar
	}
	b, code, err := f.hole(ctx, "GET", u.RequestURI(), "", "")
	if err != nil {
		return err
	}
	if code != 200 || xml.Unmarshal(b, ziel) != nil {
		return errFritzUnlesbar
	}
	return nil
}

type fritzHost struct {
	IP       string `xml:"IPAddress"`
	MAC      string `xml:"MACAddress"`
	Aktiv    string `xml:"Active"`
	Name     string `xml:"HostName"`
	Art      string `xml:"InterfaceType"`
	Gast     string `xml:"X_AVM-DE_Guest"`
	VPN      string `xml:"X_AVM-DE_VPN"`
	Gesperrt string `xml:"X_AVM-DE_Disallow"`
}

func (f *fritzbox) geraete(ctx context.Context) ([]fritzHost, error) {
	p, err := f.frage(ctx, "/upnp/control/hosts", "Hosts:1", "X_AVM-DE_GetHostListPath", "", "NewX_AVM-DE_HostListPath")
	if err != nil {
		return nil, err
	}
	var l struct {
		XMLName xml.Name    `xml:"List"`
		Item    []fritzHost `xml:"Item"`
	}
	if err := f.datei(ctx, p, &l); err != nil {
		return nil, err
	}
	aus := l.Item[:0]
	for _, h := range l.Item {
		if h.MAC = strings.ToUpper(strings.TrimSpace(h.MAC)); h.MAC != "" && h.VPN != "1" {
			aus = append(aus, h)
		}
	}
	if len(aus) == 0 {
		return nil, errFritzUnlesbar
	}
	return aus, nil
}

// steuerpfad erfragt bei der Fritzbox, unter welchem Pfad sie einen Dienst anbietet.
func (f *fritzbox) steuerpfad(ctx context.Context, dienst, sonst string) string {
	b, code, err := f.hole(ctx, "GET", "/tr64desc.xml", "", "")
	if err != nil || code != 200 {
		return sonst
	}
	_, rest, da := strings.Cut(string(b), "service:"+dienst+"</serviceType>")
	rest, _, _ = strings.Cut(rest, "</service>")
	if p := xmlFeld([]byte(rest), "controlURL"); da && strings.HasPrefix(p, "/") {
		return p
	}
	return sonst
}

// wege liest aus der Mesh-Übersicht, an welcher Box oder welchem Repeater ein Gerät hängt: Geräteadresse → Name.
func (f *fritzbox) wege(ctx context.Context) (map[string]string, error) {
	p, err := f.frage(ctx, "/upnp/control/hosts", "Hosts:1", "X_AVM-DE_GetMeshListPath", "", "NewX_AVM-DE_MeshListPath")
	if err != nil {
		return nil, err
	}
	u, err := neturl.Parse(p)
	if err != nil || !strings.HasPrefix(u.Path, "/") {
		return nil, errFritzUnlesbar
	}
	b, code, err := f.hole(ctx, "GET", u.RequestURI(), "", "")
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, errFritzUnlesbar
	}
	return meshWege(b)
}

func meshWege(b []byte) (map[string]string, error) {
	type knoten struct {
		UID       string `json:"uid"`
		Name      string `json:"device_name"`
		Modell    string `json:"device_model"`
		MAC       string `json:"device_mac_address"`
		Mesh      bool   `json:"is_meshed"`
		Rolle     string `json:"mesh_role"`
		Anschluss []struct {
			MAC  string `json:"mac_address"`
			Verb []struct {
				Stand string `json:"state"`
				Eins  string `json:"node_1_uid"`
				Zwei  string `json:"node_2_uid"`
			} `json:"node_links"`
		} `json:"node_interfaces"`
	}
	var j struct {
		Nodes []knoten `json:"nodes"`
	}
	if json.Unmarshal(b, &j) != nil || len(j.Nodes) == 0 {
		return nil, errFritzUnlesbar
	}
	name := map[string]string{} // nur Boxen und Repeater
	for _, k := range j.Nodes {
		if !k.Mesh {
			continue
		}
		n := k.Name
		if n == "" || strings.HasPrefix(strings.ToLower(n), "fritz.") {
			n = k.Modell
		}
		switch {
		case k.Rolle == "master":
			n = "Hauptbox"
		case !strings.Contains(strings.ToLower(n), "repeater"):
			n += " (Repeater)"
		}
		name[k.UID] = n
	}
	aus := map[string]string{}
	for _, k := range j.Nodes {
		if name[k.UID] != "" {
			continue
		}
		for _, a := range k.Anschluss {
			for _, v := range a.Verb {
				g := v.Eins
				if g == k.UID {
					g = v.Zwei
				}
				if v.Stand == "CONNECTED" && name[g] != "" {
					aus[strings.ToUpper(k.MAC)], aus[strings.ToUpper(a.MAC)] = name[g], name[g]
				}
			}
		}
	}
	delete(aus, "")
	return aus, nil
}

// telefonbuch liest alle Telefonbücher: Nummer → Name.
func (f *fritzbox) telefonbuch(ctx context.Context) (map[string]string, error) {
	const weg, dienst = "/upnp/control/x_contact", "X_AVM-DE_OnTel:1"
	ids, err := f.frage(ctx, weg, dienst, "GetPhonebookList", "", "NewPhonebookList")
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, id := range strings.Split(ids, ",") {
		if id = strings.TrimSpace(id); nurZiffern(id) != id || id == "" {
			continue
		}
		u, err := f.frage(ctx, weg, dienst, "GetPhonebook", "<NewPhonebookID>"+id+"</NewPhonebookID>", "NewPhonebookURL")
		if err != nil {
			return m, err
		}
		var b struct {
			Kontakt []struct {
				Name   string   `xml:"person>realName"`
				Nummer []string `xml:"telephony>number"`
			} `xml:"phonebook>contact"`
		}
		if err := f.datei(ctx, u, &b); err != nil {
			return m, err
		}
		for _, k := range b.Kontakt {
			for _, n := range k.Nummer {
				if n = rufnummer(n); n != "" && m[n] == "" {
					m[n] = strings.TrimSpace(k.Name)
				}
			}
		}
	}
	return m, nil
}

func nurZiffern(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// rufnummer bringt deutsche Nummern auf eine Schreibweise: +49 5732 …, 0049 5732 … und 05732 … sind gleich.
func rufnummer(s string) string {
	plus := strings.HasPrefix(strings.TrimSpace(s), "+")
	s = strings.ReplaceAll(s, "(0)", "")
	if s = nurZiffern(s); plus {
		s = "00" + s
	}
	if r, ok := strings.CutPrefix(s, "0049"); ok {
		s = "0" + strings.TrimPrefix(r, "0")
	}
	return s
}

func nameZu(buch map[string]string, nr string) string {
	if n := buch[nr]; n != "" {
		return n
	}
	for k, n := range buch { // im Telefonbuch ohne Vorwahl gespeichert
		if len(k) >= 5 && k[0] != '0' && strings.HasSuffix(nr, k) && len(nr)-len(k) <= 6 {
			return n
		}
	}
	return ""
}

/* ---------- Beobachten ---------- */

// Bekannt ist, was HausBlick sich je Gerät merkt. Wann jemand kommt oder geht, steht bewusst nicht darin.
type Bekannt struct {
	Name   string `json:"name"`
	Neu    bool   `json:"neu,omitempty"`      // gemeldet, aber noch nicht als bekannt bestätigt
	Rolle  string `json:"rolle,omitempty"`    // "wacht" = Ausfall melden, "person" = zeigt, wer im WLAN ist
	Person string `json:"person,omitempty"`   // Anzeigename dazu
	Weg    bool   `json:"weg,omitempty"`      // Ausfall ist gemeldet
	Seit   int64  `json:"entdeckt,omitempty"` // nur bei gemeldeten neuen Geräten: wann HausBlick sie zuerst sah
}

type Geraet struct {
	MAC      string `json:"mac"`
	IP       string `json:"ip"`
	Art      string `json:"art"`
	Ueber    string `json:"ueber"` // Box oder Repeater, an dem es hängt
	Online   bool   `json:"online"`
	Gast     bool   `json:"gast"`
	Gesperrt bool   `json:"gesperrt"`
	Zufall   bool   `json:"zufall"` // wechselnde Zufallsadresse, meist ein Handy
	Bekannt
}

type Meldung struct {
	ID   string    `json:"id"`
	Art  string    `json:"art"` // neu, weg, da, anruf, gehen
	Text string    `json:"text"`
	Zeit time.Time `json:"zeit"`
}

type Fritz struct {
	st        *Store
	zeigen    func()          // Fenster nach vorn holen oder öffnen
	offenes   func() []string // was beim Weggehen vergessen wurde
	unterwegs func() bool     // auf dem Handy: nicht im WLAN
	luecken   bool            // auf dem Handy: Abfragen liegen auch mal weit auseinander
	fernZeit  time.Time
	nachricht func(m Meldung, weg bool) // auf dem Handy: Benachrichtigung zeigen oder entfernen
	wg        sync.WaitGroup
	mesh      map[string]string
	meshZeit  time.Time
	meshFehl  bool
	mu        sync.Mutex
	box       *fritzbox
	bekannt   map[string]*Bekannt
	geraete   []Geraet
	offline   map[string]time.Time // seit wann in dieser Sitzung durchgehend offline
	fehler    string
	erreicht  bool
	runde     time.Time // letzte gelungene Abfrage
	pause     time.Time
	misses    int
	monitor   bool
	buch      map[string]string
	buchZeit  time.Time
	meldung   []Meldung
	hoerer    map[chan bool]bool
	wecker    chan bool
}

func newFritz(st *Store, zeigen func()) *Fritz {
	f := &Fritz{st: st, zeigen: zeigen, offenes: func() []string { return nil }, unterwegs: func() bool { return false }, nachricht: func(Meldung, bool) {}, offline: map[string]time.Time{}, hoerer: map[chan bool]bool{}, wecker: make(chan bool, 1)}
	f.laden()
	if z := st.get().Fritz; z != nil {
		f.box = newFritzbox(*z)
	}
	return f
}

func geraetePfad() string { return filepath.Join(dataDir(), "geraete.dat") }

func (f *Fritz) laden() {
	f.bekannt = map[string]*Bekannt{}
	b, err := os.ReadFile(geraetePfad())
	if err != nil {
		return
	}
	if b, err = unprotect(b); err == nil {
		err = json.Unmarshal(b, &f.bekannt)
	}
	if err != nil || f.bekannt == nil {
		logf("Fritzbox: Geräteliste nicht lesbar, wird neu angelegt")
		f.bekannt = map[string]*Bekannt{}
	}
}

// speichern nur mit f.mu aufrufen.
func (f *Fritz) speichern() error {
	b, err := json.Marshal(f.bekannt)
	if err == nil {
		b, err = protect(b)
	}
	if err == nil {
		err = writeAtomic(geraetePfad(), b)
	}
	if err != nil {
		logf("Fritzbox: Geräteliste nicht gespeichert: %v", err)
		return errFritzSpeichern
	}
	return nil
}

func (f *Fritz) an() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.box != nil }

func (f *Fritz) geaendert() { // nur mit f.mu
	for h := range f.hoerer {
		select {
		case h <- true:
		default:
		}
	}
}

func (f *Fritz) verbinden(ctx context.Context, z FritzZugang) error {
	z.Adresse = strings.TrimSpace(z.Adresse)
	if z.Adresse == "" {
		z.Adresse = "fritz.box"
	}
	if !regexp.MustCompile(`^[A-Za-z0-9.-]{1,120}$`).MatchString(z.Adresse) {
		return errors.New("Die Adresse der Fritzbox ist ungültig. Üblich ist fritz.box oder 192.168.178.1.")
	}
	if z.Benutzer = strings.TrimSpace(z.Benutzer); z.Benutzer == "" || z.Passwort == "" {
		return errors.New("Benutzername und Kennwort eingeben.")
	}
	z.Schluessel, z.Namen = "", nil
	box := newFritzbox(z)
	l, err := box.geraete(ctx)
	if err != nil {
		return err
	}
	if err := f.st.update(func(g *Geheim) { n := box.z; g.Fritz = &n }); err != nil {
		return errFritzSpeichern
	}
	f.mu.Lock()
	f.box, f.pause, f.buch, f.buchZeit, f.mesh, f.meshZeit = box, time.Time{}, nil, time.Time{}, nil, time.Time{}
	f.mu.Unlock()
	f.uebernehme(box, l)
	logf("Fritzbox verbunden, %d Geräte", len(l))
	select {
	case f.wecker <- true:
	default:
	}
	return nil
}

func (f *Fritz) trennen() error {
	if err := f.st.update(func(g *Geheim) { g.Fritz = nil }); err != nil {
		return errFritzSpeichern
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.box, f.geraete, f.meldung, f.buch, f.mesh, f.erreicht, f.fehler = nil, nil, nil, nil, nil, false, ""
	f.bekannt, f.offline = map[string]*Bekannt{}, map[string]time.Time{}
	_ = os.Remove(geraetePfad())
	f.geaendert()
	return nil
}

func (f *Fritz) lauf(ctx context.Context) {
	f.wg.Add(1)
	go func() { defer f.wg.Done(); f.rufLauf(ctx) }()
	defer f.wg.Wait()
	for {
		f.mu.Lock()
		box, pause := f.box, f.pause
		f.mu.Unlock()
		if box != nil && f.unterwegs() {
			f.fern(ctx, box)
		} else if box != nil && time.Now().After(pause) {
			f.abfrage(ctx, box)
		}
		select {
		case <-ctx.Done():
			return
		case <-f.wecker:
		case <-time.After(taktFritz):
		}
	}
}

// getrennt hält fest, dass das Handy nicht im WLAN ist. Der letzte Stand der Geräte bleibt für die Frage, wer noch da war.
func (f *Fritz) getrennt() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fehler != errFritzWeg.Error() {
		f.fehler, f.erreicht = errFritzWeg.Error(), false
		f.geaendert()
	}
}

// fern fragt von unterwegs nach, solange noch ein ausgewähltes Handy zu Hause ist. Das klappt nur über ein VPN nach Hause.
// So merkt dieses Handy auch dann, dass das letzte gegangen ist, wenn es selbst schon weg ist.
func (f *Fritz) fern(ctx context.Context, box *fritzbox) {
	f.mu.Lock()
	noetig := slices.ContainsFunc(f.geraete, func(g Geraet) bool { return g.Rolle == "person" && g.Online })
	faellig := time.Since(f.fernZeit) >= fernTakt && time.Now().After(f.pause)
	if noetig && faellig {
		f.fernZeit = time.Now()
	}
	f.mu.Unlock()
	if !noetig {
		f.getrennt()
		return
	}
	if !faellig {
		return
	}
	l, err := box.geraete(ctx)
	f.mu.Lock()
	passt := f.box == box
	if err != nil && !errors.Is(err, errFritzFern) {
		f.pause = time.Now().Add(fritzPause)
	}
	f.mu.Unlock()
	if err != nil || !passt {
		f.getrennt()
		return
	}
	f.uebernehme(box, l)
}

func (f *Fritz) wecke() {
	select {
	case f.wecker <- true:
	default:
	}
}

func (f *Fritz) abfrage(ctx context.Context, box *fritzbox) {
	l, err := box.geraete(ctx)
	f.mu.Lock()
	if f.box != box { // inzwischen getrennt oder neu verbunden
		f.mu.Unlock()
		return
	}
	if err != nil {
		if f.misses++; f.misses >= 2 || !errors.Is(err, errFritzFern) {
			if f.fehler != err.Error() {
				logf("Fritzbox: %v", err)
				f.fehler, f.erreicht = err.Error(), false
				f.geaendert()
			}
		}
		if errors.Is(err, errFritzLogin) || errors.Is(err, errFritzRecht) || errors.Is(err, errFritzAndere) {
			f.pause = time.Now().Add(fritzPause) // nicht mit falschen Anmeldungen bestürmen
		}
		f.mu.Unlock()
		return
	}
	f.mu.Unlock()
	f.meshLaden(ctx, box)
	f.uebernehme(box, l)
	f.buchLaden(ctx, box)
}

func (f *Fritz) meshLaden(ctx context.Context, box *fritzbox) {
	f.mu.Lock()
	faellig := time.Since(f.meshZeit) >= taktMesh
	if faellig {
		f.meshZeit = time.Now()
	}
	f.mu.Unlock()
	if !faellig {
		return
	}
	m, err := box.wege(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil && !f.meshFehl {
		logf("Fritzbox: Mesh-Übersicht nicht lesbar (%v)", err)
	}
	if f.meshFehl = err != nil; f.box == box {
		f.mesh = m
	}
}

func (f *Fritz) buchLaden(ctx context.Context, box *fritzbox) {
	f.mu.Lock()
	faellig := time.Since(f.buchZeit) > 12*time.Hour
	if faellig {
		f.buchZeit = time.Now()
	}
	f.mu.Unlock()
	if !faellig || !loadSettings().FritzAnruf {
		return
	}
	b, err := box.telefonbuch(ctx)
	if err != nil {
		logf("Fritzbox: Telefonbuch nicht lesbar, Anrufe erscheinen nur mit Nummer (%v)", err)
	}
	f.mu.Lock()
	if f.box == box {
		f.buch = b
	}
	f.mu.Unlock()
}

// vorschlag: Diese Geräte sind Teil der Anlage, ihr Ausfall wird von Anfang an gemeldet.
// Blink-Kameras gehören nicht dazu: Sie schlafen und sind fast immer offline.
func vorschlag(name string) string {
	n := strings.ToLower(name)
	if strings.HasPrefix(n, "fritz!") || (strings.Contains(n, "hub") && (strings.Contains(n, "blink") || strings.Contains(n, "switchbot"))) {
		return "wacht"
	}
	return ""
}

func zufallsadresse(mac string) bool {
	return len(mac) > 1 && strings.ContainsRune("26AE", rune(mac[1]))
}

// uebernehme vergleicht die Liste der Fritzbox mit dem, was bekannt ist, und meldet Unterschiede.
func (f *Fritz) uebernehme(box *fritzbox, l []fritzHost) {
	e := loadSettings()
	f.mu.Lock()
	if f.box != box { // während der Abfrage getrennt: nichts mehr eintragen
		f.mu.Unlock()
		return
	}
	jetzt := time.Now()
	erste := len(f.bekannt) == 0 // Ausgangsstand: Was jetzt da ist, gilt als bekannt.
	if !f.luecken && jetzt.Sub(f.runde) > max(4*taktFritz, time.Second) {
		f.offline = map[string]time.Time{} // Laptop schlief oder war unterwegs: Zeiten neu zählen
	}
	f.runde, f.fehler, f.misses, f.erreicht = jetzt, "", 0, true
	vorher, _ := json.Marshal(f.geraete)
	war := map[string]bool{}
	for _, g := range f.geraete {
		war[g.MAC] = g.Online
	}
	f.geraete = f.geraete[:0:0]
	var neu, weg, da []string
	merken := false
	personDa, personWar := false, false
	for _, h := range l {
		b := f.bekannt[h.MAC]
		if h.Name == "" {
			h.Name = "Gerät ohne Namen"
		}
		if b == nil {
			b = &Bekannt{Name: h.Name, Neu: !erste, Rolle: vorschlag(h.Name)}
			f.bekannt[h.MAC] = b
			merken = true
			if b.Neu {
				b.Seit = jetzt.Unix()
				neu = append(neu, h.Name)
			}
		} else if b.Name != h.Name {
			b.Name, merken = h.Name, true
		}
		g := Geraet{MAC: h.MAC, IP: h.IP, Online: h.Aktiv == "1", Gast: h.Gast == "1", Gesperrt: h.Gesperrt == "1", Zufall: zufallsadresse(h.MAC)}
		switch {
		case h.Art == "802.11":
			g.Art = "WLAN"
		case h.Art == "Ethernet":
			g.Art = "LAN"
		}
		if g.Online {
			g.Ueber = f.mesh[h.MAC]
		}
		if g.Online {
			delete(f.offline, h.MAC)
			if b.Weg {
				b.Weg, merken = false, true
				if b.Rolle == "wacht" {
					da = append(da, h.Name)
				}
			}
		} else {
			if f.offline[h.MAC].IsZero() {
				f.offline[h.MAC] = jetzt
			}
			if b.Rolle == "wacht" && !b.Weg && jetzt.Sub(f.offline[h.MAC]) >= wegNach {
				b.Weg, merken = true, true
				weg = append(weg, h.Name)
			}
			// Kurze Funkpausen von Handys nicht als „weg“ zeigen.
			if b.Rolle == "person" && jetzt.Sub(f.offline[h.MAC]) < fortNach && war[h.MAC] {
				g.Online = true
			}
		}
		if b.Rolle == "person" {
			personDa, personWar = personDa || g.Online, personWar || war[h.MAC]
		}
		g.Bekannt = *b
		f.geraete = append(f.geraete, g)
	}
	if personDa && slices.ContainsFunc(f.meldung, istGehen) { // wieder jemand da: Erinnerung hat sich erledigt
		f.meldung = slices.DeleteFunc(f.meldung, istGehen)
		f.geaendert()
	}
	if merken {
		_ = f.speichern()
	}
	if nachher, _ := json.Marshal(f.geraete); !bytes.Equal(vorher, nachher) {
		f.geaendert()
	}
	f.mu.Unlock()
	if personWar && !personDa && (e.FritzGehen || e.FritzRiegel) {
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			if l := f.offenes(); len(l) > 0 && f.an() {
				logf("Fritzbox: Meldung beim Weggehen")
				f.melde("gehen", "Kein ausgewähltes Handy ist mehr im WLAN. "+strings.Join(l, " "))
			}
		}()
	}
	if len(neu) > 0 {
		logf("Fritzbox: %d neue Geräte", len(neu))
		if e.FritzNeu {
			f.melde("neu", liste("Neues Gerät im Heimnetz: ", "Neue Geräte im Heimnetz: ", neu))
		}
	}
	if len(weg) > 0 {
		logf("Fritzbox: Ausfall von %d Geräten", len(weg))
		if e.FritzWeg {
			f.melde("weg", strings.Join(weg, ", ")+wahl(len(weg) == 1, " ist", " sind")+" offline.")
		}
	}
	if len(da) > 0 && e.FritzWeg {
		f.melde("da", strings.Join(da, ", ")+wahl(len(da) == 1, " ist", " sind")+" wieder online.")
	}
}

func istGehen(m Meldung) bool { return m.Art == "gehen" }

func wahl(b bool, x, y string) string {
	if b {
		return x
	}
	return y
}

func liste(einer, viele string, l []string) string {
	if len(l) == 1 {
		return einer + l[0]
	}
	if len(l) > 4 {
		l = append(slices.Clone(l[:3]), fmt.Sprintf("und %d weitere", len(l)-3))
	}
	return viele + strings.Join(l, ", ")
}

func (f *Fritz) melde(art, text string) string {
	m := Meldung{ID: uuid4(), Art: art, Text: text, Zeit: time.Now()}
	f.mu.Lock()
	if art == "da" { // „wieder online“ löst die Ausfallmeldung ab
		f.meldung = slices.DeleteFunc(f.meldung, func(x Meldung) bool { return x.Art == "weg" })
	}
	f.meldung = append(f.meldung, m)
	if len(f.meldung) > 20 {
		f.meldung = f.meldung[1:]
	}
	f.geaendert()
	f.mu.Unlock()
	f.nachricht(m, false)
	if art != "da" {
		f.zeigen()
	}
	return m.ID
}

func (f *Fritz) gesehen(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.meldung)
	f.meldung = slices.DeleteFunc(f.meldung, func(x Meldung) bool { return x.ID == id })
	if len(f.meldung) != n {
		f.geaendert()
		f.nachricht(Meldung{ID: id}, true)
	}
}

func (f *Fritz) setzeGeraet(mac, rolle, person string, kenne bool) error {
	if rolle != "" && rolle != "wacht" && rolle != "person" {
		return errors.New("Diese Auswahl gibt es nicht.")
	}
	if person = strings.TrimSpace(person); len([]rune(person)) > 30 {
		return errors.New("Der Name darf höchstens 30 Zeichen haben.")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.bekannt[mac]
	if b == nil {
		return errors.New("Dieses Gerät gibt es nicht mehr.")
	}
	alt := *b
	b.Rolle, b.Person = rolle, person
	if rolle != "person" {
		b.Person = ""
	}
	if rolle != "wacht" {
		b.Weg = false
	}
	if kenne {
		b.Neu = false
	}
	if err := f.speichern(); err != nil {
		*b = alt
		return err
	}
	for i := range f.geraete {
		if f.geraete[i].MAC == mac {
			f.geraete[i].Bekannt = *b
		}
	}
	f.geaendert()
	return nil
}

// sperrbar prüft vor der Frage nach Finger oder PIN, ob die Internetsperre bei diesem Gerät erlaubt ist.
func (f *Fritz) sperrbar(mac string, an bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.geraete, func(g Geraet) bool { return g.MAC == mac })
	switch {
	case f.box == nil:
		return errFritzGetrennt
	case i < 0:
		return errors.New("Dieses Gerät gibt es nicht mehr.")
	case !an:
		return nil
	}
	g := f.geraete[i]
	if g.Rolle != "" || strings.HasPrefix(strings.ToLower(g.Name), "fritz") {
		return errors.New("Dieses Gerät gehört zu deiner Anlage. Willst du es wirklich sperren, stell es zuerst auf „Nur anzeigen“.")
	}
	if eigene, err := net.InterfaceAddrs(); err == nil {
		for _, a := range eigene {
			if n, ok := a.(*net.IPNet); ok && n.IP.String() == g.IP {
				return errors.New("Das ist dieser Laptop. Er lässt sich nicht selbst sperren.")
			}
		}
	}
	return nil
}

// sperre schaltet das Internet für ein Gerät ab oder wieder an und prüft danach, ob es gewirkt hat.
func (f *Fritz) sperre(ctx context.Context, mac string, an bool) error {
	f.mu.Lock()
	box := f.box
	f.mu.Unlock()
	if box == nil {
		return errFritzGetrennt
	}
	finde := func() (fritzHost, []fritzHost, error) { // die Fritzbox sperrt nach IP-Adresse, deshalb immer frisch nachsehen
		l, err := box.geraete(ctx)
		for _, h := range l {
			if h.MAC == mac {
				return h, l, err
			}
		}
		if err == nil {
			err = errors.New("Dieses Gerät gibt es nicht mehr.")
		}
		return fritzHost{}, l, err
	}
	h, l, err := finde()
	if err != nil {
		return err
	}
	if ip := net.ParseIP(h.IP); ip == nil || ip.To4() == nil {
		return errors.New("Das Gerät hat gerade keine Adresse im Heimnetz. Sperre es, sobald es online ist.")
	}
	if slices.ContainsFunc(l, func(x fritzHost) bool { return x.MAC != mac && x.IP == h.IP && (h.Aktiv != "1" || x.Aktiv == "1") }) {
		return errors.New("Die Adresse dieses Geräts benutzt gerade ein anderes. Sperre es, sobald es wieder online ist.")
	}
	wert := wahl(an, "1", "0")
	if _, err := box.frage(ctx, box.steuerpfad(ctx, "X_AVM-DE_HostFilter:1", "/upnp/control/x_hostfilter"), "X_AVM-DE_HostFilter:1", "DisallowWANAccessByIP", "<NewIPv4Address>"+h.IP+"</NewIPv4Address><NewDisallow>"+wert+"</NewDisallow>", ""); err != nil {
		return err
	}
	h, l, err = finde()
	if err != nil {
		return err
	}
	f.uebernehme(box, l)
	if (h.Gesperrt == "1") != an {
		return errors.New("Die Fritzbox hat den Befehl angenommen, zeigt die Änderung aber noch nicht. Sieh in der Fritzbox nach.")
	}
	logf("Fritzbox: Internetsperre %s", wahl(an, "gesetzt", "aufgehoben"))
	return nil
}

func (f *Fritz) stand() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return map[string]any{"verbunden": f.box != nil, "erreicht": f.erreicht, "fehler": f.fehler, "anrufe": f.monitor,
		"geraete": append([]Geraet{}, f.geraete...), "meldungen": append([]Meldung{}, f.meldung...)}
}

/* ---------- Anrufe ---------- */

// rufLauf hört am Anrufmonitor mit. Er braucht keine Anmeldung, muss aber einmal am Telefon eingeschaltet werden.
func (f *Fritz) rufLauf(ctx context.Context) {
	for {
		f.mu.Lock()
		box, da := f.box, f.erreicht && !f.unterwegs() // erst wenn feststeht, dass es die eigene Fritzbox ist
		f.mu.Unlock()
		pause := min(rufNeu, 5*time.Second)
		if box != nil && da && loadSettings().FritzAnruf {
			f.rufe(ctx, box)
			pause = rufNeu
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

func (f *Fritz) rufe(ctx context.Context, box *fritzbox) {
	c, err := fritzWaehle(ctx, "tcp4", net.JoinHostPort(box.z.Adresse, fritzRufPort))
	setze := func(an bool) {
		f.mu.Lock()
		if f.monitor != an {
			f.monitor = an
			f.geaendert()
		}
		f.mu.Unlock()
	}
	if err != nil {
		setze(false)
		return
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	setze(true)
	defer setze(false)
	offen := map[string]string{} // laufendes Klingeln → Meldung
	defer func() {
		for _, id := range offen {
			f.gesehen(id)
		}
	}()
	zeilen := make(chan string)
	fertig := make(chan struct{})
	defer close(fertig)
	go func() {
		defer close(zeilen)
		s := bufio.NewScanner(c)
		for s.Scan() {
			select {
			case zeilen <- s.Text():
			case <-fertig:
				return
			}
		}
	}()
	t := time.NewTicker(min(5*time.Second, rufNeu))
	defer t.Stop()
	for {
		var z string
		select {
		case <-t.C: // getrennt oder abgeschaltet?
			f.mu.Lock()
			gilt := f.box == box
			f.mu.Unlock()
			if !gilt || !loadSettings().FritzAnruf {
				return
			}
			continue
		case s, ok := <-zeilen:
			if !ok {
				return
			}
			z = s
		}
		p := strings.Split(strings.TrimSpace(z), ";") // Datum;RING;Nr;Anrufer;Angerufene;Leitung;
		if len(p) < 3 {
			continue
		}
		switch p[1] {
		case "RING":
			if len(p) < 5 || !loadSettings().FritzAnruf {
				continue
			}
			f.mu.Lock()
			buch := f.buch
			f.mu.Unlock()
			wer := "Unbekannte Nummer"
			if nr := rufnummer(p[3]); nr != "" {
				wer = p[3]
				if n := nameZu(buch, nr); n != "" {
					wer = n + " (" + p[3] + ")"
				}
			}
			logf("Anruf angezeigt")
			if alt := offen[p[2]]; alt != "" {
				f.gesehen(alt)
			}
			offen[p[2]] = f.melde("anruf", wer)
		case "CONNECT", "DISCONNECT":
			if id := offen[p[2]]; id != "" {
				f.gesehen(id)
				delete(offen, p[2])
			}
		}
	}
}

/* ---------- Oberfläche ---------- */

func (a *app) fritzWege(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/fritz", a.json(func(*http.Request) (any, error) { return a.fritz.stand(), nil }))
	mux.HandleFunc("POST /api/fritz/verbinden", a.json(func(r *http.Request) (any, error) {
		var q struct{ Adresse, Benutzer, Passwort string }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		return nil, a.fritz.verbinden(r.Context(), FritzZugang{Adresse: q.Adresse, Benutzer: q.Benutzer, Passwort: q.Passwort})
	}))
	mux.HandleFunc("POST /api/fritz/trennen", a.json(func(*http.Request) (any, error) { return nil, a.fritz.trennen() }))
	mux.HandleFunc("POST /api/fritz/geraet", a.json(func(r *http.Request) (any, error) {
		var q struct {
			Mac, Rolle, Person string
			Kenne              bool
		}
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		return nil, a.fritz.setzeGeraet(q.Mac, q.Rolle, q.Person, q.Kenne)
	}))
	mux.HandleFunc("POST /api/fritz/sperre", a.json(func(r *http.Request) (any, error) {
		var q struct {
			Mac, Pin   string
			An, Finger bool
		}
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		if err := a.fritz.sperrbar(q.Mac, q.An); err != nil {
			return nil, err
		}
		if err := a.bestaetige(r, q.Finger, q.Pin, "HausBlick: Internet für ein Gerät "+wahl(q.An, "sperren", "freigeben")); err != nil {
			return nil, err
		}
		return nil, a.fritz.sperre(r.Context(), q.Mac, q.An)
	}))
	mux.HandleFunc("POST /api/fritz/gesehen", a.json(func(r *http.Request) (any, error) {
		var q struct{ ID string }
		if err := lese(r, &q); err != nil {
			return nil, err
		}
		a.fritz.gesehen(q.ID)
		return nil, nil
	}))
}

// vergessen sieht nach, ob beim Weggehen etwas offen geblieben ist, und verriegelt auf Wunsch die Haustür.
func (a *app) vergessen() []string { return a.vergessenMit(loadSettings().FritzRiegel, true) }

func (a *app) vergessenMit(riegeln, blink bool) (l []string) {
	g, e := a.st.get(), loadSettings()
	if blink && g.Blink != nil && e.FritzGehen {
		if _, err := a.blink.kameras(true); err == nil {
			n, _ := a.blink.systeme()
			if slices.ContainsFunc(n, func(n Netz) bool { return !n.Scharf }) {
				l = append(l, "Blink ist noch unscharf.")
			}
		}
	}
	if g.SBToken != "" {
		st, err := a.tuerStand()
		unverriegelt := st.Zustand == "offen" || st.Zustand == "falle"
		switch {
		case err != nil:
			if riegeln || istHandy {
				l = append(l, "Der Zustand der Haustür ist nicht abrufbar.")
			}
		case st.Tuer == "offen" && e.Tuersensor:
			l = append(l, "Die Haustür steht offen.")
		case st.Zustand == "klemmt":
			l = append(l, "Das Schloss der Haustür klemmt.")
		case !unverriegelt:
		case !riegeln:
			l = append(l, "Die Haustür ist nicht verriegelt.")
		case st.Tuer != "zu" || !e.Tuersensor: // Riegel nie in eine offene Tür fahren
			l = append(l, "Die Haustür ist nicht verriegelt. Ohne Türsensor weiß HausBlick nicht, ob sie zu ist, und verriegelt sie nicht selbst.")
		case a.riegelVor():
			l = append(l, "HausBlick hat die Haustür verriegelt.")
		default:
			l = append(l, "HausBlick wollte die Haustür verriegeln, das Schloss meldet aber nicht „verriegelt“.")
		}
	}
	return
}

// riegelVor verriegelt die Haustür und wartet, bis das Schloss es bestätigt.
func (a *app) riegelVor() bool {
	l, err := a.schloesser()
	if err != nil || len(l) == 0 {
		return false
	}
	g := a.st.get()
	for range 3 {
		err := a.sb.befehl(g.SBToken, g.SBSecret, l[0].ID, "lock")
		for range 7 {
			time.Sleep(riegelPruef)
			if st, err := a.tuerStand(); err == nil && st.Zustand == "zu" {
				return true
			}
		}
		if err == nil {
			return false // angenommen, aber nicht ausgeführt: nicht immer wieder am Schloss drehen
		}
	}
	return false
}

// zeigen holt das Fenster nach vorn. Ist keins offen, öffnet es eins; die Meldung liegt dort schon bereit.
func (a *app) zeigen() {
	a.mu.Lock()
	offen := a.clients > 0
	frisch := time.Since(a.geoeffnet) < 20*time.Second // geht gerade erst auf
	if !offen && !frisch {
		a.geoeffnet = time.Now()
	}
	a.mu.Unlock()
	if offen {
		fensterZeigen()
	} else if !frisch {
		openWindow(url())
	}
}

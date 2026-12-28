//go:build dev

package main

// Nachgestellte Dienste (Blink, SwitchBot, GitHub) zum Testen ohne echte Kameras. Nie in der fertigen exe.

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"time"
)

type Fake struct {
	mu           sync.Mutex
	access       string
	refresh      string
	n            int
	Lock         string
	Done         int
	Header       []byte
	Challenge    string
	Beats        int
	ExeInhalt    []byte
	ExeVersion   string
	ExeSumme     string
	immi         string
	RefreshTot   bool
	Media        []any
	Clips        []any
	Lokal        bool
	Unscharf     bool
	ZweiKlingeln bool
	mcsC         net.Conn
	empf         []byte
	auth         []byte
	Notify       string
	RegN         int
	PushAb       int
	Logins       [][]byte
	Tuer         string
	FHosts       []*fritzHost // nachgestellte Fritzbox
	FRecht       bool
	FSHA         bool
	FFehl        int // abgelehnte Anmeldungen
	FAn          int // Anfragen mit Anmeldung
	rufC         []net.Conn
	FMesh        map[string]string // Geräteadresse → Knoten n-1 (Hauptbox), n-2, n-3
	FSperrN      int
	FTaub        bool
}

var fingerTest = make(chan bool)

func startFake() *Fake {
	f := &Fake{Lock: "lock", Tuer: "closed", ExeInhalt: []byte("MZtest"), ExeVersion: "9.0.0"}
	s := sha256.Sum256(f.ExeInhalt)
	f.ExeSumme = hex.EncodeToString(s[:])
	mux := http.NewServeMux()
	srv := httptest.NewUnstartedServer(mux)
	srv.StartTLS()
	cert := srv.TLS.Certificates[0]
	srv.Close()
	srv = httptest.NewServer(mux)
	gcmBase, fisBase, regBase = srv.URL, srv.URL, srv.URL
	oauthBase, restProd, sbBase, githubBase = srv.URL, srv.URL, srv.URL, srv.URL+"/"
	restURL = func(string) string { return srv.URL }
	j := func(w http.ResponseWriter, code int, v any) { w.WriteHeader(code); json.NewEncoder(w).Encode(v) }

	mux.HandleFunc("GET /oauth/v2/authorize", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("client_id") == "android" {
			f.mu.Lock()
			f.Challenge = r.URL.Query().Get("code_challenge")
			f.mu.Unlock()
			fmt.Fprint(w, pushRedirect+"?code=pcode&state="+r.URL.Query().Get("state"))
			return
		}
		if c := r.URL.Query().Get("code_challenge"); c != "" {
			f.Challenge = c
			http.SetCookie(w, &http.Cookie{Name: "sitz", Value: "1", Path: "/"})
			http.Redirect(w, r, "/oauth/v2/signin", 302)
			return
		}
		if c, _ := r.Cookie("ok"); c == nil {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Location", redirectURI+"?code=abc&state=x")
		w.WriteHeader(302)
	})
	mux.HandleFunc("GET /oauth/v2/signin", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><script id="oauth-args" type="application/json">{"csrf-token":"csrf1"}</script></html>`)
	})
	mux.HandleFunc("POST /oauth/v2/signin", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("csrf-token") != "csrf1" || r.FormValue("password") != "richtig" {
			w.WriteHeader(401)
			return
		}
		j(w, 412, map[string]any{})
	})
	mux.HandleFunc("POST /oauth/v2/2fa/verify", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("2fa_code") != "123456" {
			j(w, 400, map[string]any{})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "ok", Value: "1", Path: "/"})
		j(w, 201, map[string]any{"status": "auth-completed"})
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.FormValue("client_id") == "android" {
			s := sha256.Sum256([]byte(r.FormValue("code_verifier")))
			if r.FormValue("grant_type") == "refresh_token" && r.FormValue("refresh_token") != "PR" ||
				r.FormValue("grant_type") == "authorization_code" && (r.FormValue("code") != "pcode" || b64.EncodeToString(s[:]) != f.Challenge) {
				w.WriteHeader(400)
				return
			}
			j(w, 200, map[string]any{"access_token": "PA", "refresh_token": "PR", "expires_in": 3600})
			return
		}
		switch r.FormValue("grant_type") {
		case "authorization_code":
			s := sha256.Sum256([]byte(r.FormValue("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(s[:]) != f.Challenge {
				w.WriteHeader(400)
				return
			}
		case "refresh_token":
			if f.RefreshTot || r.FormValue("refresh_token") != f.refresh {
				w.WriteHeader(401)
				return
			}
		}
		f.n++
		f.access, f.refresh = fmt.Sprint("A", f.n), fmt.Sprint("R", f.n)
		j(w, 200, map[string]any{"access_token": f.access, "refresh_token": f.refresh, "expires_in": 3600})
	})
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			ok := r.Header.Get("Authorization") == "Bearer "+f.access
			f.mu.Unlock()
			if !ok {
				w.WriteHeader(401)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/v1/users/tier_info", auth(func(w http.ResponseWriter, r *http.Request) {
		j(w, 200, map[string]any{"tier": "e006", "account_id": 77})
	}))
	mux.HandleFunc("GET /api/v3/accounts/77/homescreen", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		lokal, scharf := "", !f.Unscharf
		klingeln := []any{map[string]any{"id": 4, "name": "Haustür", "network_id": 5, "type": "lotus", "status": "offline", "battery": "ok", "thumbnail": nil, "serial": "G8T1000000000004"}}
		if f.ZweiKlingeln { // eine zweite steht in der Liste davor und ist erreichbar
			klingeln = append([]any{map[string]any{"id": 9, "name": "Heizungsraum", "network_id": 5, "type": "lotus", "status": "online", "battery": "ok", "thumbnail": nil, "serial": "G8T1000000000009"}}, klingeln...)
		}
		if f.Lokal {
			lokal = "active"
		}
		f.mu.Unlock()
		j(w, 200, map[string]any{
			"networks":     []any{map[string]any{"id": 5, "name": "Zuhause", "armed": scharf}},
			"sync_modules": []any{map[string]any{"id": 50, "network_id": 5, "local_storage_enabled": true, "local_storage_status": lokal}},
			"cameras": []any{
				map[string]any{"id": 1, "name": "Einfahrt", "network_id": 5, "type": "catalina", "status": "done", "battery": "ok", "enabled": true, "thumbnail": "/media/t1", "serial": "G8T1000000000001"},
				map[string]any{"id": 2, "name": "Garten", "network_id": 5, "type": "sedona", "status": "done", "battery": "low", "thumbnail": 1766570000, "serial": "G8T1000000000002"}},
			"owls":      []any{map[string]any{"id": 3, "name": "Flur", "network_id": 5, "type": "owl", "status": "online", "thumbnail": "/media/t3?ts=1&ext=", "serial": "G8T1000000000003"}},
			"doorbells": klingeln})
	}))
	pa := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer PA" {
				w.WriteHeader(401)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/v2/users/info", pa(func(w http.ResponseWriter, r *http.Request) {
		j(w, 200, map[string]any{"account_id": 77, "client_id": 4242})
	}))
	mux.HandleFunc("POST /clients/4242/update", pa(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]string
		json.NewDecoder(r.Body).Decode(&q)
		f.mu.Lock()
		f.Notify = q["notification_key"]
		f.mu.Unlock()
		j(w, 200, map[string]any{})
	}))
	mux.HandleFunc("POST /api/v4/account/77/client/4242/logout", pa(func(w http.ResponseWriter, r *http.Request) { f.mu.Lock(); f.PushAb++; f.mu.Unlock() }))
	mux.HandleFunc("POST /checkin", func(w http.ResponseWriter, r *http.Request) {
		le := func(n int, v uint64) []byte {
			return binary.LittleEndian.AppendUint64(binary.AppendUvarint(nil, uint64(n)<<3|1), v)
		}
		w.Write(cat(pbInt(1, 1), le(7, 5123456789012345678), le(8, 17123456789012345678)))
	})
	mux.HandleFunc("POST /c2dm/register3", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "AidLogin 5123456789012345678:17123456789012345678" {
			fmt.Fprint(w, "Error=AUTHENTICATION_FAILED")
			return
		}
		f.mu.Lock()
		f.RegN++
		n := f.RegN
		f.mu.Unlock()
		if n <= 3 { // so verhält sich Google bei neuen Kennungen
			fmt.Fprint(w, "Error=PHONE_REGISTRATION_ERROR")
			return
		}
		fmt.Fprint(w, "token=gcm:tok=en")
	})
	mux.HandleFunc("POST /v1/projects/blink-6c1ea/installations", func(w http.ResponseWriter, r *http.Request) {
		j(w, 200, map[string]any{"authToken": map[string]any{"token": "IT", "expiresIn": "604800s"}})
	})
	mux.HandleFunc("POST /v1/projects/blink-6c1ea/registrations", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Web struct{ Auth, P256dh, Endpoint string }
		}
		json.NewDecoder(r.Body).Decode(&q)
		if r.Header.Get("x-goog-firebase-installations-auth") != "IT" || !strings.HasSuffix(q.Web.Endpoint, "/gcm:tok=en") {
			w.WriteHeader(401)
			return
		}
		f.mu.Lock()
		f.auth, _ = b64.DecodeString(q.Web.Auth)
		f.empf, _ = b64.DecodeString(q.Web.P256dh)
		f.mu.Unlock()
		j(w, 200, map[string]any{"token": "FCM1"})
	})
	umschalten := func(aus bool) http.HandlerFunc {
		return auth(func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.Unscharf = aus
			f.mu.Unlock()
			j(w, 200, map[string]any{"id": 901, "network_id": 5})
		})
	}
	mux.HandleFunc("POST /api/v1/accounts/77/networks/5/state/arm", umschalten(false))
	mux.HandleFunc("POST /api/v1/accounts/77/networks/5/state/disarm", umschalten(true))
	mux.HandleFunc("POST /test/zweiklingeln", func(w http.ResponseWriter, r *http.Request) { f.mu.Lock(); f.ZweiKlingeln = true; f.mu.Unlock() })
	mux.HandleFunc("POST /test/tueroffen", func(w http.ResponseWriter, r *http.Request) { f.mu.Lock(); f.Tuer = "open"; f.mu.Unlock() })
	mux.HandleFunc("POST /test/finger", func(w http.ResponseWriter, r *http.Request) { fingerTest <- r.URL.Query().Get("ok") == "1" })
	mux.HandleFunc("POST /test/push", func(w http.ResponseWriter, r *http.Request) {
		if !f.klingelPush("button_press", "p"+fmt.Sprint(time.Now().UnixNano()), 4, time.Now()) {
			w.WriteHeader(500)
		}
	})
	bild := func(n string) http.HandlerFunc {
		return auth(func(w http.ResponseWriter, r *http.Request) {
			b, _ := os.ReadFile(os.Getenv("HAUSBLICK_TEST") + "/" + n + ".jpg")
			w.Write(b)
		})
	}
	mux.HandleFunc("GET /media/t1.jpg", bild("1"))
	mux.HandleFunc("GET /media/t3", bild("3"))
	mux.HandleFunc("GET /api/v3/media/accounts/77/networks/5/sedona/2/thumbnail/thumbnail.jpg", bild("2"))
	mux.HandleFunc("POST /api/v4/accounts/77/media", auth(func(w http.ResponseWriter, r *http.Request) {
		if _, err := time.Parse("2006-01-02T15:04:05-0700", r.URL.Query().Get("start_time")); err != nil {
			w.WriteHeader(400)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		j(w, 200, map[string]any{"media": append([]any{}, f.Media...), "pagination_key": nil})
	}))
	mux.HandleFunc("POST /api/v1/accounts/77/networks/5/sync_modules/50/local_storage/manifest/request", auth(func(w http.ResponseWriter, r *http.Request) {
		j(w, 200, map[string]any{"id": 60, "network_id": 5})
	}))
	mux.HandleFunc("GET /api/v1/accounts/77/networks/5/sync_modules/50/local_storage/manifest/request/60", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		j(w, 200, map[string]any{"manifest_id": "1", "clips": append([]any{}, f.Clips...)})
	}))
	mux.HandleFunc("POST /test/bewegung", func(w http.ResponseWriter, r *http.Request) { f.clip(1, "Einfahrt", "pir", 0) })
	f.startFritz()
	mux.HandleFunc("POST /test/fritz/neu", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.FHosts = append(f.FHosts, &fritzHost{IP: "192.168.178.139", MAC: "84:B8:B8:00:00:01", Aktiv: "1", Name: "Tablet-unbekannt", Art: "802.11"})
		f.mu.Unlock()
	})
	mux.HandleFunc("POST /test/fritz/aktiv", func(w http.ResponseWriter, r *http.Request) { f.fritzAktiv(r.FormValue("name"), r.FormValue("an")) })
	mux.HandleFunc("POST /test/fritz/ruf", func(w http.ResponseWriter, r *http.Request) { f.fritzRuf(r.FormValue("zeile")) })
	mux.HandleFunc("POST /test/klingel", func(w http.ResponseWriter, r *http.Request) { f.clip(4, "Haustür", "button_press", 0) })

	live := auth(func(w http.ResponseWriter, r *http.Request) {
		j(w, 200, map[string]any{"command_id": 900, "polling_interval": 1, "server": "immis://" + f.immi + "/live/CONN1234567890AB__x?client_id=42", "liveview_token": "LT"})
	})
	mux.HandleFunc("POST /api/v6/accounts/77/networks/5/cameras/{id}/liveview", live)
	mux.HandleFunc("POST /api/v2/accounts/77/networks/5/doorbells/{id}/liveview", live)
	mux.HandleFunc("POST /api/v2/accounts/77/networks/5/owls/{id}/liveview", auth(func(w http.ResponseWriter, r *http.Request) {
		j(w, 409, map[string]any{"message": "System is busy, please wait", "code": 307})
	}))
	mux.HandleFunc("POST /network/5/camera/{id}/thumbnail", auth(func(w http.ResponseWriter, r *http.Request) { j(w, 200, map[string]any{"id": 901, "network_id": 5}) }))
	mux.HandleFunc("GET /network/5/command/{id}", auth(func(w http.ResponseWriter, r *http.Request) {
		j(w, 200, map[string]any{"status_code": 908, "complete": r.PathValue("id") == "901"})
	}))
	mux.HandleFunc("POST /network/5/command/900/done/", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.Done++
		f.mu.Unlock()
		j(w, 200, map[string]any{})
	}))

	sb := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			m := hmac.New(sha256.New, []byte("geheim"))
			m.Write([]byte("tok" + r.Header.Get("t") + r.Header.Get("nonce")))
			if r.Header.Get("Authorization") != "tok" || r.Header.Get("sign") != base64.StdEncoding.EncodeToString(m.Sum(nil)) {
				j(w, 401, map[string]any{"message": "Unauthorized"})
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /v1.1/devices", sb(func(w http.ResponseWriter, r *http.Request) {
		j(w, 200, map[string]any{"statusCode": 100, "body": map[string]any{"deviceList": []any{
			map[string]any{"deviceId": "HUB", "deviceName": "Hub", "deviceType": "Hub Mini"},
			map[string]any{"deviceId": "L1", "deviceName": "Haustür", "deviceType": "Smart Lock Pro", "group": false, "master": false}}}})
	}))
	mux.HandleFunc("GET /v1.1/devices/L1/status", sb(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		j(w, 200, map[string]any{"statusCode": 100, "body": map[string]any{"lockState": f.Lock, "doorState": f.Tuer, "battery": 82}})
	}))
	mux.HandleFunc("POST /v1.1/devices/L1/commands", sb(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Command string }
		json.NewDecoder(r.Body).Decode(&q)
		go func() {
			if os.Getenv("HAUSBLICK_TEST") != "" {
				time.Sleep(1500 * time.Millisecond)
			}
			f.mu.Lock()
			f.Lock = q.Command
			f.mu.Unlock()
		}()
		j(w, 200, map[string]any{"statusCode": 100, "body": map[string]any{}})
	}))
	mux.HandleFunc("GET /o/r/releases/latest/download/version.json", func(w http.ResponseWriter, r *http.Request) {
		j(w, 200, release{f.ExeVersion, "Test", srv.URL + "/o/r/x.exe", f.ExeSumme})
	})
	mux.HandleFunc("GET /o/r/x.exe", func(w http.ResponseWriter, r *http.Request) { w.Write(f.ExeInhalt) })

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		panic(err)
	}
	f.immi = ln.Addr().String()
	ml, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		panic(err)
	}
	mcsAddr, mcsTLS = ml.Addr().String(), &tls.Config{InsecureSkipVerify: true}
	go func() {
		for {
			c, err := ml.Accept()
			if err != nil {
				return
			}
			go f.serveMCS(c)
		}
	}()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serveImmi(c)
		}
	}()
	return f
}

func (f *Fake) clip(id int, name, quelle string, alter time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Media = append(f.Media, map[string]any{"id": 1000 + len(f.Media), "created_at": time.Now().Add(-alter).UTC().Format(time.RFC3339), "device_id": id, "device_name": name, "network_id": 5, "source": quelle, "clip_length": 5})
}

func (f *Fake) serveMCS(c net.Conn) {
	r := bufio.NewReader(c)
	if v, _ := r.ReadByte(); v != 41 {
		c.Close()
		return
	}
	for {
		tag, b, err := leseMCS(r)
		if err != nil {
			return
		}
		if tag == 2 {
			f.mu.Lock()
			f.Logins = append(f.Logins, b)
			f.mcsC = c
			f.mu.Unlock()
			c.Write([]byte{41})
			(&mcs{c: c}).sende(3, pbText(1, "ok"))
		}
	}
}

// klingelPush schickt eine verschlüsselte Nachricht so, wie sie über Firebase ankommt.
func (f *Fake) klingelPush(art, id string, kamera int, zeit time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mcsC == nil || f.empf == nil {
		return false
	}
	innen, _ := json.Marshal(map[string]any{"event_type": art, "category": "media", "camera": kamera, "network": 5, "created_at": zeit.UTC().Format(time.RFC3339)})
	text, _ := json.Marshal(map[string]any{"data": map[string]any{"payload": string(innen)}, "from": "351117235468"})
	pub, _ := ecdh.P256().NewPublicKey(f.empf)
	priv, _ := ecdh.P256().GenerateKey(rand.Reader)
	g, _ := priv.ECDH(pub)
	salt := zufall(16)
	a, nonce, _ := webpushSchluessel(g, f.auth, salt, f.empf, priv.PublicKey().Bytes())
	roh := a.Seal(nil, nonce, append([]byte{0, 0}, text...), nil)
	app := func(k, v string) []byte { return pbBytes(7, cat(pbText(1, k), pbText(2, v))) }
	return (&mcs{c: f.mcsC}).sende(8, cat(pbText(9, id), app("crypto-key", "dh="+b64.EncodeToString(priv.PublicKey().Bytes())),
		app("encryption", "salt="+b64.EncodeToString(salt)), pbInt(18, uint64(zeit.UnixMilli())), pbBytes(21, roh))) == nil
}

func (f *Fake) serveImmi(c net.Conn) {
	defer c.Close()
	h := make([]byte, 122)
	if _, err := io.ReadFull(c, h); err != nil {
		return
	}
	f.mu.Lock()
	f.Header = h
	f.mu.Unlock()
	go func() {
		k := make([]byte, 9)
		for {
			if _, err := io.ReadFull(c, k); err != nil {
				return
			}
			io.CopyN(io.Discard, c, int64(binary.BigEndian.Uint32(k[5:])))
			if k[0] == 0x0a {
				f.mu.Lock()
				f.Beats++
				f.mu.Unlock()
			}
		}
	}()
	send := func(typ byte, p []byte) error {
		b := binary.BigEndian.AppendUint32([]byte{typ, 0, 0, 0, 1}, uint32(len(p)))
		_, err := c.Write(append(b, p...))
		return err
	}
	time.Sleep(200 * time.Millisecond)
	send(0x0a, nil)
	send(0x05, []byte("Steuerdaten"))
	ts, _ := os.ReadFile(os.Getenv("HAUSBLICK_TEST") + "/live.ts")
	if len(ts) == 0 {
		ts = []byte(strings.Repeat("G"+strings.Repeat("x", 187), 70))
	}
	const block = 188 * 35
	takt := 40 * time.Second / time.Duration(len(ts)/block+1) // Testfilm dauert 40 s
	for i := 0; i < len(ts); i += block {
		if send(0, ts[i:min(i+block, len(ts))]) != nil {
			return
		}
		if len(ts) > 20000 {
			time.Sleep(takt)
		}
	}
}

func devStart() {
	if istHandy { // Testlauf im simulierten Handy: Dienste nachstellen, Fenster-Umwege gibt es dort nicht
		os.Setenv("HAUSBLICK_TEST", dataDir())
	}
	if os.Getenv("HAUSBLICK_ECHT") == "" {
		startFake()
		fmt.Println(oauthBase)
		fingerStand = func() FingerInfo {
			return FingerInfo{Leser: true, Bereit: true, Gesicht: os.Getenv("HAUSBLICK_GESICHT") != ""}
		}
		fingerPruefen = func(ctx context.Context, text string) error {
			fmt.Println("FINGER", text)
			select {
			case <-ctx.Done():
				fmt.Println("FINGER-ENDE")
				return errFingerAbbruch
			case ok := <-fingerTest:
				if ok {
					return nil
				}
				return errors.New("Der Finger wurde zu oft nicht erkannt. Nimm die PIN.")
			}
		}
		gehWarte, netzWarte, fernTakt = 4*time.Second, time.Second, 2*time.Second
		if istHandy { // Angaben für den Testlauf im simulierten Handy (landen im Systemprotokoll)
			fmt.Fprintln(os.Stderr, "DIENST", oauthBase)
			go func() {
				fmt.Fprintf(os.Stderr, "FINGERSTAND %+v\n", helloStand())
				r, err := http.Get("https://github.com/robots.txt")
				if err == nil {
					r.Body.Close()
				}
				fmt.Fprintln(os.Stderr, "NETZ", err == nil && r.StatusCode == 200, err)
			}()
		}
		taktCloud, taktPush = time.Second, 5*time.Second
		taktTuer, taktTuerFlink = 2*time.Second, time.Second
		taktFritz, wegNach, fortNach, rufNeu, taktMesh = time.Second, 3*time.Second, 5*time.Second, 2*time.Second, 2*time.Second
		riegelPruef = time.Second
	}
}

/* ---------- Nachgestellte Fritzbox ---------- */

func (f *Fake) startFritz() {
	j := func(w http.ResponseWriter, code int, v any) { w.WriteHeader(code); json.NewEncoder(w).Encode(v) }
	fritzErlaubt = func(ip net.IP) bool { return ip.IsLoopback() }
	f.FRecht = true
	g := func(n int, name, art, aktiv string) *fritzHost {
		return &fritzHost{IP: fmt.Sprint("192.168.178.", n), MAC: fmt.Sprintf("50:57:9C:00:00:%02X", n), Name: name, Art: art, Aktiv: aktiv}
	}
	f.FHosts = []*fritzHost{g(20, "Blink-Hub", "802.11", "1"), g(21, "SwitchBot-Hub-Mini-D3", "802.11", "1"), g(22, "FRITZ!Box 7590", "802.11", "1"),
		g(23, "Handy-Benjamin", "802.11", "1"), g(24, "Handy-Martina", "802.11", "0"), g(25, "PS5 & Co", "Ethernet", "1"), g(26, "Blink-Kamera-Keller", "", "0")}
	f.FHosts[3].MAC = "FE:BF:BA:00:00:01"
	f.FMesh = map[string]string{"FE:BF:BA:00:00:01": "n-1", "50:57:9C:00:00:14": "n-2", "84:B8:B8:00:00:01": "n-3"}
	mux := http.NewServeMux()
	srv := httptest.NewTLSServer(mux)
	_, fritzPort, _ = net.SplitHostPort(srv.Listener.Addr().String())
	nonce := "N1"
	angemeldet := func(w http.ResponseWriter, r *http.Request) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		alg := "MD5"
		kopf := []string{`Digest realm="HTTPS Access",nonce="` + nonce + `",algorithm=MD5,qop="auth"`}
		if f.FSHA {
			alg, kopf = "SHA-256", append(kopf, `Digest realm="HTTPS Access",nonce="`+nonce+`",algorithm=SHA-256,qop="auth,auth-int"`)
		}
		a := r.Header.Get("Authorization")
		if a != "" {
			f.FAn++
			_, cn, _ := strings.Cut(a, `cnonce="`)
			cn, _, _ = strings.Cut(cn, `"`)
			if a == digest([]string{`Digest realm="HTTPS Access",nonce="` + nonce + `",algorithm=` + alg + `,qop="auth"`}, "hausblick", "richtig", r.Method, r.URL.RequestURI(), cn) {
				return true
			}
			f.FFehl++
		}
		w.Header()["Www-Authenticate"] = kopf
		w.WriteHeader(401)
		return false
	}
	antwort := func(w http.ResponseWriter, r *http.Request, feld, wert string) {
		_, akt, _ := strings.Cut(r.Header.Get("SOAPAction"), "#")
		var b strings.Builder
		xml.EscapeText(&b, []byte(wert))
		fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="x"><%s>%s</%s></u:%sResponse></s:Body></s:Envelope>`, akt, feld, b.String(), feld, akt)
	}
	mux.HandleFunc("POST /upnp/control/hosts", func(w http.ResponseWriter, r *http.Request) {
		if !angemeldet(w, r) {
			return
		}
		f.mu.Lock()
		recht := f.FRecht
		f.mu.Unlock()
		if !recht {
			w.WriteHeader(500)
			fmt.Fprint(w, `<s:Envelope><s:Body><s:Fault><detail><UPnPError><errorCode>606</errorCode><errorDescription>Action Not Authorized</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`)
			return
		}
		if strings.HasSuffix(r.Header.Get("SOAPAction"), "MeshListPath") {
			antwort(w, r, "NewX_AVM-DE_MeshListPath", "/meshlist.lua?sid=abc")
			return
		}
		antwort(w, r, "NewX_AVM-DE_HostListPath", "/devicehostlist.lua?sid=abc&x=1")
	})
	mux.HandleFunc("GET /meshlist.lua", func(w http.ResponseWriter, r *http.Request) {
		type o = map[string]any
		box := func(uid, name, modell, rolle string) o {
			return o{"uid": uid, "device_name": name, "device_model": modell, "device_mac_address": "AA:00:00:00:00:0" + uid[2:], "is_meshed": true, "mesh_role": rolle, "node_interfaces": []any{}}
		}
		l := []any{box("n-1", "fritz.box", "FRITZ!Box 7590", "master"), box("n-2", "fritz.box", "FRITZ!Box 7590", "slave"), box("n-3", "FRITZ!WLAN Repeater 450E", "FRITZ!WLAN Repeater 450E", "slave")}
		f.mu.Lock()
		defer f.mu.Unlock()
		i := 10
		for mac, n := range f.FMesh {
			uid := fmt.Sprint("n-", i)
			i++
			link := func(stand, zu string) o {
				return o{"state": stand, "node_1_uid": zu, "node_2_uid": uid, "cur_data_rate_rx": 72000}
			}
			l = append(l, o{"uid": uid, "device_name": "x", "device_mac_address": mac, "is_meshed": false, "mesh_role": "unknown",
				"node_interfaces": []any{o{"mac_address": mac, "node_links": []any{link("DISCONNECTED", "n-9"), link("CONNECTED", n)}}}})
		}
		j(w, 200, o{"schema_version": "8.7", "nodes": l})
	})
	mux.HandleFunc("GET /tr64desc.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<root><serviceList><service><serviceType>urn:dslforum-org:service:Hosts:1</serviceType><controlURL>/upnp/control/hosts</controlURL></service><service><serviceType>urn:dslforum-org:service:X_AVM-DE_HostFilter:1</serviceType><controlURL>/upnp/control/filter-test</controlURL></service></serviceList></root>`)
	})
	mux.HandleFunc("POST /upnp/control/filter-test", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !angemeldet(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.FSperrN++
		if r.Header.Get("SOAPAction") != "urn:dslforum-org:service:X_AVM-DE_HostFilter:1#DisallowWANAccessByIP" {
			w.WriteHeader(500)
			return
		}
		for _, h := range f.FHosts {
			if h.IP == xmlFeld(b, "NewIPv4Address") && !f.FTaub {
				h.Gesperrt = xmlFeld(b, "NewDisallow")
			}
		}
		fmt.Fprint(w, `<s:Envelope><s:Body/></s:Envelope>`)
	})
	mux.HandleFunc("GET /devicehostlist.lua", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("sid") != "abc" || r.FormValue("x") != "1" {
			w.WriteHeader(403)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		fmt.Fprint(w, `<?xml version="1.0" encoding="utf-8"?><List>`)
		for i, h := range f.FHosts {
			var n strings.Builder
			xml.EscapeText(&n, []byte(h.Name))
			fmt.Fprintf(w, `<Item><Index>%d</Index><IPAddress>%s</IPAddress><MACAddress>%s</MACAddress><Active>%s</Active><HostName>%s</HostName><InterfaceType>%s</InterfaceType><X_AVM-DE_Port>0</X_AVM-DE_Port><X_AVM-DE_Speed>72</X_AVM-DE_Speed><X_AVM-DE_Guest>0</X_AVM-DE_Guest><X_AVM-DE_VPN>0</X_AVM-DE_VPN><X_AVM-DE_Disallow>%s</X_AVM-DE_Disallow></Item>`, i+1, h.IP, h.MAC, h.Aktiv, n.String(), h.Art, h.Gesperrt)
		}
		fmt.Fprint(w, `<Item><Index>99</Index><IPAddress>192.168.178.201</IPAddress><MACAddress></MACAddress><Active>0</Active><HostName>VPN</HostName><X_AVM-DE_VPN>1</X_AVM-DE_VPN></Item></List>`)
	})
	mux.HandleFunc("POST /upnp/control/x_contact", func(w http.ResponseWriter, r *http.Request) {
		if !angemeldet(w, r) {
			return
		}
		if strings.HasSuffix(r.Header.Get("SOAPAction"), "GetPhonebookList") {
			antwort(w, r, "NewPhonebookList", "0")
			return
		}
		b, _ := io.ReadAll(r.Body)
		if xmlFeld(b, "NewPhonebookID") != "0" {
			w.WriteHeader(500)
			return
		}
		antwort(w, r, "NewPhonebookURL", "http://192.168.178.1:49000/phonebook.lua?sid=abc&pbid=0")
	})
	mux.HandleFunc("GET /phonebook.lua", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version="1.0" encoding="utf-8"?><phonebooks><phonebook name="Telefonbuch"><contact><category>0</category><person><realName>Oma &amp; Opa</realName></person><telephony nid="2"><number type="home" id="0">+49 5732 111222</number><number type="mobile" id="1">333444</number></telephony></contact></phonebook></phonebooks>`)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	_, fritzRufPort, _ = net.SplitHostPort(ln.Addr().String())
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.rufC = append(f.rufC, c)
			f.mu.Unlock()
		}
	}()
}

func (f *Fake) fritzAktiv(name, an string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range f.FHosts {
		if h.Name == name {
			h.Aktiv = an
		}
	}
}

func (f *Fake) fritzRuf(z string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.rufC {
		fmt.Fprint(c, z+"\r\n")
	}
}

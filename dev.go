//go:build dev

package main

// Nachgestellte Dienste (Blink, SwitchBot, GitHub) zum Testen ohne echte Kameras. Nie in der fertigen exe.

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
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
	mu         sync.Mutex
	access     string
	refresh    string
	n          int
	Lock       string
	Done       int
	Header     []byte
	Challenge  string
	Beats      int
	ExeInhalt  []byte
	ExeVersion string
	ExeSumme   string
	immi       string
	RefreshTot bool
	Media      []any
	Clips      []any
	Lokal      bool
	Unscharf   bool
}

func startFake() *Fake {
	f := &Fake{Lock: "lock", ExeInhalt: []byte("MZtest"), ExeVersion: "9.0.0"}
	s := sha256.Sum256(f.ExeInhalt)
	f.ExeSumme = hex.EncodeToString(s[:])
	mux := http.NewServeMux()
	srv := httptest.NewUnstartedServer(mux)
	srv.StartTLS()
	cert := srv.TLS.Certificates[0]
	srv.Close()
	srv = httptest.NewServer(mux)
	oauthBase, restProd, sbBase, githubBase = srv.URL, srv.URL, srv.URL, srv.URL+"/"
	restURL = func(string) string { return srv.URL }
	j := func(w http.ResponseWriter, code int, v any) { w.WriteHeader(code); json.NewEncoder(w).Encode(v) }

	mux.HandleFunc("GET /oauth/v2/authorize", func(w http.ResponseWriter, r *http.Request) {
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
			"doorbells": []any{map[string]any{"id": 4, "name": "Haustür", "network_id": 5, "type": "lotus", "status": "offline", "battery": "ok", "thumbnail": nil, "serial": "G8T1000000000004"}}})
	}))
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
		j(w, 200, map[string]any{"statusCode": 100, "body": map[string]any{"lockState": f.Lock, "doorState": "closed", "battery": 82}})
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
	if os.Getenv("HAUSBLICK_ECHT") == "" {
		startFake()
		fmt.Println(oauthBase)
		taktCloud = time.Second
	}
}

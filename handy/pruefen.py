"""Spielt die Handy-App im Android-Emulator durch (mit nachgestellten Diensten). Läuft auf GitHub."""
import base64, re, subprocess, sys, time, urllib.request
import json
import websocket

PAKET = "de.hausblick.app"

class Seite:
    """Steuert die Oberfläche über die Entwicklerschnittstelle der Android-Ansicht."""
    def __init__(self):
        for _ in range(40):
            try:
                l = [x for x in json.load(urllib.request.urlopen("http://127.0.0.1:9222/json", timeout=5)) if x["type"] == "page"]
                if l: break
            except OSError: pass
            time.sleep(.5)
        self.ws = websocket.create_connection(l[0]["webSocketDebuggerUrl"], suppress_origin=True, timeout=30)
        self.n = 0
    def js(self, x, versuch=0):
        self.n += 1
        self.ws.send(json.dumps({"id": self.n, "method": "Runtime.evaluate", "params": {"expression": x, "returnByValue": True, "awaitPromise": True, "userGesture": True}}))
        while True:
            a = json.loads(self.ws.recv())
            if a.get("id") == self.n:
                if "error" in a: # Seite wird gerade neu geladen
                    if versuch > 10: raise RuntimeError(str(a["error"]))
                    time.sleep(1); return self.js(x, versuch + 1)
                r = a["result"]
                if "exceptionDetails" in r: raise RuntimeError(json.dumps(r["exceptionDetails"])[:600])
                return r["result"].get("value")
    def da(self, sel, text=None, s=40):
        """Wartet auf ein sichtbares Element (mit genau diesem Text) und merkt es sich in window.__e."""
        x = f"(()=>{{window.__e=[...document.querySelectorAll({json.dumps(sel)})].find(e=>e.getClientRects().length&&({json.dumps(text)}===null||e.textContent.trim()==={json.dumps(text)}));return !!window.__e}})()"
        return warte(sel + " " + str(text), lambda: self.js(x), s)
    def tippe(self, sel, text=None): self.da(sel, text); self.js("__e.click()")
    def fuelle(self, sel, wert): self.da(sel); self.js(f"__e.focus();__e.value={json.dumps(wert)};__e.dispatchEvent(new Event('input',{{bubbles:true}}))")
def adb(*a, check=True):
    r = subprocess.run(["adb", *a], capture_output=True, text=True)
    if check and r.returncode: print("adb", a, r.stdout, r.stderr); sys.exit(1)
    return r.stdout.strip()
def log(): return adb("logcat", "-d", "-s", "HausBlick:*", "AndroidRuntime:E", "DEBUG:F")
def warte(was, f, s=40):
    for _ in range(s * 2):
        v = f()
        if v: return v
        time.sleep(.5)
    print("ZEIT ABGELAUFEN:", was); print(log()[-6000:]); bild("fehler"); sys.exit(1)
def bild(name):
    subprocess.run("adb exec-out screencap -p > s.png && convert s.png -resize 360x -quality 55 s.jpg", shell=True)
    print("BILD", name); print(base64.encodebytes(open("s.jpg", "rb").read()).decode()); print("BILDENDE")

def absturz(art, fehler, spur):
    import traceback
    traceback.print_exception(art, fehler, spur)
    print("PROTOKOLL"); print(adb("logcat", "-d", "-v", "time", "-s", "HausBlick:*", "AndroidRuntime:E", "DEBUG:F", "ActivityManager:I", "lowmemorykiller:*", "lmkd:*", check=False)[-9000:])
sys.excepthook = absturz
adb("install", "-r", sys.argv[1])
adb("logcat", "-c")
adb("shell", "am", "start", "-W", "-n", PAKET + "/.MainActivity")
dienst = warte("Kern startet", lambda: re.search(r"DIENST http://127.0.0.1:(\d+)", log()))
adb("push", "live.ts", "/data/local/tmp/live.ts")
adb("shell", f"run-as {PAKET} cp /data/local/tmp/live.ts files/daten/live.ts")
port = dienst[1]
adb("forward", "tcp:" + port, "tcp:" + port)
def post(w): urllib.request.urlopen(urllib.request.Request(f"http://127.0.0.1:{port}{w}", method="POST", data=b""), timeout=10)
print("Finger:", warte("Fingerstand", lambda: re.search(r"FINGERSTAND.*", log()))[0])
netz = warte("Netz", lambda: re.search(r"NETZ .*", log()))[0]; print(netz)
assert netz.startswith("NETZ true"), "Namensauflösung oder Zertifikate"
pid = adb("shell", "pidof", PAKET).split()[0]
adb("forward", "tcp:9222", "localabstract:webview_devtools_remote_" + pid)
g = Seite()
print("Browser", g.js("navigator.userAgent"))
g.da("#kameras form")
assert g.js("document.documentElement.className") == "handy"
bild("start")
g.fuelle("[name=email]", "t@e.de"); g.fuelle("[name=passwort]", "richtig"); g.tippe("button", "Anmelden")
g.fuelle("[name=code]", "123456"); g.tippe("button", "Bestätigen"); g.da(".kamera")
g.fuelle("[name=token]", "tok"); g.fuelle("[name=secret]", "geheim"); g.fuelle("#tuer [name=pin]", "4711"); g.tippe("button", "Verbinden")
g.da(".zu .zustand"); time.sleep(1); bild("uebersicht")
g.tippe("#einstellungen"); time.sleep(1); bild("einstellungen")
g.js("[...document.querySelectorAll('dialog .zeile')].find(z=>z.textContent.includes('Entriegeln mit Fingerabdruck')).querySelector('button').click()")
g.fuelle("dialog [name=pin]", "4711"); g.tippe("dialog button[type=submit]"); time.sleep(1); post("/test/finger?ok=1")
warte("Finger an", lambda: g.js("stand.finger")); print("Finger eingeschaltet")
# Schnellzugriff wie von der Kachel, App läuft schon
adb("shell", "am", "start", "-n", PAKET + "/.MainActivity", "--es", "ziel", "klingel")
g.da(".zeichen"); time.sleep(3)
print("Video", g.js("(()=>{const v=document.querySelector('video');return [v.videoWidth,v.currentTime]})()"), "|", g.js("document.querySelector('.ruf').textContent"))
assert g.js("document.querySelector('video').currentTime") > 0.5
bild("schnellzugriff")
post("/test/finger?ok=1"); g.da(".offen .zustand"); print("entriegelt")
# Fritzbox und Gesichter auf dem Handy
g.js("ruf('fritz/verbinden', {adresse: 'localhost', benutzer: 'hausblick', passwort: 'richtig'}).then(() => ladeStand()).then(() => ladeNetz())")
warte("Fritzbox", lambda: g.js("ladeNetz().then(() => netz.erreicht && netz.geraete.length > 3)")); print("Fritzbox:", g.js("document.querySelector('#netz').innerText")); bild("fritzbox")
print("Gesichtsmodelle:", g.js("ladeGesicht().then(f => f.tf.getBackend())"))
print("Leeres Bild:", g.js("(async()=>{const c=document.createElement('canvas');c.width=640;c.height=480;return (await findeGesichter(c,640,480)).length})()"))
# Wache: läuft ohne Oberfläche weiter und meldet sich beim Verlassen des WLANs
adb("shell", "pm", "grant", PAKET, "android.permission.POST_NOTIFICATIONS")
adb("shell", "dumpsys", "deviceidle", "whitelist", "+" + PAKET)
g.js("ruf('handy/wache', {an: true})"); time.sleep(2)
warte("Wachdienst", lambda: "isForeground=true" in adb("shell", "dumpsys", "activity", "services", PAKET)); print("Wache läuft im Vordergrunddienst")
assert "act=takt" in adb("shell", "dumpsys", "alarm") or "*walarm*:takt" in adb("shell", "dumpsys", "alarm"), "Wecker fehlt"
adb("shell", "input", "keyevent", "BACK"); adb("shell", "input", "keyevent", "HOME"); time.sleep(2)
def hinweise(): return re.findall(r"android\.(?:bigText|text)=String \((.*)\)", adb("shell", "dumpsys", "notification", "--noredact"))
adb("shell", "svc", "wifi", "disable")
warte("Meldung beim Weggehen", lambda: any("nicht verriegelt" in x for x in hinweise()), 60); print("Meldung:", hinweise())
adb("root"); time.sleep(4); adb("wait-for-device"); adb("forward", "tcp:" + port, "tcp:" + port); adb("forward", "tcp:9222", "localabstract:webview_devtools_remote_" + pid)
adb("shell", "am", "start-foreground-service", "-n", PAKET + "/.WachDienst", "-a", "riegeln")
warte("Verriegeln aus der Meldung", lambda: any("ist verriegelt" in x for x in hinweise()), 60); print("Meldung:", hinweise())
adb("shell", "svc", "wifi", "enable")
adb("shell", "am", "start", "-W", "-n", PAKET + "/.MainActivity"); time.sleep(3); g = Seite(); bild("wieder da")
print("derselbe Kern:", adb("shell", "pidof", PAKET).split()[0] == pid)
g.js("ruf('handy/wache', {an: false})"); time.sleep(2)
assert "isForeground=true" not in adb("shell", "dumpsys", "activity", "services", PAKET), "Wache lässt sich nicht abschalten"
adb("shell", "input", "keyevent", "HOME"); time.sleep(3)
print("Livebild im Hintergrund:", g.js("[document.hidden, document.querySelectorAll('.live').length]"))
g.ws.close()
adb("shell", "am", "force-stop", PAKET); time.sleep(1); adb("logcat", "-c")
# Kaltstart über den Schnellzugriff: Anmeldung muss gespeichert sein
adb("shell", "am", "start", "-W", "-n", PAKET + "/.MainActivity", "--es", "ziel", "klingel")
warte("Neustart", lambda: "DIENST" in log())
pid = adb("shell", "pidof", PAKET).split()[0]
adb("forward", "tcp:9222", "localabstract:webview_devtools_remote_" + pid)
time.sleep(4)
g = Seite()
print("nach Neustart:", g.js("JSON.stringify([stand.email||'', stand.switchbot, stand.finger, location.search])"))
assert g.js("stand.email") == "t@e.de" and g.js("stand.finger"), "Anmeldung nicht gespeichert"
bild("neustart")
print("Kacheldienst:", "TuerKachel" in adb("shell", "dumpsys", "package", PAKET))
print("Kernabbrüche:", len(re.findall(r"Wache:|unerwartet", log())))
print("ALLES GUT")

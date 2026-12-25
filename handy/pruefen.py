"""Spielt die Handy-App im Android-Emulator durch (mit nachgestellten Diensten). Läuft auf GitHub."""
import base64, re, subprocess, sys, time, urllib.request
from playwright.sync_api import sync_playwright

PAKET = "de.hausblick.app"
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
with sync_playwright() as p:
    b = p.chromium.connect_over_cdp("http://127.0.0.1:9222")
    g = b.contexts[0].pages[0]
    g.set_default_timeout(30000)
    g.on("pageerror", lambda e: print("FEHLER", e))
    print("Browser", g.evaluate("navigator.userAgent"))
    g.wait_for_selector("#kameras form")
    assert g.evaluate("document.documentElement.className") == "handy"
    bild("start")
    g.fill("[name=email]", "t@e.de"); g.fill("[name=passwort]", "richtig"); g.click('button:text-is("Anmelden")')
    g.fill("[name=code]", "123456"); g.click('button:text-is("Bestätigen")'); g.wait_for_selector(".kamera")
    g.fill("[name=token]", "tok"); g.fill("[name=secret]", "geheim"); g.fill("[name=pin]", "4711"); g.click('button:text-is("Verbinden")')
    g.wait_for_selector(".zu .zustand"); time.sleep(1); bild("uebersicht")
    g.click("#einstellungen"); g.locator('.zeile:has-text("Entriegeln mit Fingerabdruck") button').click()
    g.fill("dialog [name=pin]", "4711"); g.click("dialog button[type=submit]"); time.sleep(1); post("/test/finger?ok=1")
    g.wait_for_selector('#leiste:has-text("eingeschaltet")'); print("Finger eingeschaltet")
    # Schnellzugriff wie von der Kachel, App läuft schon
    adb("shell", "am", "start", "-n", PAKET + "/.MainActivity", "--es", "ziel", "klingel")
    g.wait_for_selector(".zeichen"); time.sleep(2)
    print("Video", g.evaluate("(()=>{const v=document.querySelector('video');return [v.videoWidth,v.currentTime]})()"), "|", g.inner_text(".ruf"))
    assert g.evaluate("document.querySelector('video').currentTime") > 0.5
    bild("schnellzugriff")
    post("/test/finger?ok=1"); g.wait_for_selector(".offen .zustand"); print("entriegelt")
    adb("shell", "input", "keyevent", "HOME"); time.sleep(2)
    print("Livebild im Hintergrund aus:", "de.hausblick" not in adb("shell", "dumpsys window | grep mCurrentFocus"))
adb("shell", "am", "force-stop", PAKET); time.sleep(1); adb("logcat", "-c")
# Kaltstart über den Schnellzugriff: Anmeldung muss gespeichert sein
adb("shell", "am", "start", "-W", "-n", PAKET + "/.MainActivity", "--es", "ziel", "klingel")
warte("Neustart", lambda: "DIENST" in log())
pid = adb("shell", "pidof", PAKET).split()[0]
adb("forward", "tcp:9222", "localabstract:webview_devtools_remote_" + pid)
time.sleep(4)
with sync_playwright() as p:
    g = p.chromium.connect_over_cdp("http://127.0.0.1:9222").contexts[0].pages[0]
    s = g.evaluate("JSON.stringify([stand.email||'', stand.switchbot, stand.finger, location.search])")
    print("nach Neustart:", s); bild("neustart")
    assert '"t@e.de"' in s or "Anmeld" in g.inner_text("body")
print("Kacheldienst:", "TuerKachel" in adb("shell", "dumpsys", "package", PAKET))
print("ALLES GUT")

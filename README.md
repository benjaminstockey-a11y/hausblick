# HausBlick

Windows-Programm: Livebilder der eigenen Blink-Kameras ansehen und das SwitchBot-Türschloss ver- und entriegeln.

- **Fritzbox (nur Windows):** meldet neue Geräte und Ausfälle im Heimnetz, zeigt, welche Handys im WLAN sind, und Anrufe auf dem Festnetz. HausBlick liest nur. Es braucht einen eigenen Fritzbox-Benutzer und für Anrufe den Anrufmonitor (`#96*5*` am Telefon).
- **Installieren:** `HausBlick-Setup.exe` starten. Keine Administratorrechte nötig.
- **Handy (Android 11 oder neuer):** `HausBlick.apk` aus dem Release „Handy-App“ installieren.
- **Zugangsdaten** liegen mit der Windows-Datenschutzfunktion (DPAPI) verschlüsselt in `%APPDATA%\HausBlick`, auf dem Handy mit einem Schlüssel aus dem Android-Schlüsselspeicher. Im Quellcode stehen keine Zugangsdaten.
- **Neue Version:** Nummer in `VERSION` erhöhen und auf `main` übertragen. Der Rest läuft automatisch; die erste Zeile der Commit-Nachricht erscheint als Update-Text.
- **Handy-App:** Nummer in `handy/VERSION` erhöhen. GitHub baut sie und spielt sie im Emulator durch; signiert wird außerhalb, der Schlüssel liegt nicht im Repository.
- **Bauen:** `bash bauen.sh <Konto> <Repository>`; **Testen:** `go test -tags dev .` (mit nachgestellten Diensten).

Blink bietet keine offizielle Schnittstelle. Anmeldung und Livebild folgen dem quelloffenen Projekt [blinkpy](https://github.com/fronzbot/blinkpy) (MIT). Änderungen bei Blink können HausBlick vorübergehend außer Betrieb setzen. Das schnelle Klingeln empfängt Push-Nachrichten nach dem Verfahren von [ha-blink-live-events](https://github.com/CoreyHayward/ha-blink-live-events) und [@eneris/push-receiver](https://github.com/eneris/push-receiver) (beide MIT). Videowiedergabe: [mpegts.js](https://github.com/xqq/mpegts.js) (Apache 2.0).

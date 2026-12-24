# HausBlick

Windows-Programm: Livebilder der eigenen Blink-Kameras ansehen und das SwitchBot-Türschloss ver- und entriegeln.

- **Installieren:** `HausBlick-Setup.exe` starten. Keine Administratorrechte nötig.
- **Zugangsdaten** liegen mit der Windows-Datenschutzfunktion (DPAPI) verschlüsselt in `%APPDATA%\HausBlick`. Im Quellcode stehen keine Zugangsdaten.
- **Neue Version:** Nummer in `VERSION` erhöhen und auf `main` übertragen. Der Rest läuft automatisch; die erste Zeile der Commit-Nachricht erscheint als Update-Text.
- **Bauen:** `bash bauen.sh <Konto> <Repository>`; **Testen:** `go test -tags dev .` (mit nachgestellten Diensten).

Blink bietet keine offizielle Schnittstelle. Anmeldung und Livebild folgen dem quelloffenen Projekt [blinkpy](https://github.com/fronzbot/blinkpy) (MIT). Änderungen bei Blink können HausBlick vorübergehend außer Betrieb setzen. Videowiedergabe: [mpegts.js](https://github.com/xqq/mpegts.js) (Apache 2.0).

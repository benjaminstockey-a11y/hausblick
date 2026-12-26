//go:build !windows && !android

package main

// Ersatz für die Windows-Teile, damit sich Programmkern und Oberfläche unter Linux testen lassen.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const needSetup = false

func info(t string)                      { fmt.Println(t) }
func fail(t string)                      { fmt.Println("FEHLER:", t) }
func installDir() string                 { return filepath.Join(os.TempDir(), "hausblick-inst") }
func installedExe() string               { return filepath.Join(installDir(), ExeName) }
func runSetup(string)                    {}
func uninstall()                         {}
func cleanupOld()                        {}
func registerUninstall()                 {}
func openWindow(u string)                { fmt.Println(u) }
func detached(string, ...string) error   { return errors.New("nur unter Windows") }
func replaceFile(a, b string) error      { return os.Rename(a, b) }
func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }
func browserOeffnen(u string) error      { fmt.Println("BROWSER", u); return nil }
func fensterAbwarten()                   {}
func fensterZeigen()                     {}
func autostart(bool) error               { return nil }
func dataDir() string {
	d := os.Getenv("HAUSBLICK_DATEN")
	if d == "" {
		d = filepath.Join(os.TempDir(), "hausblick-daten")
	}
	_ = os.MkdirAll(d, 0o700)
	return d
}

func helloStand() FingerInfo { return FingerInfo{Grund: "Nur unter Windows verfügbar."} }
func helloPruefen(context.Context, string) error {
	return errors.New("nur unter Windows")
}

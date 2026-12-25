// HausBlick – Blink-Kameras ansehen und die SwitchBot-Haustür bedienen.
// Eine einzige exe ist Setup, Programm und Updater zugleich.
package main

import (
	"os"
	"path/filepath"
	"strings"
)

// Werden beim Bauen per -ldflags gesetzt.
var (
	Version   = "0.0.0-dev"
	RepoOwner = ""
	RepoName  = ""
)

const (
	AppName     = "HausBlick" // interner Name: Installations- und Datenordner (nicht ändern)
	DisplayName = "HausBlick"
	AppID       = "HausBlick"
	ExeName     = "HausBlick.exe"
)

var Port = 0

func main() {
	if istHandy {
		runHandy()
		return
	}
	has := func(f string) bool {
		for _, a := range os.Args[1:] {
			if a == f {
				return true
			}
		}
		return false
	}
	if has("--urheber") {
		info(urheber)
		return
	}
	if has("--uninstall") {
		uninstall()
		return
	}
	self, _ := os.Executable()
	self, _ = filepath.Abs(self)
	if needSetup && !strings.EqualFold(filepath.Clean(self), filepath.Clean(installedExe())) {
		runSetup(self)
		return
	}
	runApp(has("--relaunch"), has("--hintergrund"))
}

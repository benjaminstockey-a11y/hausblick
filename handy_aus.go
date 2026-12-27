//go:build !android

package main

import "errors"

type botschaft struct {
	ID     int64
	Art    string
	Text   string
	Zahl   int
	Ok     bool
	Fehler string
	Liste  []string
}

func handyStart() (string, error) { return "", errors.New("nur auf Android") }

var sendeApp = func(botschaft) int64 { return 0 }

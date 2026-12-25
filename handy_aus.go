//go:build !android

package main

import "errors"

type botschaft struct {
	Art, Text string
	Zahl      int
}

func handyStart() (string, error) { return "", errors.New("nur auf Android") }
func sendeApp(botschaft) int64    { return 0 }

//go:build !android

package main

import "embed"

// Erkennungsmodelle aus @vladmandic/face-api (MIT). Sie laufen im HausBlick-Fenster, nichts davon geht ins Internet.
//
//go:embed gesicht
var gesichtFS embed.FS

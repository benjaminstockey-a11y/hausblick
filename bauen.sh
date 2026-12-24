#!/usr/bin/env bash
# Baut HausBlick-Setup.exe (Symbol steckt in symbol_windows_amd64.syso, erzeugt aus assets/app.rc mit windres).
# Aufruf: bash bauen.sh <GitHub-Konto> <Repository>
set -euo pipefail
cd "$(dirname "$0")"
V="$(tr -d '[:space:]' < VERSION)"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -H=windowsgui -X main.Version=$V -X main.RepoOwner=$1 -X main.RepoName=$2" -o HausBlick-Setup.exe .

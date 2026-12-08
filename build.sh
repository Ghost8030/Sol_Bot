#!/usr/bin/env sh
# Builds Solana_Paper_Desk.exe (x64 + ARM64) into dist/: one program,
# no console window, icon and version info from rsrc_windows_*.syso.
# Icon changed? python3 packaging/make_icon.py && cp packaging/icon.png web/ winres/
#               go run github.com/tc-hib/go-winres@latest make --in winres/winres.json --arch amd64,arm64
set -e
cd "$(dirname "$0")"
go vet ./...
GOOS=windows go vet ./...
go test ./...
mkdir -p dist
FLAGS='-s -w -H windowsgui'
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$FLAGS" -o dist/Solana_Paper_Desk.exe .
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "$FLAGS" -o dist/Solana_Paper_Desk_ARM64.exe .
echo "Fertig: dist/"

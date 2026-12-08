#!/usr/bin/env sh
# Builds the Windows executables (x64 + ARM64) into dist/.
set -e
cd "$(dirname "$0")"
go vet ./...
go test ./...
mkdir -p dist
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/Solana_Paper_Desk_V3.exe .
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/Solana_Paper_Desk_V3_ARM64.exe .
echo "Fertig: dist/"

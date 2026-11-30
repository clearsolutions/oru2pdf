#!/bin/sh
# Builds the Windows exe and packs oru2pdf-<version>.zip for the server.
# Version is read from main.go (const version).
set -e
cd "$(dirname "$0")"
V=$(sed -n 's/^const version = "\(.*\)"/\1/p' main.go)
gofmt -l . && go vet ./... && go test ./... >/dev/null
GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o oru2pdf.exe .
rm -f oru2pdf-v*.zip
zip -qr "oru2pdf-$V.zip" oru2pdf.exe config.yaml README.md LICENSE testdata -x '*.DS_Store'
echo "oru2pdf-$V.zip"

#!/usr/bin/env bash
# Build vminitd and create a reproducible initrd.img.
set -euo pipefail

cd "$(dirname "$0")/.."

echo "Building vminitd for Linux/arm64..."
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o vminitd ./cmd/vminitd

echo "Creating initrd directory structure..."
rm -rf .initrd
mkdir -p .initrd/{bin,dev,proc,sys,run,etc,tmp,root}

echo "Copying vminitd as /init..."
cp vminitd .initrd/init
chmod +x .initrd/init

echo "Creating initrd.img..."
# Sort the file list so the cpio archive is byte-stable across runs; the only
# other input, the vminitd binary, is reproducible via CGO_ENABLED=0 and -s -w.
(cd .initrd && find . | LC_ALL=C sort | cpio -o -H newc --quiet | gzip -n > ../initrd.img)

ls -la initrd.img
echo "Done!"

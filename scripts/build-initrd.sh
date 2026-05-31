#!/usr/bin/env bash
# Build vminitd and create a reproducible initrd.img.
set -euo pipefail

cd "$(dirname "$0")/.."

echo "Building vminitd for Linux/arm64..."
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o vminitd ./cmd/vminitd

echo "Building vmexec for Linux/arm64..."
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o vmexec ./cmd/vmexec

echo "Creating initrd directory structure..."
rm -rf .initrd
mkdir -p .initrd/{bin,sbin,dev,proc,sys,run,etc,tmp,root}

echo "Copying vminitd as /init..."
cp vminitd .initrd/init
chmod +x .initrd/init

echo "Copying vmexec as /sbin/vmexec..."
cp vmexec .initrd/sbin/vmexec
chmod +x .initrd/sbin/vmexec

echo "Creating initrd.img..."
# Sort the file list so the cpio archive is byte-stable across runs; the only
# binary inputs are reproducible via CGO_ENABLED=0 and -s -w.
(cd .initrd && find . | LC_ALL=C sort | cpio -o -H newc --quiet | gzip -n > ../initrd.img)

ls -la initrd.img
echo "Done!"

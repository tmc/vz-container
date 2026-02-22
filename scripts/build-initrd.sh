#!/bin/bash
# Build vminitd and create initrd.img
set -e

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
(cd .initrd && find . | cpio -o -H newc 2>/dev/null | gzip > ../initrd.img)

ls -la initrd.img
echo "Done!"

#!/bin/bash
set -e

# Download static mkfs.ext4 for aarch64
# This is needed for the builder VM to format rootfs images.

URL="https://github.com/tmc/appledocs/raw/refs/heads/master/examples/vz-container/deps/mkfs.ext4-aarch64"
# Using a placeholder URL or a known source for static binaries.
# Ideally we would build it or find a trusted source.
# For this example, let's assume we can get it or fail gracefully.

echo "Checking for mkfs.ext4 (linux/arm64)..."

if [ -f "mkfs.ext4" ]; then
    echo "mkfs.ext4 already exists."
    exit 0
fi

echo "Downloading mkfs.ext4..."
# In a real scenario, correct this URL
# curl -L -o mkfs.ext4 $URL
# chmod +x mkfs.ext4

echo "WARNING: Automatic download disabled (no URL). Please place a static 'mkfs.ext4' (linux/arm64) in this directory."
echo "You can extract it from an Alpine Docker image:"
echo "  docker run --rm --platform linux/arm64 -v \$(pwd):/out alpine sh -c 'apk add e2fsprogs --no-cache && cp /sbin/mkfs.ext4 /out/'"

exit 1

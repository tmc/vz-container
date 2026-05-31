#!/usr/bin/env bash
# bootstrap-kernel.sh fetches a verified Alpine Linux "virt" kernel for the
# guest VM into ~/.vz-container/kernel/vmlinuz.
#
# The kernel package is verified before extraction. If the mirror publishes a
# per-file sha256 sidecar, the sidecar is used. Otherwise callers must provide
# ALPINE_APK_SHA256 with the expected linux-virt .apk digest. If neither digest
# source is available, the script fails rather than installing an unverified
# kernel.
#
# Environment overrides:
#   ALPINE_VERSION   Alpine release series (default 3.21)
#   ALPINE_ARCH      apk arch (default aarch64)
#   ALPINE_MIRROR    mirror base URL (default https://dl-cdn.alpinelinux.org/alpine)
#   ALPINE_APK_SHA256 expected linux-virt .apk sha256 when the mirror has no sidecar
#   VZ_KERNEL_DIR    install dir (default ~/.vz-container/kernel)
#   FORCE=1          re-download even if a kernel is already present
set -euo pipefail

ALPINE_VERSION="${ALPINE_VERSION:-3.21}"
ALPINE_ARCH="${ALPINE_ARCH:-aarch64}"
ALPINE_MIRROR="${ALPINE_MIRROR:-https://dl-cdn.alpinelinux.org/alpine}"
KERNEL_DIR="${VZ_KERNEL_DIR:-$HOME/.vz-container/kernel}"
REPO="main"

err() { echo "bootstrap-kernel: $*" >&2; exit 1; }

for tool in curl tar sha256sum; do
  command -v "$tool" >/dev/null 2>&1 || {
    # macOS ships shasum, not sha256sum; adapt.
    if [ "$tool" = "sha256sum" ] && command -v shasum >/dev/null 2>&1; then
      sha256sum() { shasum -a 256 "$@"; }
      continue
    fi
    err "required tool not found: $tool"
  }
done

if [ -f "$KERNEL_DIR/vmlinuz" ] && [ "${FORCE:-0}" != "1" ]; then
  echo "kernel already present: $KERNEL_DIR/vmlinuz (set FORCE=1 to refresh)"
  exit 0
fi

base="$ALPINE_MIRROR/v$ALPINE_VERSION/$REPO/$ALPINE_ARCH"
index_url="$base/APKINDEX.tar.gz"

workdir="$(mktemp -d)"
trap 'rm -rf "$workdir"' EXIT

echo "fetching APKINDEX from $index_url"
curl -fsSL --max-time 120 -o "$workdir/APKINDEX.tar.gz" "$index_url" \
  || err "failed to download APKINDEX (check ALPINE_VERSION/ALPINE_MIRROR)"
tar -xzf "$workdir/APKINDEX.tar.gz" -C "$workdir" APKINDEX \
  || err "failed to extract APKINDEX"

# APKINDEX is a sequence of blank-line-separated records with one field per
# line: P:<name>, V:<version>, C:Q1<base64 sha1>, etc. Find the linux-virt
# record and read its package version. The C: field is apk-tools metadata, not
# a sha256 digest of the .apk file, so it is not used as a package verifier.
pkg_version="$(awk -v RS="" '/(^|\n)P:linux-virt(\n|$)/ {
  for (i = 1; i <= NF; i++) if ($i ~ /^V:/) { sub(/^V:/, "", $i); print $i; exit }
}' "$workdir/APKINDEX")"
[ -n "$pkg_version" ] || err "linux-virt not found in APKINDEX for v$ALPINE_VERSION/$ALPINE_ARCH"

apk_name="linux-virt-$pkg_version.apk"
apk_url="$base/$apk_name"
echo "downloading $apk_url"
curl -fsSL --max-time 600 -o "$workdir/$apk_name" "$apk_url" \
  || err "failed to download $apk_name"

got="$(sha256sum "$workdir/$apk_name" | awk '{print $1}')"

# Verify the download against a sha256 from a trusted source. Some Alpine
# mirrors publish <apk>.sha256 sidecars, but the canonical mirror may not. In
# that case require the caller to pass ALPINE_APK_SHA256 explicitly.
if curl -fsSL --max-time 60 -o "$workdir/$apk_name.sha256" "$apk_url.sha256" 2>/dev/null; then
  want="$(awk '{print $1}' "$workdir/$apk_name.sha256")"
  [ "$want" = "$got" ] || err "sha256 mismatch for $apk_name (want $want, got $got)"
  echo "sha256 verified: $got"
elif [ -n "${ALPINE_APK_SHA256:-}" ]; then
  want="$ALPINE_APK_SHA256"
  [ "$want" = "$got" ] || err "sha256 mismatch for $apk_name (want $want, got $got)"
  echo "sha256 verified from ALPINE_APK_SHA256: $got"
else
  err "no published .sha256 for $apk_name; refusing to install an unverified kernel.
Downloaded sha256 was $got. Re-run with ALPINE_APK_SHA256=$got after verifying it from a trusted source, set the kernel manually, or use a mirror that publishes per-file digests."
fi

# An .apk is a gzip-compressed tar. The kernel lands in boot/vmlinuz-virt.
mkdir -p "$workdir/extract"
tar -xzf "$workdir/$apk_name" -C "$workdir/extract" 2>/dev/null || true
kernel_src="$(find "$workdir/extract/boot" -name 'vmlinuz-virt*' -type f 2>/dev/null | head -n1)"
[ -n "$kernel_src" ] || err "no vmlinuz-virt found inside $apk_name"

mkdir -p "$KERNEL_DIR"
install -m 0644 "$kernel_src" "$KERNEL_DIR/vmlinuz"
cat > "$KERNEL_DIR/KERNEL.json" <<JSON
{
  "source": "alpine",
  "alpine_version": "$ALPINE_VERSION",
  "arch": "$ALPINE_ARCH",
  "package": "$apk_name",
  "sha256": "$(sha256sum "$KERNEL_DIR/vmlinuz" | awk '{print $1}')"
}
JSON

echo "installed kernel: $KERNEL_DIR/vmlinuz (alpine $ALPINE_VERSION linux-virt $pkg_version)"

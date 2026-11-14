#!/usr/bin/env bash
# HEMB installer: picks the right build for this machine, checks it, installs it, starts setup.
#   curl -fsSL https://github.com/Bubbagum88/HEMB-Server/releases/latest/download/install.sh | sudo bash
# Re-running it updates HEMB in place (settings are kept).
set -euo pipefail

REPO="Bubbagum88/HEMB-Server"
VERSION="${HEMB_VERSION:-latest}"
DEST=/usr/local/bin/hemb

[ "$(id -u)" -eq 0 ] || { echo "Run as root: curl ... | sudo bash"; exit 1; }

case "$(uname -m)" in
  x86_64)
    # modern CPUs get the faster build; older ones (Core 2 era) the baseline that runs everywhere
    if grep -qw avx2 /proc/cpuinfo && grep -qw bmi2 /proc/cpuinfo && grep -qw fma /proc/cpuinfo; then
      target=linux-amd64-v3
    else
      target=linux-amd64
    fi ;;
  aarch64|arm64) target=linux-arm64 ;;
  armv7l|armv8l) target=linux-armv7 ;;
  *) echo "No HEMB build for $(uname -m) yet."; exit 1 ;;
esac

if [ "$VERSION" = latest ]; then
  base="https://github.com/$REPO/releases/latest/download"
else
  base="https://github.com/$REPO/releases/download/$VERSION"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
echo "== Downloading HEMB ($target)"
curl -fsSL -o "$tmp/hemb-$target" "$base/hemb-$target"
curl -fsSL -o "$tmp/SHA256SUMS" "$base/SHA256SUMS"
(cd "$tmp" && grep " hemb-$target\$" SHA256SUMS | sha256sum -c --quiet) || { echo "Checksum mismatch: download damaged or tampered with."; exit 1; }
install -m 755 "$tmp/hemb-$target" "$DEST"
echo "   installed $("$DEST" version) to $DEST"

if [ -f /etc/hemb/hemb.json ]; then
  echo "== Existing config kept: /etc/hemb/hemb.json"
  systemctl restart hemb 2>/dev/null || true
else
  "$DEST" setup </dev/tty || echo "Run sudo hemb setup when you're ready."
fi
echo "Next: hemb plan, sudo hemb apply, hemb check, hemb serve"

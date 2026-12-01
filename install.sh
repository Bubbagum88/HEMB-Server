#!/usr/bin/env bash
# HEMB installer: picks the right build for this machine, checks it, installs it, starts setup.
#   curl -fsSL https://github.com/Bubbagum88/HEMB-Server/releases/latest/download/install.sh | sudo bash
# Re-running it updates HEMB in place (settings are kept).
#
# Optional settings (put them after sudo: curl ... | sudo HEMB_VERSION=v0.1.0 bash):
#   HEMB_VERSION=v0.1.0      install that release instead of the newest one
#   HEMB_GITHUB_TOKEN=...    a GitHub token that can read the repository, needed while the repository is private
#   HEMB_BASE_URL=https://.. download hemb-<target> and SHA256SUMS from this folder instead (a mirror, or a test)
set -euo pipefail

REPO="Bubbagum88/HEMB-Server"
VERSION="${HEMB_VERSION:-latest}"
TOKEN="${HEMB_GITHUB_TOKEN:-}"
API="${HEMB_GITHUB_API:-https://api.github.com}"
DEST="${HEMB_DEST:-/usr/local/bin/hemb}"

[ "$(id -u)" -eq 0 ] || { echo "Run as root: curl ... | sudo bash"; exit 1; }

case "$(uname -s)" in
  Linux) ;;
  Darwin) echo "This installer is for Linux servers. On a Mac, download hemb-macos-arm64 from the Releases page."; exit 1 ;;
  *) echo "This installer is for Linux servers. On Windows, download hemb-windows-amd64.exe from the Releases page."; exit 1 ;;
esac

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

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# fetch <file name> <saved as>: one file of the release
if [ -n "${HEMB_BASE_URL:-}" ]; then
  fetch() { curl -fsSL -o "$2" "${HEMB_BASE_URL%/}/$1"; }
elif [ -n "$TOKEN" ]; then
  # a private repository's files are only reachable through the API, with a token
  if [ "$VERSION" = latest ]; then rel="$API/repos/$REPO/releases/latest"; else rel="$API/repos/$REPO/releases/tags/$VERSION"; fi
  curl -fsSL -H "Authorization: Bearer $TOKEN" -H "Accept: application/vnd.github+json" -o "$tmp/release.json" "$rel" \
    || { echo "Couldn't read release $VERSION of $REPO: check the token and the version."; exit 1; }
  fetch() {
    # each asset lists its API "url" before its "name"
    local url
    url="$(tr ',{}' '\n' < "$tmp/release.json" | awk -v want="$1" '
      /"url"[ ]*:/ && /\/releases\/assets\// { u = $0; sub(/^[^:]*:[ ]*"/, "", u); sub(/".*$/, "", u) }
      /"name"[ ]*:/ { n = $0; sub(/^[^:]*:[ ]*"/, "", n); sub(/".*$/, "", n); if (n == want && u != "") { print u; exit } }')"
    [ -n "$url" ] || { echo "Release $VERSION has no file named $1."; return 1; }
    curl -fsSL -H "Authorization: Bearer $TOKEN" -H "Accept: application/octet-stream" -o "$2" "$url"
  }
else
  if [ "$VERSION" = latest ]; then base="https://github.com/$REPO/releases/latest/download"
  else base="https://github.com/$REPO/releases/download/$VERSION"; fi
  fetch() {
    curl -fsSL -o "$2" "$base/$1" || {
      echo "Download failed. If the repository is private, run it with a token: ... | sudo HEMB_GITHUB_TOKEN=<token> bash"
      return 1
    }
  }
fi

echo "== Downloading HEMB ($target)"
fetch "hemb-$target" "$tmp/hemb-$target"
fetch SHA256SUMS "$tmp/SHA256SUMS"
(cd "$tmp" && grep " hemb-$target\$" SHA256SUMS | sha256sum -c --quiet) || { echo "Checksum mismatch: download damaged or tampered with."; exit 1; }
install -m 755 "$tmp/hemb-$target" "$DEST"
echo "   installed $("$DEST" version) to $DEST"

if [ -f /etc/hemb/hemb.json ]; then
  echo "== Existing config kept: /etc/hemb/hemb.json"
  systemctl restart hemb 2>/dev/null || true
elif [ -n "${HEMB_NO_SETUP:-}" ] || ! { : </dev/tty; } 2>/dev/null; then
  echo "Run sudo hemb setup when you're ready."
else
  "$DEST" setup </dev/tty || echo "Run sudo hemb setup when you're ready."
fi
echo "Next: sudo hemb service install (the web page, started at boot), then hemb link for its sign-in link"

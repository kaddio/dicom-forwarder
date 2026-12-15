#!/bin/sh
# Installs the latest Kaddio DICOM forwarder release (Linux and macOS).
# Usage: curl -fsSL https://raw.githubusercontent.com/kaddio/dicom-forwarder/main/install.sh | sh
set -eu

BASE_URL="${KADDIO_FORWARDER_BASE_URL:-https://github.com/kaddio/dicom-forwarder/releases/latest/download}"

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) echo "Unsupported operating system: $(uname -s)" >&2; exit 1 ;;
esac

case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "Unsupported CPU architecture: $(uname -m)" >&2; exit 1 ;;
esac

if [ -n "${KADDIO_INSTALL_DIR:-}" ]; then
  install_dir="$KADDIO_INSTALL_DIR"
elif [ "$(id -u)" -eq 0 ]; then
  install_dir=/usr/local/bin
else
  install_dir="$HOME/.local/bin"
fi

asset="kaddio-dicom-forwarder-${os}-${arch}"
work_dir="$(mktemp -d)"
trap 'rm -rf "$work_dir"' EXIT

echo "Downloading $asset ..."
curl -fsSL "$BASE_URL/$asset" -o "$work_dir/$asset"
curl -fsSL "$BASE_URL/SHA256SUMS" -o "$work_dir/SHA256SUMS"

expected="$(grep " $asset\$" "$work_dir/SHA256SUMS" | awk '{print $1}')"
if [ -z "$expected" ]; then
  echo "No checksum found for $asset" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$work_dir/$asset" | awk '{print $1}')"
else
  actual="$(shasum -a 256 "$work_dir/$asset" | awk '{print $1}')"
fi
if [ "$expected" != "$actual" ]; then
  echo "Checksum mismatch, aborting." >&2
  exit 1
fi

mkdir -p "$install_dir"
chmod +x "$work_dir/$asset"
mv "$work_dir/$asset" "$install_dir/kaddio-dicom-forwarder"

echo "Installed $install_dir/kaddio-dicom-forwarder"
case ":$PATH:" in
  *":$install_dir:"*) ;;
  *) echo "Note: $install_dir is not on your PATH." ;;
esac
if [ -n "${KADDIO_NO_START:-}" ]; then
  echo "Next: run kaddio-dicom-forwarder and open the web address it prints to finish the setup."
  exit 0
fi
rm -rf "$work_dir"
trap - EXIT
echo "Starting it and setting it to start when you log in."
if "$install_dir/kaddio-dicom-forwarder" install-autostart; then
  exit 0
fi
echo "Could not set up start at login, running it in this terminal instead. Press Ctrl-C to stop it."
exec "$install_dir/kaddio-dicom-forwarder"

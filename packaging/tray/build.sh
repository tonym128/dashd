#!/usr/bin/env bash
# Builds dashd-tray for every platform into dist/tray/. The macOS builds need
# cgo and so a Mac; with SKIP_DARWIN=1 the rest builds anywhere.
#
#   packaging/tray/build.sh 0.16.0
#
# The macOS app is ad-hoc signed unless all four of these are set; then it is
# signed with a Developer ID certificate, notarized by Apple and stapled:
#
#   MACOS_SIGN_IDENTITY     "Developer ID Application: …", in the keychain
#   MACOS_NOTARY_KEY_FILE   App Store Connect API key (.p8)
#   MACOS_NOTARY_KEY_ID     its key ID
#   MACOS_NOTARY_ISSUER_ID  its issuer ID
set -euo pipefail
version=${1:?usage: build.sh VERSION}
root=$(cd "$(dirname "$0")/../.." && pwd)
out="$root/dist/tray"
rm -rf "$out" && mkdir -p "$out"
cd "$root/tray"
ldflags="-s -w -X main.version=$version"

notarize=
case "${MACOS_SIGN_IDENTITY:+1}${MACOS_NOTARY_KEY_FILE:+1}${MACOS_NOTARY_KEY_ID:+1}${MACOS_NOTARY_ISSUER_ID:+1}" in
  "") ;;
  1111) notarize=1 ;;
  *) echo "build.sh: set all of MACOS_SIGN_IDENTITY and MACOS_NOTARY_{KEY_FILE,KEY_ID,ISSUER_ID}, or none" >&2; exit 1 ;;
esac

sign_mac() { # app workdir
  local app=$1 dir=$2
  if [ -z "$notarize" ]; then
    codesign --force --deep -s - "$app"
    return
  fi
  # Notarization requires the hardened runtime and a secure timestamp.
  codesign --force --options runtime --timestamp -s "$MACOS_SIGN_IDENTITY" "$app"
  codesign --verify --strict --verbose=2 "$app"
  local auth=(--key "$MACOS_NOTARY_KEY_FILE" --key-id "$MACOS_NOTARY_KEY_ID" --issuer "$MACOS_NOTARY_ISSUER_ID")
  ditto -c -k --keepParent "$app" "$dir/notarize.zip"
  xcrun notarytool submit "$dir/notarize.zip" "${auth[@]}" --wait --timeout 30m \
    --output-format json > "$dir/notarize.json" || true
  cat "$dir/notarize.json"; echo
  if [ "$(plutil -extract status raw -o - "$dir/notarize.json")" != Accepted ]; then
    echo "build.sh: Apple did not accept $app" >&2
    local id
    id=$(plutil -extract id raw -o - "$dir/notarize.json") &&
      xcrun notarytool log "$id" "${auth[@]}" >&2
    return 1
  fi
  # The stapled ticket lets the first launch pass offline.
  xcrun stapler staple "$app"
  spctl --assess --type execute --verbose=2 "$app"
}

build() { # goos goarch cgo [extra ldflags]
  local goos=$1 goarch=$2 cgo=$3 extra=${4:-}
  local dir="$out/work/${goos}_${goarch}"
  local bin=dashd-tray
  [ "$goos" = windows ] && bin=dashd-tray.exe
  mkdir -p "$dir"
  local cc=${CC:-}
  if [ "$goos" = darwin ] && [ "$goarch" = amd64 ]; then cc="clang -arch x86_64"; fi
  if [ "$goos" = darwin ] && [ "$goarch" = arm64 ]; then cc="clang -arch arm64"; fi
  CGO_ENABLED=$cgo GOOS=$goos GOARCH=$goarch CC="$cc" \
    go build -trimpath -ldflags "$ldflags $extra" -o "$dir/$bin" .
  local name="dashd-tray_${version}_${goos}_${goarch}"
  case $goos in
    darwin)
      # A menu bar app: LSUIElement keeps it out of the Dock.
      local app="$dir/dashd tray.app"
      mkdir -p "$app/Contents/MacOS"
      mv "$dir/$bin" "$app/Contents/MacOS/dashd-tray"
      cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleExecutable</key><string>dashd-tray</string>
  <key>CFBundleIdentifier</key><string>com.github.tonym128.dashd-tray</string>
  <key>CFBundleName</key><string>dashd tray</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>$version</string>
  <key>CFBundleVersion</key><string>$version</string>
  <key>LSMinimumSystemVersion</key><string>11.0</string>
  <key>LSUIElement</key><true/>
</dict>
</plist>
PLIST
      sign_mac "$app" "$dir"
      (cd "$dir" && ditto -c -k --keepParent "dashd tray.app" "$out/$name.zip")
      ;;
    windows)
      (cd "$dir" && zip -q "$out/$name.zip" "$bin")
      ;;
    *)
      tar -C "$dir" -czf "$out/$name.tar.gz" "$bin"
      ;;
  esac
}

for arch in amd64 arm64; do
  build linux "$arch" 0
  # -H windowsgui: no console window behind the tray icon.
  build windows "$arch" 0 "-H windowsgui"
  if [ "${SKIP_DARWIN:-}" != 1 ]; then build darwin "$arch" 1; fi
done
rm -rf "$out/work"
cd "$out"
if command -v sha256sum >/dev/null; then sha256sum dashd-tray_* > dashd-tray_checksums.txt
else shasum -a 256 dashd-tray_* > dashd-tray_checksums.txt; fi
ls -l "$out"

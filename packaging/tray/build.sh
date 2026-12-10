#!/usr/bin/env bash
# Builds dashd-tray for every platform into dist/tray/. The macOS builds need
# cgo and so a Mac; with SKIP_DARWIN=1 the rest builds anywhere.
#
#   packaging/tray/build.sh 0.16.0
set -euo pipefail
version=${1:?usage: build.sh VERSION}
root=$(cd "$(dirname "$0")/../.." && pwd)
out="$root/dist/tray"
rm -rf "$out" && mkdir -p "$out"
cd "$root/tray"
ldflags="-s -w -X main.version=$version"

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
      codesign --force --deep -s - "$app"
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

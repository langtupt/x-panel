#!/usr/bin/env bash
# Build a Linux release tarball: dist/xpanel-linux-<arch>.tar.gz
#   ./scripts/build-release.sh [amd64|arm64]
set -euo pipefail

ARCH="${1:-amd64}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/dist/xpanel-linux-$ARCH"
# Release tag shown in the panel and used by the updater (XPANEL_BUILD_VERSION=v1.2.6).
VERSION="${XPANEL_BUILD_VERSION:-$(git -C "$ROOT" describe --tags --exact-match 2>/dev/null || echo dev)}"

rm -rf "$OUT" && mkdir -p "$OUT/bin"

echo "==> Go binaries ($ARCH, $VERSION)"
cd "$ROOT" # relative -o: Git Bash may leave /d/... unconverted for go on Windows
for cmd in xpanel-api xpanel-agent; do
  app="${cmd#xpanel-}"
  GOOS=linux GOARCH="$ARCH" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X xpanel/pkg/version.Version=$VERSION" \
    -o "dist/xpanel-linux-$ARCH/bin/$cmd" "./apps/$app/cmd/$cmd"
done

echo "==> Web UI"
cd "$ROOT/apps/web"
npm ci --silent
npm run build
cp -r out "$OUT/web"

echo "==> Installer"
cp "$ROOT/LICENSE" "$OUT/LICENSE"
cp -r "$ROOT/deploy" "$OUT/deploy"
rm -f "$OUT/deploy/docker-compose.dev.yml"
install -m 0755 "$ROOT/installer/install.sh" "$ROOT/installer/enable-quota.sh" "$ROOT/installer/tuning.sh" "$ROOT/uninstall.sh" "$OUT/"

# Never pack a release without its programs or web UI.
for f in bin/xpanel-api bin/xpanel-agent web/index.html install.sh tuning.sh; do
  [ -s "$OUT/$f" ] || { echo "Missing from the release: $f" >&2; exit 1; }
done

tar -C "$ROOT/dist" -czf "$OUT.tar.gz" "xpanel-linux-$ARCH"
(cd "$ROOT/dist" && sha256sum "xpanel-linux-$ARCH.tar.gz" >"xpanel-linux-$ARCH.tar.gz.sha256")
echo "==> $OUT.tar.gz"

#!/usr/bin/env sh
# Instalador multi-SO de memwallet con verificación SHA-256 obligatoria.
# Uso remoto:
#   MEMWALLET_REPO=rslcia11/memwallet curl -sSL https://raw.githubusercontent.com/$MEMWALLET_REPO/main/scripts/install.sh | sh
# Uso local (offline/testing):
#   sh scripts/install.sh --local-archive ./dist/memwallet.tar.gz --checksums ./dist/checksums.txt --install-dir ./tmp/bin
set -eu

REPO="${MEMWALLET_REPO:-rslcia11/memwallet}"
VERSION="${MEMWALLET_VERSION:-latest}"
INSTALL_DIR="${MEMWALLET_INSTALL_DIR:-$HOME/.local/bin}"
LOCAL_ARCHIVE=""
CHECKSUMS_FILE=""

while [ $# -gt 0 ]; do
  case "$1" in
    --repo) REPO="$2"; shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    --install-dir) INSTALL_DIR="$2"; shift 2 ;;
    --local-archive) LOCAL_ARCHIVE="$2"; shift 2 ;;
    --checksums) CHECKSUMS_FILE="$2"; shift 2 ;;
    -h|--help)
      echo "uso: install.sh [--repo owner/repo] [--version vX.Y.Z|latest] [--install-dir DIR] [--local-archive FILE --checksums FILE]"
      exit 0
      ;;
    *) echo "memwallet install: argumento desconocido: $1" >&2; exit 1 ;;
  esac
done

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    echo "memwallet install: se requiere sha256sum o shasum" >&2
    exit 1
  fi
}

TMPDIR="$(mktemp -d)"
trap 'rm -rf "$TMPDIR"' EXIT

if [ -n "$LOCAL_ARCHIVE" ]; then
  if [ -z "$CHECKSUMS_FILE" ]; then
    echo "memwallet install: --checksums es obligatorio con --local-archive" >&2
    exit 1
  fi
  ARCHIVE="$LOCAL_ARCHIVE"
  ARCHIVE_NAME="$(basename "$ARCHIVE")"
  CHECKSUMS="$CHECKSUMS_FILE"
else
  OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
  ARCH="$(uname -m)"
  case "$ARCH" in
    x86_64|amd64) ARCH="amd64" ;;
    arm64|aarch64) ARCH="arm64" ;;
    *) echo "memwallet install: arquitectura no soportada: $ARCH" >&2; exit 1 ;;
  esac
  if [ "$VERSION" = "latest" ]; then
    VERSION="$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)"
  fi
  CLEAN_VER="${VERSION#v}"
  ARCHIVE_NAME="memwallet_${CLEAN_VER}_${OS}_${ARCH}.tar.gz"
  BASE_URL="https://github.com/$REPO/releases/download/$VERSION"
  ARCHIVE="$TMPDIR/$ARCHIVE_NAME"
  CHECKSUMS="$TMPDIR/checksums.txt"
  curl -fsSL "$BASE_URL/$ARCHIVE_NAME" -o "$ARCHIVE"
  curl -fsSL "$BASE_URL/checksums.txt" -o "$CHECKSUMS"
fi

EXPECTED="$(awk -v f="$ARCHIVE_NAME" '{name=$2; sub(/^\*/, "", name); if (name==f) print $1}' "$CHECKSUMS" | head -n 1)"
if [ -z "$EXPECTED" ]; then
  echo "memwallet install: checksum no encontrado para $ARCHIVE_NAME en $CHECKSUMS" >&2
  exit 1
fi
ACTUAL="$(sha256_file "$ARCHIVE")"
if [ "$EXPECTED" != "$ACTUAL" ]; then
  echo "memwallet install: checksum SHA-256 inválido para $ARCHIVE_NAME (esperado=$EXPECTED actual=$ACTUAL)" >&2
  exit 1
fi

mkdir -p "$TMPDIR/extract" "$INSTALL_DIR"
tar -xzf "$ARCHIVE" -C "$TMPDIR/extract"
if [ ! -f "$TMPDIR/extract/memwallet" ]; then
  echo "memwallet install: binario memwallet no encontrado dentro de $ARCHIVE_NAME" >&2
  exit 1
fi
install -m 0755 "$TMPDIR/extract/memwallet" "$INSTALL_DIR/memwallet"
echo "memwallet instalado en $INSTALL_DIR/memwallet (SHA-256 verificado)"

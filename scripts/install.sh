#!/bin/sh
# Installs Vishwakarma for the current user, along with Terraform if there is none.
# Running it again updates to the latest version.
#
#   curl -fsSL https://github.com/prashlkam/Vishwakarma/releases/latest/download/install.sh | sh
#
# From a checkout, this builds the program instead of downloading it:
#
#   scripts/install.sh --from-source
#
# Settings, as environment variables:
#   VISHWAKARMA_VERSION         a version such as 0.1.0 (default: the latest)
#   VISHWAKARMA_BIN_DIR         where the program goes (default: ~/.local/bin)
#   VISHWAKARMA_NO_MODIFY_PATH  set to 1 to leave the shell's startup files alone
#   VISHWAKARMA_DOWNLOAD_URL    another place to download from, such as a mirror
set -eu

say() { printf '%s\n' "$*"; }
fail() { printf 'install: %s\n' "$*" >&2; exit 1; }
has() { command -v "$1" >/dev/null 2>&1; }

fetch() {
  if has curl; then curl -fsSL --retry 3 -o "$2" "$1"
  elif has wget; then wget -qO "$2" "$1"
  else fail "curl or wget is needed"
  fi
}

checksum() {
  if has sha256sum; then sha256sum "$1"
  elif has shasum; then shasum -a 256 "$1"
  else fail "sha256sum or shasum is needed to check the download"
  fi | cut -d ' ' -f 1
}

download() {
  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail "this script supports Linux and macOS. On Windows, use install.ps1" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) fail "there is no build for $(uname -m)" ;;
  esac
  # A shell running under Rosetta reports an Intel processor.
  if [ "$os" = darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then arch=arm64; fi

  releases=https://github.com/prashlkam/Vishwakarma/releases
  if [ -n "${VISHWAKARMA_DOWNLOAD_URL:-}" ]; then url="${VISHWAKARMA_DOWNLOAD_URL%/}"
  elif [ -n "${VISHWAKARMA_VERSION:-}" ]; then url="$releases/download/v${VISHWAKARMA_VERSION#v}"
  else url="$releases/latest/download"
  fi

  name="vishwakarma_${os}_${arch}"
  say "Downloading $name"
  fetch "$url/$name" "$tmp/vishwakarma" || fail "could not download $url/$name"
  fetch "$url/checksums.txt" "$tmp/checksums.txt" || fail "could not download $url/checksums.txt"
  want="$(awk -v name="$name" '$2 == name || $2 == "*" name { print $1 }' "$tmp/checksums.txt")"
  [ -n "$want" ] || fail "checksums.txt does not list $name"
  [ "$(checksum "$tmp/vishwakarma")" = "$want" ] || fail "the download is damaged: its checksum is wrong"
}

build() {
  root="$(cd "$(dirname "$0")/.." 2>/dev/null && pwd)" || root=
  [ -f "$root/cmd/vishwakarma/main.go" ] || fail "--from-source only works in a checkout, as scripts/install.sh"
  has go || fail "building needs Go: https://go.dev/dl"
  has npm || fail "building needs Node: https://nodejs.org"
  say "Building the canvas"
  (cd "$root/web" && npm ci --ignore-scripts --no-audit --no-fund --loglevel=error && npm run build >"$tmp/log" 2>&1) || {
    [ ! -f "$tmp/log" ] || cat "$tmp/log" >&2
    fail "the canvas could not be built"
  }
  say "Building the program"
  version="$(git -C "$root" describe --tags --always --dirty 2>/dev/null || echo dev)"
  (cd "$root" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${version#v}" -o "$tmp/vishwakarma" ./cmd/vishwakarma) ||
    fail "the program could not be built"
}

# Makes new terminals find the program.
add_to_path() {
  case ":$PATH:" in *":$bin:"*) return ;; esac
  # shellcheck disable=SC2016 # $PATH is for the startup file to expand
  line="export PATH=\"$bin:\$PATH\""
  case "$(basename "${SHELL:-sh}")" in
    zsh) rc="${ZDOTDIR:-$HOME}/.zshrc" ;;
    bash) if [ "$(uname -s)" = Darwin ]; then rc="$HOME/.bash_profile"; else rc="$HOME/.bashrc"; fi ;;
    fish)
      rc="${XDG_CONFIG_HOME:-$HOME/.config}/fish/conf.d/vishwakarma.fish"
      line="set -gx PATH \"$bin\" \$PATH"
      ;;
    *) rc="$HOME/.profile" ;;
  esac
  if [ "${VISHWAKARMA_NO_MODIFY_PATH:-}" = 1 ]; then
    say "$bin is not on your PATH. To add it, put this in $rc:"
    say "  $line"
    return
  fi
  if ! grep -qsF "$line" "$rc"; then
    mkdir -p "$(dirname "$rc")"
    printf '\n# Added by the Vishwakarma installer\n%s\n' "$line" >>"$rc"
    say "Added $bin to your PATH in $rc"
  fi
  new_terminal=1
}

main() {
  source=
  for arg in "$@"; do
    case "$arg" in
      --from-source) source=1 ;;
      *) fail "unknown option $arg" ;;
    esac
  done
  bin="${VISHWAKARMA_BIN_DIR:-$HOME/.local/bin}"
  mkdir -p "$bin"
  bin="$(cd "$bin" && pwd)"
  new_terminal=
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 1' HUP INT TERM

  if [ -n "$source" ]; then build; else download; fi

  # Moved into place in one step, so that a running copy is not disturbed.
  cp "$tmp/vishwakarma" "$bin/.vishwakarma.new"
  chmod 755 "$bin/.vishwakarma.new"
  mv -f "$bin/.vishwakarma.new" "$bin/vishwakarma"
  say "Installed $("$bin/vishwakarma" version) in $bin"

  "$bin/vishwakarma" setup || say "Terraform could not be set up now. Vishwakarma will try again when you start it."
  add_to_path

  other="$(command -v vishwakarma || true)"
  if [ -n "$other" ] && [ "$other" != "$bin/vishwakarma" ]; then
    say "Note: $other comes first on your PATH and will run instead of this one."
  fi
  say ""
  if [ -n "$new_terminal" ]; then say "Done. Open a new terminal, go to the folder for your Terraform files, and run:"
  else say "Done. Go to the folder for your Terraform files, and run:"
  fi
  say ""
  say "  vishwakarma"
}

# Last, so that a download cut short runs nothing.
main "$@"

#!/usr/bin/env bash
# Installs the cask of a snapshot release with Homebrew, from a local tap and
# with the archives served from this machine, and runs the program.
#
# Usage: test/homebrew.sh <directory with the archives and the cask>
#
# It changes the Homebrew installation, so it is meant for CI.
set -euo pipefail

dist=$(cd "$1" && pwd)
port=18080
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_FROM_API=1 HOMEBREW_DEVELOPER=1

if ! command -v brew >/dev/null; then
  eval "$(/home/linuxbrew/.linuxbrew/bin/brew shellenv)"
fi

python3 -m http.server "$port" --bind 127.0.0.1 --directory "$dist" >/dev/null 2>&1 &
server=$!
trap 'kill "$server"' EXIT

brew tap-new --no-git opsctx/local
casks=$(brew --repository opsctx/local)/Casks
mkdir -p "$casks"
sed -E "s#https://github.com/hellosyed/opsctx/releases/download/[^/]+/#http://127.0.0.1:$port/#" \
  "$(find "$dist" -name opsctx.rb)" > "$casks/opsctx.rb"
grep "127.0.0.1:$port" "$casks/opsctx.rb"

brew install --cask opsctx/local/opsctx
installed=$(command -v opsctx)
echo "installed as $installed"
[[ $installed == "$(brew --prefix)"/bin/opsctx ]]
opsctx version
opsctx guide | head -1

brew uninstall --cask opsctx/local/opsctx
[[ ! -e $installed ]]

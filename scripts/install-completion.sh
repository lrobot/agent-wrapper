#!/usr/bin/env bash
# Regenerate the shell completion scripts that cld and cdx ship.
#
# The scripts are thin wrappers around `<launcher> --list`, so they must be
# re-emitted whenever the CLI surface changes; a stale file keeps calling a
# subcommand that no longer exists and completion silently degrades to nothing.
#
# Usage: ./scripts/install-completion.sh
set -euo pipefail

BIN_DIR="${BIN_DIR:-$HOME/.local/bin}"
ZSH_DIR="${ZSH_COMPLETION_DIR:-/usr/local/share/zsh/site-functions}"
BASH_DIR="${BASH_COMPLETION_DIR:-$HOME/.local/share/bash-completion/completions}"

# Each launcher regenerates its own pair of files. A launcher that is not
# installed is skipped rather than failing the whole install.
write_one() {
  local bin="$1" dir="$2" file="$3" shell="$4"
  if [ ! -x "$bin" ]; then
    echo "skip $shell: $bin not found" >&2
    return 0
  fi
  if [ ! -d "$dir" ]; then
    mkdir -p "$dir" 2>/dev/null || { echo "skip $shell: cannot create $dir" >&2; return 0; }
  fi
  if ! "$bin" completion "$shell" >"$file.tmp" 2>/dev/null; then
    echo "skip $shell: $bin completion $shell failed" >&2
    rm -f "$file.tmp"
    return 0
  fi
  mv "$file.tmp" "$file"
  echo "wrote $file"
}

for name in cld cdx; do
  bin="$BIN_DIR/$name"
  write_one "$bin" "$BASH_DIR" "$BASH_DIR/$name" bash
  # /usr/local is not writable for normal users; fall back to a per-user function
  # directory so completion still loads without sudo.
  if ! write_one "$bin" "$ZSH_DIR" "$ZSH_DIR/_$name" zsh 2>/dev/null; then
    write_one "$bin" "$HOME/.zsh/completions" "$HOME/.zsh/completions/_$name" zsh
  fi
done

if command -v pwsh >/dev/null 2>&1; then
  echo "pwsh: add this to \$PROFILE (the launchers do not edit it automatically):" >&2
  echo '  cld completion pwsh | Out-String | Invoke-Expression' >&2
  echo '  cdx completion pwsh | Out-String | Invoke-Expression' >&2
fi

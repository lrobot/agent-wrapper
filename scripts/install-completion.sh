#!/usr/bin/env bash
# Regenerate the shell completion scripts that cld ships.
#
# The scripts are thin wrappers around `cld --list`, so they must be re-emitted
# whenever the CLI surface changes; a stale file keeps calling a subcommand that
# no longer exists and completion silently degrades to nothing.
#
# Usage: ./scripts/install-completion.sh
set -euo pipefail

BIN="${CLD_BIN:-$HOME/.local/bin/cld}"
ZSH_DIR="${ZSH_COMPLETION_DIR:-/usr/local/share/zsh/site-functions}"
BASH_DIR="${BASH_COMPLETION_DIR:-$HOME/.local/share/bash-completion/completions}"

if [ ! -x "$BIN" ]; then
  echo "cld binary not found at $BIN (set CLD_BIN to override)" >&2
  exit 1
fi

write_one() {
  local dir="$1" file="$2" shell="$3"
  if [ ! -d "$dir" ]; then
    mkdir -p "$dir" 2>/dev/null || { echo "skip $shell: cannot create $dir" >&2; return 0; }
  fi
  if ! "$BIN" completion "$shell" >"$file.tmp" 2>/dev/null; then
    echo "skip $shell: $BIN completion $shell failed" >&2
    rm -f "$file.tmp"
    return 0
  fi
  mv "$file.tmp" "$file"
  echo "wrote $file"
}

write_one "$BASH_DIR" "$BASH_DIR/cld" bash
# /usr/local is not writable for normal users; fall back to a per-user function
# directory so completion still loads without sudo.
if ! write_one "$ZSH_DIR" "$ZSH_DIR/_cld" zsh 2>/dev/null; then
  write_one "$HOME/.zsh/completions" "$HOME/.zsh/completions/_cld" zsh
fi

if command -v pwsh >/dev/null 2>&1; then
  echo "pwsh: add this to \$PROFILE (cld does not edit it automatically):" >&2
  echo '  cld completion pwsh | Out-String | Invoke-Expression' >&2
fi

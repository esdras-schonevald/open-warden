#!/bin/sh
PATH="/usr/libexec/warden:$PATH"
export PATH
if [ -z "${OPENCODE_DB:-}" ]; then
  OPENCODE_DB="${XDG_DATA_HOME:-$HOME/.local/share}/warden/engine/opencode.db"
  export OPENCODE_DB
  mkdir -p "$(dirname "$OPENCODE_DB")" 2>/dev/null || true
fi
exec /usr/libexec/warden/open-warden "$@"

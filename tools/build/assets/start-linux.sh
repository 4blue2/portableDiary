#!/bin/sh
# Starts portableDiary on Linux:   sh start-linux.sh
#
# It runs a private temporary copy of the program. Many systems do not allow
# programs to run from a USB stick, and a copy keeps working, and can lock the
# diary properly, if the stick is pulled out.
here=$(cd "$(dirname "$0")" && pwd -P) || exit 1
case "$(uname -m)" in
  x86_64 | amd64) arch=x64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "portableDiary has no build for this processor: $(uname -m)" >&2; exit 1 ;;
esac
bin="$here/bin/portableDiary-linux-$arch"
for dir in "${XDG_RUNTIME_DIR:-}" /dev/shm "${TMPDIR:-/tmp}" "$HOME"; do
  [ -n "$dir" ] && [ -d "$dir" ] && [ -w "$dir" ] || continue
  tmp=$(mktemp -d "$dir/portableDiary-run.XXXXXX" 2>/dev/null) || continue
  if cp "$bin" "$tmp/portableDiary" && chmod 700 "$tmp/portableDiary" && "$tmp/portableDiary" --version >/dev/null 2>&1; then
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 130' INT TERM HUP
    "$tmp/portableDiary" --home "$here" --data "$here/diary" "$@"
    code=$?
    if [ $code = 75 ]; then # it was updated, so start the new version
      rm -rf "$tmp"
      PORTABLEDIARY_UPDATED=1 exec sh "$here/start-linux.sh" "$@"
    fi
    exit $code
  fi
  rm -rf "$tmp"
done
exec "$bin" --home "$here" --data "$here/diary" "$@"

#!/bin/sh
# Runs inside the box: check.sh code, check.sh e2e, or check.sh for both.
# Everything runs even if something fails, and the failures are listed at the end.
logs=$(mktemp -d)

format() { out=$(gofmt -l cmd internal tools web) && [ -z "$out" ] || { echo "gofmt: $out"; return 1; }; }
vet() { for os in windows linux darwin; do GOOS=$os go vet ./... || return 1; done; }
unit() { go test ./...; }
editor() { node --test web/test/editor.test.mjs; }
e2e() { go build -o /tmp/pd ./cmd/portablediary && node web/test/e2e.mjs /tmp/pd /usr/bin/chromium; }

# together runs the given checks at the same time and prints each when all are done.
together() {
  for c in "$@"; do ( "$c" > "$logs/$c" 2>&1 || touch "$logs/$c.failed" ) & done
  wait
  for c in "$@"; do echo "=== $c"; cat "$logs/$c"; done
}

case ${1:-all} in
  code) together format vet unit editor ;;
  e2e) together e2e ;;
  all) together format vet unit editor; together e2e ;; # apart, because the browser tests watch the clock
  *) echo "check.sh [code|e2e]" >&2; exit 2 ;;
esac

failed=
for f in "$logs"/*.failed; do [ -e "$f" ] && failed="$failed $(basename "$f" .failed)"; done
[ -z "$failed" ] || { echo "=== FAILED:$failed"; exit 1; }
echo "=== everything passed"

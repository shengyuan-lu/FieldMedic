#!/usr/bin/env bash
# Live check on the droplet: fill the disk and expect FieldMedic to repair it.
# Costs one or two model calls. Run before a demo: make e2e
set -euo pipefail
fm="$(dirname "$0")/fieldmedic"

# Prints the events after the most recent disk injection.
since_inject() {
  "$fm" events -n 30 | awk '/injected disk failure/ { out = ""; next } { out = out $0 "\n" } END { printf "%s", out }'
}

"$fm" recover disk >/dev/null
"$fm" inject disk >/dev/null
for _ in $(seq 30); do
  sleep 1
  out=$(since_inject)
  if grep -q ' verify ' <<<"$out"; then
    echo "$out"
    echo "e2e ok"
    exit 0
  fi
  if grep -q ' escalate ' <<<"$out"; then
    echo "$out"
    "$fm" recover disk >/dev/null
    echo "e2e failed: FieldMedic escalated"
    exit 1
  fi
done
echo "$out"
"$fm" recover disk >/dev/null
echo "e2e failed: no repair within 30s"
exit 1

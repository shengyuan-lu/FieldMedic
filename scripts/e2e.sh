#!/usr/bin/env bash
# Live check on the droplet: inject a fault and expect FieldMedic to repair it.
# Costs one or two model calls. Run before a demo: make e2e [FAULT=cpu|memory|disk]
set -euo pipefail
fault=${1:-disk}
fm="$(dirname "$0")/fieldmedic"

# Prints the events after the most recent injection of this fault.
since_inject() {
  "$fm" events -n 40 | awk -v m="Injected $fault fault" 'index($0, m) { out = ""; next } { out = out $0 "\n" } END { printf "%s", out }'
}

# The repair needs the model; check it first (no quota spent) rather than wait 120s to find out.
"$fm" healthcheck -model || { echo "e2e $fault failed: the model API is unavailable"; exit 1; }
"$fm" recover "$fault" >/dev/null
"$fm" inject "$fault" >/dev/null
for _ in $(seq 120); do
  sleep 1
  out=$(since_inject)
  if grep -q ' Verify ' <<<"$out"; then
    echo "$out"
    echo "e2e $fault ok"
    exit 0
  fi
  if grep -q ' Escalate ' <<<"$out"; then
    echo "$out"
    "$fm" recover "$fault" >/dev/null
    echo "e2e $fault failed: FieldMedic escalated"
    exit 1
  fi
done
echo "$out"
"$fm" recover "$fault" >/dev/null
echo "e2e $fault failed: no repair within 120s"
exit 1

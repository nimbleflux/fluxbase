#!/usr/bin/env bash
#
# Fails when a govulncheck text report contains reachable vulnerabilities that are
# not waived.
#
# Waivers are matched by EXACT vulnerability ID: the waiver file lists one
# `GO-YYYY-NNNN` per line; blank lines and '#' comments are ignored.
#
# Do not filter with `grep -v -f <waiver-file>`: that treats every line of the file
# as a substring to exclude, so a bare '#' comment silently excludes every
# "Vulnerability #N" line and the gate can never fail.
#
# Usage: govulncheck-gate.sh <govulncheck-output-file> [waiver-file]
# Exit:  0 no unwaived findings
#        1 unwaived findings (their IDs are printed)
#        2 usage error
set -euo pipefail

report="${1:-}"
waivers="${2:-.govulncheck-waivers}"

if [ -z "$report" ] || [ ! -f "$report" ]; then
    echo "usage: $0 <govulncheck-output-file> [waiver-file]" >&2
    exit 2
fi
[ -f "$waivers" ] || waivers=/dev/null

# IDs of reachable findings, e.g. "Vulnerability #12: GO-2026-7052".
found="$(grep -oE 'Vulnerability #[0-9]+: *GO-[0-9]{4}-[0-9]+' "$report" \
    | grep -oE 'GO-[0-9]{4}-[0-9]+' | awk '!seen[$0]++' || true)"
waived="$(grep -oE '^[[:space:]]*GO-[0-9]{4}-[0-9]+[[:space:]]*(#.*)?$' "$waivers" \
    | grep -oE 'GO-[0-9]{4}-[0-9]+' || true)"

unwaived="$(comm -23 \
    <(printf '%s\n' "$found" | sort -u) \
    <(printf '%s\n' "$waived" | sort -u) | grep -E '^GO-' || true)"

if [ -n "$unwaived" ]; then
    echo "::error::Reachable vulnerabilities without a waiver were found:"
    printf '%s\n' "$unwaived" | sed 's/^/  /'
    exit 1
fi

exit 0

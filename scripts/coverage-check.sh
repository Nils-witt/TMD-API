#!/usr/bin/env bash
# Fails when the total statement coverage of a Go cover profile is below a
# minimum. Usage: coverage-check.sh <coverage.out> <minimum percent>
set -euo pipefail

profile=${1:?usage: coverage-check.sh <coverage.out> <minimum percent>}
min=${2:?usage: coverage-check.sh <coverage.out> <minimum percent>}

total=$(go tool cover -func="$profile" | awk '/^total:/ { sub("%", "", $NF); print $NF }')
echo "total coverage ${total}% (minimum ${min}%)"
if ! awk -v t="$total" -v m="$min" 'BEGIN { exit !(t + 0 >= m + 0) }'; then
	echo "coverage ${total}% is below the minimum ${min}%" >&2
	exit 1
fi

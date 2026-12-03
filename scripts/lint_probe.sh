#!/bin/sh
# Fail unless every linter enabled for new defect classes reports its probe.
# Usage: lint_probe.sh <path-to-golangci-lint>; run from the repository root.
# Exits 0 only when golangci-lint exits exactly 1 (findings) on scripts/lintprobe
# and all five names appear; any other status (3 = config error, 127 = missing
# binary) or absent name exits 1.
set -eu
[ "$#" -eq 1 ] || { echo "usage: lint_probe.sh <path-to-golangci-lint> (run from the repository root)" >&2; exit 2; }
bin=$1
status=0
out=$(cd scripts/lintprobe && "$bin" run --config ../../.golangci.yml --uniq-by-line=false \
	--max-issues-per-linter 0 --max-same-issues 0 ./... 2>&1) || status=$?
if [ "$status" -ne 1 ]; then
	echo "lint_probe: golangci-lint exited $status on the probe module, want 1" >&2
	exit 1
fi
missing=0
for name in nilerr forcetypeassert containedctx noctx errchkjson; do
	case "$out" in
	*"($name)"*) ;;
	*) echo "lint_probe: missing ($name)" >&2; missing=1 ;;
	esac
done
# Show what the linter did report, so a disabled linter and a typecheck failure read apart.
if [ "$missing" -eq 0 ]; then
	echo "lint_probe: nilerr, forcetypeassert, containedctx, noctx and errchkjson each report their probe"
else
	printf '%s\n' "$out" >&2
fi
exit "$missing"

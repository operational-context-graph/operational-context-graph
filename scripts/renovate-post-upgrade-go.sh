#!/usr/bin/env bash
# Post-upgrade hook for Renovate Go dependency updates.
# Syncs the Go workspace first, then tidies all modules in dependency order.
set -euo pipefail

MODULES=$(find . -name go.mod -not -path '*/vendor/*' -exec dirname {} \; | sort)

go work init 2>/dev/null || true
# shellcheck disable=SC2086
go work use $MODULES
go work sync

make tidy-all

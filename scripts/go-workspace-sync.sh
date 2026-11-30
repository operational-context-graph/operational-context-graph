#!/usr/bin/env bash
# Run go work sync across all Go modules discovered from go.mod files.
# Used by Renovate postUpgradeTasks to keep the workspace in sync after
# dependency updates.
set -euo pipefail

MODULES=$(find . -name go.mod -not -path '*/vendor/*' -exec dirname {} \; | sort)

go work init 2>/dev/null || true
# shellcheck disable=SC2086
go work use $MODULES
go work sync

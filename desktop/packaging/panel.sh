#!/usr/bin/env bash
# Puts the local panel where the app embeds it, desktop/panel. The panel is plain files in the
# repository today, so there is nothing to build: when it is built from web/, its target runs here,
# and here only.
set -euo pipefail

[ -s desktop/panel/index.html ] || { echo "panel: desktop/panel has no page" >&2; exit 1; }

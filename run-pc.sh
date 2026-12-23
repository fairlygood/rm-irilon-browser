#!/bin/bash
# Run the app in the PC harness (appload-run) with its Go backend.
#   ./run-pc.sh [appload-run arguments]   e.g. ./run-pc.sh --size pro --screenshot shot.png
#
# Uses the locally built appload-run + Qt tree if present (~/renix-install, ~/qt6root);
# on a shared bot desktop it also picks up that display's env file when it exists.
set -e
cd "$(dirname "$0")"

BD_ENV="${BOT_DESKTOP_ENV:-$HOME/.hermes/profiles/remarkable-developer/bot-desktop/env}"
if [ -f "$BD_ENV" ]; then
    set -a; . "$BD_ENV"; set +a
fi

Q="${QT6_ROOT:-$HOME/qt6root}/usr/lib/x86_64-linux-gnu"
if [ -d "$Q" ]; then
    export LD_LIBRARY_PATH="$Q${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
    export QT_PLUGIN_PATH="$Q/qt6/plugins"
    export QML_IMPORT_PATH="$Q/qt6/qml"
    export QT_QUICK_BACKEND="${QT_QUICK_BACKEND:-software}"
fi

APPLOAD_RUN="${APPLOAD_RUN:-$HOME/renix-install/bin/appload-run}"
exec "$APPLOAD_RUN" "$@" "${APP_DIR:-$(pwd)/dist-pc/irilon}"

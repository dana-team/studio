#!/bin/sh
# Links the pre-installed template dependencies into the app, then runs the agent.
set -eu
APP="${PROJECT_DIR:-/workspace/app}"
mkdir -p "$APP"
if [ ! -e "$APP/node_modules" ]; then
  ln -s /opt/template/node_modules "$APP/node_modules"
fi
exec node /opt/agent/dist/main.js

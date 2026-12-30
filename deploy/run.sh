#!/bin/sh
# Started by launchd: load the tokens and run the bridge (hooks 127.0.0.1:8790, device 127.0.0.1:8791).
set -a; . "$HOME/.claude-edge/.env"; set +a
exec "$HOME/.claude-edge/claude-edge"

# claude-edge

Answer Claude Code from a Garmin Edge bike computer (tap) or your phone (voice), so a ride doesn't
stall your agents.

    Claude Code --hook--> bridge <--HTTPS tunnel-- phone <--Bluetooth-- Edge
    (any machine)                <--HTTPS tunnel-- voice shortcut

- **Permission**: Sim / Não / Espera (yes / no / wait).
- **Question with options**: one button per option.
- **Claude stopped**: Continua / Espera. By voice, what you say becomes the next instruction.
- **Espera** hands the decision back to the terminal.

The bridge only holds requests while it is armed: while the Edge app is open (plus 45 s), or after
`/v1/arm`. Unarmed or down, Claude Code works as usual. With no answer within 4 min (`EDGE_HOLD`; keep it
below the hook `timeout`), the decision goes back to the terminal.

The UI and the voice words are in Portuguese for now (see `bridge/bridge.go` and `edge/`).

## Status

- Tested: the bridge (`cd bridge && go test -race ./...`); the hooks with a real Claude Code (yes, no,
  wait, question, stop, answering in the terminal, bridge down); the app in the Edge 1050 simulator and on
  a real Edge 1060, over a phone and Tailscale Funnel; hooks from a second machine.
- Not tested: the voice shortcut; the other Edge models in `manifest.xml` (they compile, but the layout
  was only seen at 480x800).
- Claude may refuse an instruction that arrives through Stop, since it cannot confirm it came from you.
- There is a reported Edge 1040 bug where GPS stops recording with a Connect IQ app open. Do a short
  ride and check the track before relying on it.

## 1. Bridge

Go, standard library only. Run it on a machine that stays on.

    printf 'EDGE_TOKEN=%s\nHOOK_TOKEN=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -hex 32)" > .env
    chmod 600 .env
    set -a; . ./.env; set +a
    cd bridge && go run .

It listens on two ports, both on 127.0.0.1:

- **8790**: hooks from this machine, no token. Never expose it.
- **8791**: the Edge and the phone (`EDGE_TOKEN`), and hooks from other machines (`/hook`, `HOOK_TOKEN`).
  Put only this one behind the tunnel:

      tailscale funnel --bg 8791

Anyone with `EDGE_TOKEN` can approve commands on your machines. `HOOK_TOKEN` can only post requests and
read the answers to those; it cannot see or answer yours. Leave `HOOK_TOKEN` unset if every session runs
on the bridge's machine.

To keep it running on macOS, copy `deploy/run.sh` and `.env` to `~/.claude-edge/`, the built binary to
`~/.claude-edge/claude-edge`, and load `deploy/local.claude-edge.plist` (fix the paths) with
`launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.claude-edge.plist`. A LaunchAgent needs a
logged-in user; on a headless Mac use a LaunchDaemon with `UserName`.

## 2. Hooks

Merge one file into `~/.claude/settings.json` without deleting the hooks you already have, then check
with `/hooks`. In a new project, hooks only run after you accept the trust dialog.

- **Same machine as the bridge**: `hooks.json`.
- **Other machines**: `hooks.remote.json`, with `YOUR-TUNNEL` replaced. Store the token outside the
  settings file:

      mkdir -p ~/.claude-edge && umask 077 && printf 'Authorization: Bearer %s\n' "$HOOK_TOKEN" > ~/.claude-edge/hook-header

  The Edge then shows the machine next to the project (`laptop/factory · Bash`).

The hooks are `curl ... || true`, not `type: "http"`: with the bridge down, an HTTP hook shows
"hook failed" on every tool call and every turn end; curl fails silently and the prompt goes to the
terminal.

Answering in the terminal does not cancel the hook. `PostToolUse` and `Stop` tell the bridge the request
is resolved, so no ghost request stays on the Edge.

Hooks send commands, file paths and question text to your bridge. Check your employer's policy before
installing them on a work machine.

## 3. Edge app

Touch Edges with Connect IQ 5+: `edge1040`, `edge1050`, `edge1060`, `edge840`, `edge850`,
`edgeexplore2`.

1. Install the Connect IQ SDK Manager, then the SDK and your device. `monkeyc` needs Java
   (`brew install --cask temurin@17`).
2. Copy `edge/source/Config.mc.example` to `edge/source/Config.mc` and fill in the tunnel URL and
   `EDGE_TOKEN`.
3. Make a key once and build, with the SDK's `bin` on PATH:

       openssl genrsa 4096 | openssl pkcs8 -topk8 -outform DER -nocrypt -out developer_key.der
       monkeyc -f edge/monkey.jungle -d edge1060 -o edge/bin/ClaudeEdge.prg -y developer_key.der -r -w -l 3

   Simulator: `connectiq &`, then `monkeydo edge/bin/ClaudeEdge.prg edge1060`, with
   `BASE_URL = "http://127.0.0.1:8791"` in `Config.mc`.
4. Copy the `.prg` to `Garmin/Apps` on the Edge over USB. On a Mac the Edge does not mount as a disk
   (MTP): use OpenMTP (`brew install --cask openmtp`).

The Edge reaches the internet through the phone: Garmin Connect must be paired and running.

## 4. Voice (iPhone Shortcuts)

Every request carries `Authorization: Bearer <EDGE_TOKEN>`. Shortcut "Answer Claude":

1. Get contents of `https://TUNNEL/v1/voice` (GET).
2. Speak the `say` field.
3. Dictate text.
4. Get contents of `https://TUNNEL/v1/voice` (POST, JSON): `id` = the `id` from step 1, `text` = the
   dictated text.
5. Speak the `say` field.

A permission is approved only by an exact phrase ("sim", "aprova", "ok", "yes"). "Sim, mas..." does not
approve. "Não, usa o npm" denies and passes the reason to Claude. The `id` keeps a "yes" from landing on
another request.

To use voice only, without the Edge app open, arm before leaving: POST `https://TUNNEL/v1/arm?minutes=120`.
There is no alert in that mode; you ask.

## License

MIT

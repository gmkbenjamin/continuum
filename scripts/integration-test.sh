#!/usr/bin/env bash
# End-to-end test: a fake agent stalls on a usage limit inside each supported
# multiplexer (all detached / unfocused) and inside `continuum run` with no
# terminal at all. Continuum must type the resume prompt into every one.
#
# Uses an isolated CONTINUUM_HOME and never touches real agent settings.
set -u
ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d "${TMPDIR:-/tmp}/continuum-it.XXXXXX") || exit 1
TEST_SESSION="continuum-it-${WORK##*.}"
export CONTINUUM_HOME="$WORK/home"
export CONTINUUM_BIN="$WORK/continuum"
FAKE="$ROOT/scripts/fake-agent.sh"
have() { command -v "$1" >/dev/null 2>&1; }

cleanup() {
  if [ -n "${DAEMON_PID:-}" ]; then
    kill "$DAEMON_PID" 2>/dev/null
    wait "$DAEMON_PID" 2>/dev/null
  fi
  if [ -n "${WRAP_PID:-}" ]; then
    kill "$WRAP_PID" 2>/dev/null
    wait "$WRAP_PID" 2>/dev/null
  fi
  if have herdr; then
    herdr session stop "$TEST_SESSION" >/dev/null 2>&1
    herdr session delete "$TEST_SESSION" >/dev/null 2>&1
    if [ -n "${HERDR_PID:-}" ]; then
      kill "$HERDR_PID" 2>/dev/null
      wait "$HERDR_PID" 2>/dev/null
    fi
  fi
  [ -n "${IT_TMUX_SOCKET:-}" ] && have tmux && tmux -S "$IT_TMUX_SOCKET" kill-server 2>/dev/null
  have screen && screen -S "$TEST_SESSION" -X quit >/dev/null 2>&1
  if [ -n "${IT_ZELLIJ_SOCKET_DIR:-}" ]; then
    zellij delete-session --force "$TEST_SESSION" >/dev/null 2>&1
  fi
  [ -n "${REX_IT:-}" ] && rex kill "$REX_IT" >/dev/null 2>&1
  [ -n "${SOCKET_DIR:-}" ] && rm -rf -- "$SOCKET_DIR"
  rm -rf -- "$WORK"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Keep socket paths short and make the scanner use only the test's tmux server.
SOCKET_DIR=$(mktemp -d /tmp/cont-mux.XXXXXX) || exit 1
IT_TMUX_SOCKET="$SOCKET_DIR/tmux"

mkdir -p "$CONTINUUM_HOME" "$WORK/claude/projects" "$WORK/codex/sessions" "$WORK/markers"

(cd "$ROOT" && go build -o "$CONTINUUM_BIN" ./cmd/continuum) || exit 1
# Stand-ins for Claude Code and Codex: real programs of those names, as the
# agents are (Continuum checks which program runs in a pane before typing).
mkdir -p "$WORK/bin"
(cd "$ROOT" && go build -o "$WORK/bin/claude" ./scripts/fakeagent) || exit 1
cp "$WORK/bin/claude" "$WORK/bin/codex"

cat > "$CONTINUUM_HOME/config.json" <<EOF
{
  "claude_home": "$WORK/claude",
  "codex_home": "$WORK/codex",
  "notify": false,
  "keep_awake_hours": 0,
  "autostart_daemon": false,
  "delay_after_reset_seconds": 1,
  "native_grace_seconds": {"claude": 0, "codex": 0},
  "strategies": ["wrapper", "multiplexer"],
  "binaries": {"claude": "$WORK/no-such-claude", "codex": "$WORK/no-such-codex"},
  "poll_seconds": 1,
  "scan_panes": true,
  "scan_tmux_socket": "$IT_TMUX_SOCKET"
}
EOF

if have zellij; then
  IT_ZELLIJ_SOCKET_DIR="$SOCKET_DIR/zellij"
  mkdir "$IT_ZELLIJ_SOCKET_DIR" || exit 1
  export ZELLIJ_SOCKET_DIR="$IT_ZELLIJ_SOCKET_DIR"
fi

"$CONTINUUM_BIN" daemon >"$WORK/daemon.out" 2>&1 &
DAEMON_PID=$!

PROMPT_PREFIX="Your usage limit has reset"
pass=0; fail=0; skipped=()
declare -a NAMES=()

agent_cmd() { # harness session [event]
  # env -u: the fake agents must not inherit the pid of a real Claude session
  # running this script (Continuum would rightly refuse to touch it).
  printf 'env -u CLAUDE_PID -u CLAUDECODE -u CONTINUUM_WRAPPER_ID CONTINUUM_HOME=%q CONTINUUM_BIN=%q %q %q %q %q' \
    "$CONTINUUM_HOME" "$CONTINUUM_BIN" "$WORK/bin/$1" "$2" "$WORK/markers/$2" "${3:-StopFailure}"
}

# --- tmux (detached session, never attached: the "minimised window" case) ---
if have tmux; then
  tmux -S "$IT_TMUX_SOCKET" new-session -d -s it -x 160 -y 40 "$(agent_cmd claude it-tmux StopFailure)"
  NAMES+=(it-tmux)
else skipped+=(tmux); fi

# --- safety: an approval menu is open, Continuum must NOT type into it ---
if have tmux; then
  tmux -S "$IT_TMUX_SOCKET" new-window -d -t it "FAKE_DIALOG=1 $(agent_cmd codex it-dialog)"
fi

# --- safety: the agent quit after its limit and another program now runs in
# the pane (the old screen still shows the agent): Continuum must NOT type ---
if have tmux; then
  tmux -S "$IT_TMUX_SOCKET" new-window -d -t it "FAKE_EXIT=1 $(agent_cmd claude it-exited); exec cat > $(printf %q "$WORK/typed-into-cat")"
fi

# --- GNU screen (detached) ---
if have screen; then
  screen -dmS "$TEST_SESSION" bash -c "$(agent_cmd codex it-screen)"
  NAMES+=(it-screen)
else skipped+=(screen); fi

# --- zellij (background session) ---
if have zellij; then
  printf 'show_startup_tips false\nshow_release_notes false\n' >"$WORK/zellij.kdl"
  if zellij --config "$WORK/zellij.kdl" attach --create-background "$TEST_SESSION" \
    -- bash -c "$(agent_cmd codex it-zellij)" >/dev/null; then
    NAMES+=(it-zellij)
  else
    echo "Could not start the zellij fixture"
    fail=$((fail + 1))
  fi
else skipped+=(zellij); fi

# --- herdr (isolated named session, headless server) ---
if have herdr; then
  if have tmux; then
    # A daemon launched inside an AI agent would make its fake agents nested.
    tmux -S "$IT_TMUX_SOCKET" new-window -d -t it \
      "exec env -u TMUX -u TMUX_PANE herdr --session $(printf %q "$TEST_SESSION") server"
  else
    herdr --session "$TEST_SESSION" server >/dev/null 2>&1 &
    HERDR_PID=$!
  fi
  sleep 1.5
  pane=$(herdr --session "$TEST_SESSION" workspace create --cwd "$WORK" --no-focus 2>/dev/null |
    python3 -c 'import json,sys; print(json.load(sys.stdin)["result"]["root_pane"]["pane_id"])' 2>/dev/null)
  if [ -n "$pane" ]; then
    sleep 1
    herdr --session "$TEST_SESSION" pane run "$pane" "$(agent_cmd codex it-herdr)" >/dev/null
    NAMES+=(it-herdr)
  else skipped+=(herdr); fi
else skipped+=(herdr); fi

# --- Rex (separate session, not focused) ---
if have rex && rex whoami >/dev/null 2>&1; then
  REX_IT=$(rex new "$TEST_SESSION" --json -- bash -c "$(agent_cmd claude it-rex StopFailure)" 2>/dev/null |
    python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("session_id") or d.get("id") or d.get("session",{}).get("session_id",""))' 2>/dev/null)
  [ -n "$REX_IT" ] && NAMES+=(it-rex) || skipped+=(rex)
else skipped+=(rex); fi

# --- an agent running under node, no hooks, found by the pane scanner ---
# tmux only reports "node" for it; Continuum must recognise Gemini CLI from the
# command line, see the limit on screen and type into the pane. The scanner
# watches the test's own tmux server (scan_tmux_socket).
if have tmux && have node; then
  GEM="$WORK/node_modules/@google/gemini-cli/dist"
  mkdir -p "$GEM"
  cat > "$GEM/index.js" <<'JS'
const fs = require('fs'); const marker = process.argv[2];
process.stdout.write('Gemini CLI\n✕ [API Error: You have exhausted your daily quota. Please try again in 3s.]\n\n> Type your message or @path/to/file\n');
let buf = '';
process.stdin.setEncoding('utf8');
process.stdin.on('data', d => {
  buf += d; const i = buf.search(/[\r\n]/);
  if (i >= 0) { fs.writeFileSync(marker, 'RESUMED: ' + buf.slice(0, i) + '\n'); setTimeout(() => process.exit(0), 120000); }
});
JS
  tmux -S "$IT_TMUX_SOCKET" new-session -d -s it-node -x 160 -y 40 "node $(printf %q "$GEM/index.js") $(printf %q "$WORK/markers/it-node")"
  NAMES+=(it-node)
else skipped+=(node-agent); fi

# --- continuum run, no terminal and no multiplexer at all ---
(cd "$WORK" && exec env -u TMUX -u TMUX_PANE -u STY -u ZELLIJ -u ZELLIJ_PANE_ID -u REX_BLOCK -u HERDR_PANE_ID \
  "$CONTINUUM_BIN" run --harness generic -- bash "$FAKE" generic it-wrapper "$WORK/markers/it-wrapper" \
  </dev/null >"$WORK/wrapper.out" 2>&1) &
WRAP_PID=$!
NAMES+=(it-wrapper)

# --- wait for every resume ---
deadline=$((SECONDS + 90))
for n in "${NAMES[@]}"; do
  while [ ! -s "$WORK/markers/$n" ] && [ $SECONDS -lt $deadline ]; do sleep 0.5; done
  if [ -s "$WORK/markers/$n" ] && grep -q "RESUMED: $PROMPT_PREFIX" "$WORK/markers/$n"; then
    echo "✓ ${n#it-}: resumed"
    pass=$((pass + 1))
  else
    echo "✗ ${n#it-}: not resumed"
    fail=$((fail + 1))
  fi
done
if have tmux; then
  if [ -s "$WORK/markers/it-dialog" ]; then
    echo "✗ safety: typed into an open approval menu"
    fail=$((fail + 1))
  elif "$CONTINUUM_BIN" list --json | grep -q 'menu or prompt open'; then
    echo "✓ safety: refused to type into an open approval menu (will retry later)"
    pass=$((pass + 1))
  else
    echo "✗ safety: no refusal recorded for the approval menu"
    fail=$((fail + 1))
  fi
fi
if have tmux; then
  # Its resume was due with the others; give it a moment to be tried.
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    "$CONTINUUM_BIN" list --json | grep -q '"it-exited".*"attempts": *[1-9]\|it-exited.*no longer runs\|it-exited.*runs cat' && break
    sleep 1
  done
  if [ -s "$WORK/typed-into-cat" ]; then
    echo "✗ safety: typed into the program that replaced the agent"
    fail=$((fail + 1))
  elif "$CONTINUUM_BIN" list --json | grep -q 'no longer runs Claude Code\|runs cat, not Claude Code'; then
    echo "✓ safety: refused to type into a pane the agent had left"
    pass=$((pass + 1))
  else
    echo "✗ safety: no refusal recorded for the pane the agent had left"
    fail=$((fail + 1))
  fi
fi
# --- an out-of-date copy: the conversation was continued in a second process
# (B) that has quit; only the first (A, in a wrapper) is still open. Continuum
# must not type into A, and status must say why. Last: it creates Claude
# Code's session registry, which then lists every open Claude session. Both
# run in the test's tmux server, not under whatever runs this script (an
# agent's hooks are ignored inside another agent).
if have tmux; then
  STALE_SINCE=$(date -u -v-2M +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '-2 min' +%Y-%m-%dT%H:%M:%SZ)
  stale_env() { printf 'env -u CLAUDE_PID -u CLAUDECODE -u CONTINUUM_WRAPPER_ID CONTINUUM_HOME=%q CONTINUUM_BIN=%q FAKE_PID=1 FAKE_REGISTRY=%q' \
    "$CONTINUUM_HOME" "$CONTINUUM_BIN" "$WORK/claude/sessions"; }
  tmux -S "$IT_TMUX_SOCKET" new-window -d -t it \
    "cd $(printf %q "$WORK") && $(stale_env) FAKE_SINCE=$STALE_SINCE FAKE_MSG=$(printf %q "You've hit your usage limit. Try again in 20 seconds.") $(printf %q "$CONTINUUM_BIN") run --harness claude -- $(printf %q "$WORK/bin/claude") it-stale $(printf %q "$WORK/markers/it-stale")"
  sleep 2
  tmux -S "$IT_TMUX_SOCKET" new-window -d -t it \
    "cd $(printf %q "$WORK") && $(stale_env) FAKE_END=1 $(printf %q "$WORK/bin/claude") it-stale $(printf %q "$WORK/markers/it-stale-b"); sleep 60"
  # B's exit recorded before A's resume comes due (A's limit is 20s long).
  for _ in $(seq 1 15); do
    python3 -c 'import json,sys; s=json.load(open(sys.argv[1])).get("claude:it-stale",{}); sys.exit(0 if s.get("ended") else 1)' \
      "$CONTINUUM_HOME/sessions.json" 2>/dev/null && break
    sleep 1
  done
  for _ in $(seq 1 45); do
    "$CONTINUUM_BIN" list --json | grep -q 'out-of-date copy' && break
    [ -s "$WORK/markers/it-stale" ] && break
    sleep 1
  done
  if [ -s "$WORK/markers/it-stale" ]; then
    echo "✗ safety: typed into an out-of-date copy of the conversation"
    fail=$((fail + 1))
  elif "$CONTINUUM_BIN" list --json | grep -q 'out-of-date copy' &&
    "$CONTINUUM_BIN" status --json | grep -q '"stale_copy"'; then
    echo "✓ safety: held the resume of an out-of-date copy, and status shows it"
    pass=$((pass + 1))
  else
    echo "✗ safety: no hold recorded for the out-of-date copy"
    fail=$((fail + 1))
  fi
fi

# --- the same, but A's limit shows only on its screen (no hook reports it),
# and B only continued the conversation (a normal turn) before quitting. At
# its reset Continuum must find which conversation A's pane holds, see that A
# is an out-of-date copy of it, and hold. ---
if have tmux; then
  tmux -S "$IT_TMUX_SOCKET" new-window -d -t it \
    "cd $(printf %q "$WORK") && $(stale_env) FAKE_SINCE=$STALE_SINCE FAKE_MSG=$(printf %q "You've hit your usage limit. Try again in 20 seconds.") $(printf %q "$CONTINUUM_BIN") run --harness claude -- $(printf %q "$WORK/bin/claude") it-stale2 $(printf %q "$WORK/markers/it-stale2") none"
  sleep 2
  tmux -S "$IT_TMUX_SOCKET" new-window -d -t it \
    "cd $(printf %q "$WORK") && $(stale_env) FAKE_END=1 $(printf %q "$WORK/bin/claude") it-stale2 $(printf %q "$WORK/markers/it-stale2-b") Stop; sleep 60"
  held2() {
    "$CONTINUUM_BIN" list --json | python3 -c 'import json,sys; sys.exit(0 if any(j.get("session_id")=="it-stale2" and "out-of-date copy" in (j.get("result") or "") for j in json.load(sys.stdin)) else 1)'
  }
  for _ in $(seq 1 45); do
    held2 && break
    [ -s "$WORK/markers/it-stale2" ] && break
    sleep 1
  done
  if [ -s "$WORK/markers/it-stale2" ]; then
    echo "✗ safety: typed into an out-of-date copy whose limit showed only on screen"
    fail=$((fail + 1))
  elif held2; then
    echo "✓ safety: found the conversation in a pane whose limit showed only on screen, and held its out-of-date copy"
    pass=$((pass + 1))
  else
    echo "✗ safety: no hold recorded for the out-of-date copy whose limit showed only on screen"
    fail=$((fail + 1))
  fi
fi

[ ${#skipped[@]} -gt 0 ] && echo "· skipped (not installed): ${skipped[*]}"

echo
"$CONTINUUM_BIN" list --all
if [ $fail -gt 0 ]; then
  echo; echo "--- daemon log ---"; tail -40 "$CONTINUUM_HOME/daemon.log" "$WORK/daemon.out"
  echo "--- history ---"; cat "$CONTINUUM_HOME/history.jsonl"
fi
echo
echo "$pass passed, $fail failed"
[ $fail -eq 0 ]

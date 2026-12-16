# Configuration

`~/.continuum/config.json`. Every key is optional.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `true` | Turn Continuum off without uninstalling. |
| `dry_run` | `false` | Log what would happen; type and run nothing. |
| `harnesses` | all on | Which agents Continuum covers: `{"codex": false}` turns one off, `{"*": false, "claude": true}` covers Claude Code only (`"*"` is every agent not named). An agent that is off gets no hooks, skill or shell hook, and is never resumed. Easier: `continuum agents only claude`, `continuum agents off codex`, `continuum agents all`, which also take the agent's hooks out of its folder or put them back. |
| `resume_prompts` | `continue` | Prompt per agent: `{"claude": "Limit reset. Carry on."}`. Use `"<agent>_transient"` for API-error resumes. Easier: `continuum message`, which also sets messages per session, per folder and as a default (kept in `messages.json`). |
| `delay_after_reset_seconds` | `60` | Margin after the reset time. |
| `native_grace_seconds` | Claude 300, Codex 30 | Wait for the agent's own resume first. Easier to set with `continuum grace`. |
| `keep_awake_hours` | `8` | Hold off idle sleep while a resume is due this soon; `0` turns it off. |
| `allow_copies` | `false` | Let the agent CLI continue a session that's still open elsewhere (starts a copy). |
| `allow_headless` | `true` | Allow native delivery through agent commands and the OpenCode API. |
| `background_resumes` | `false` | Continue a closed session with the agent's own command while that agent isn't open anywhere (no CLI in a terminal, no desktop app). When `false`, such a resume is held until the agent is open, and parked as "needs you" after 24 hours; `continuum resume-now` continues it right away. Set with `continuum background on\|off`. |
| `track_closed_sessions` | `true` | Keep tracking and resuming sessions after they close. Set to `false` (or run `continuum closed off`) to track only open sessions and drop pending resumes once a session closes. `continuum dismiss closed` removes closed sessions already shown in `continuum status` without changing this setting. |
| `draft_handling` | `"restore"` | What Continuum does when a wrapped agent's chat input box already has unsubmitted text at resume time. `"restore"` (default) clears the draft, resumes, then puts your draft back; `"submit"` (or `continuum draft submit`) presses Enter on the existing text first, then sends the resume prompt. Applies when you start a new wrapper. If a restore is interrupted after clearing the draft, the resume status gives the path to the saved copy. |
| `strategies` | `["wrapper","multiplexer","terminal-app","native"]` | Delivery routes, in order. |
| `shell_hook_agents` | installed agents | Commands the shell hook wraps (replaces the default list). |
| `max_wait_hours` | `192` | Don't schedule resets further away than this. |
| `catch_up_hours` | `12` | How far back to catch up after the daemon was off. Sessions still open and waiting on a limit are resumed from further back (up to 8 days). |
| `notify` | `true` | Desktop notifications. |
| `watch_transcripts` | `true` | Read Claude transcripts and Codex rollouts. |
| `opencode_server` | none | Loopback URL for the [OpenCode v2 shared server](agents.md#opencode-desktop-and-cli). Its native API covers both the CLI and desktop. The daemon reads the server password from `OPENCODE_PASSWORD`. |
| `scan_panes` | `true` | Scan tmux panes for other agents. |
| `scan_tmux_socket` | your default tmux server | The tmux server (socket path) the pane scanner watches. |
| `poll_seconds` | `5` | How often the daemon checks. |
| `binaries` | from `PATH` | Agent executables: `{"claude": "/opt/claude"}`. |
| `claude_home`, `codex_home`, `grok_home`, `muse_home` | `~/.claude`, `~/.codex`, `~/.grok`, `~/.config/muse` | Where the agents keep their files. `install` sets these from `$CLAUDE_CONFIG_DIR`, `$CODEX_HOME`, `$GROK_HOME` and `$XDG_CONFIG_HOME` when your shell sets them, since the daemon started at login doesn't see those variables. |
| `antigravity_home`, `antigravity_data_dir` | `~/.gemini/config`, `~/.gemini/antigravity-cli` | Where Antigravity keeps its hooks and skills, and where the Antigravity CLI keeps its transcripts. `install` sets the second from `$ANTIGRAVITY_APP_DATA_DIR` when your shell sets it. |
| `reset_hints_command` | none | A command printing `{"claude": "<RFC3339>"}`, used when a message gives no reset time. |
| `autostart_daemon` | `true` | Start the daemon from hooks and `run` if it isn't running. `false` in standalone mode and after `continuum disable`; `continuum enable` turns it back on. |
| `log_level` | `info` | `debug` also logs why: every event, check and delivery route in `daemon.log`, what each wrapper saw and based a resume on in `wrapper.log`, and one line per hook call in `hooks.log`. `continuum debug on` and `off` set it; the running daemon, open sessions and hooks follow within seconds. Also: `error`, `warn`. `CONTINUUM_DEBUG=1` turns on debug for one run. |

The scope is in `~/.continuum/scope.json` (use `continuum scope` and `choose`). Rules
overrides go in `~/.continuum/rules.json` (see [docs/agents.md](agents.md)).

## Files

Everything is in `~/.continuum`; set `CONTINUUM_HOME` to move it.

| File | Contents |
|---|---|
| `config.json` | Your settings |
| `messages.json` | Resume messages you set with `continuum message`: default, per agent, folder and session, and random phrases (`continuum message random`) |
| `scope.json` | All or chosen sessions, chosen and excluded entries |
| `rules.json` | Your rules overrides (optional) |
| `jobs.json`, `sessions.json`, `instances.json`, `offsets.json` | Scheduler state (scheduled resumes, known conversations, running wrapper instances, transcript offsets) |
| `state.json` | Live session/wrapper snapshot published by the daemon for `status` and `sessions` |
| `history.jsonl` | Every scheduled, delivered, skipped and failed resume, with its folder and reason; `continuum history` shows it in plain words |
| `history.jsonl.1` | The previous resume history, once `history.jsonl` passes 5 MB |
| `daemon.log`, `daemon.log.1` | Daemon log (rotates at 5 MB); `continuum logs -f` follows it |
| `wrapper.log`, `wrapper.log.1` | One line per resume typed into a terminal by `continuum run`, or declined, with the reason. With debug logging on, also the limits each wrapper saw and what each decision was based on (rotates at 2 MB); `continuum logs --wrapper` |
| `hooks.log`, `hooks.log.1` | One line per hook call, when debug logging is on (rotates at 2 MB); `continuum logs --hooks` |
| `stopped` | Left by `continuum stop`, so hooks don't start the daemon again; removed by `continuum start` and at login |
| `daemon.stderr.log` | Crash output of the background daemon, if any; `continuum diagnose` includes it |
| `wrappers/` | One folder per running `continuum run` |
| `install.json` | What `install` set up and your choices, for `update` and for restoring hooks |
| `compat.json` | Results of the last update check, and what was learned about desktop apps |
| `bin/continuum` | The installed binary |

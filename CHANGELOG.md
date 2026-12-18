# Changelog

All notable changes to Continuum. Versions follow [Semantic Versioning](https://semver.org).

## [0.24.1] - 2026-12-18

- Leave no Continuum process behind an agent started after `continuum stop` or `continuum uninstall`. A terminal opened before keeps the shell hook loaded until it closes, so `claude` there still went through `continuum run`, and a wrapper that would type nothing sat beside the session until it ended. While Continuum is stopped, and after uninstall, the shell hook now runs the agent on its own: on macOS and Linux `continuum run` replaces itself with it; on Windows it stays as the agent's parent until it exits, so open a new window there. `uninstall` leaves a note for this (`~/.continuum/uninstalled`) that `install` removes, also when an older version did the uninstall and there is nothing left to remove; `uninstall --purge` keeps just that note when the binary those terminals call lives outside `~/.continuum` (`install --no-copy`). A session started while Continuum is stopped isn't in a wrapper once it runs again: in a tmux, Rex or other multiplexer pane it is still resumed there, and in a plain terminal you can start it with `continuum run`. Installed `--standalone`, where `continuum stop` is how a `continuum watch` is ended, the shell hook keeps wrapping agents. `continuum stop` says so.
- Correct `continuum help`: the order a resume message is picked in, when a resume counts as failed, and Antigravity's hooks file (`~/.gemini/config/hooks.json`). `make build` and `scripts/build-all.sh` build into `$TMPDIR/project-builds/continuum/dist`, outside the checkout, when `TMPDIR` is set.

## [0.24.0] - 2026-12-16

- Add `continuum agents`, to choose which coding agents Continuum covers. `continuum agents only claude` covers Claude Code alone, and agents installed later stay off until you turn them on; `continuum agents off codex agy` covers every agent but those; `on` turns one back on, and `all` goes back to the default, every agent. An agent can be named by its name or its command (`agy`, `cursor-agent`, `kilo`). An agent that is off is left alone: Continuum takes its hooks out of the agent's settings (`~/.codex/hooks.json`, `~/.gemini/config/hooks.json`, ...) and its skill out of its folder, the shell hook stops wrapping its command, and the daemon neither watches its sessions nor resumes them. Nothing of Continuum's runs it or attaches to it: a terminal opened before you turned it off runs it directly, without starting Continuum (in one opened before this version, `continuum run` replaces itself with the agent on macOS and Linux; on Windows, open a new window); `continuum send` refuses its sessions; nothing is typed into a pane running it; and the daemon, `status`, `sessions`, `doctor` and `diagnose` never run its program, not even for `--help`, its session list or to see whether it is open. A session started before you turned it off keeps its wrapper, its terminal, until it exits, and nothing is typed into it. Grok Build and Cursor also run Claude Code's hooks; with Claude Code on and them off, that hook starts in their sessions and does nothing. `install`, `update` and the daemon's hook repair don't add them back, and a hook still loaded in a session that started earlier reports nothing. Turning an agent on adds its hooks back. Resumes already waiting for an agent you turn off are held until you turn it on again. `continuum agents` lists the agents installed here and which are covered; `status`, `doctor` and the menu (Agents) show it, and `continuum install --agents claude` chooses at install time. It is saved as `"harnesses"` in `config.json`, where `"*"` now stands for every agent not named.
- Make `continuum stop` stop Continuum everywhere it runs, and never an agent. It stops every daemon for this Continuum folder, including one running without its lock file because `~/.continuum` was deleted while it ran, each after finishing the resume it is typing; `uninstall`, `disable` and `watch --takeover` stop them the same way. Before stopping a daemon, it checks that the process is one: a stale `daemon.pid` can name another program by then. Sessions in Continuum's wrapper (`continuum run`) keep running: the wrapper is the session's terminal, and ends only with its agent. Until `continuum start`, the wrappers type nothing into them (a resume the daemon asked for before the stop is still finished), and `continuum send` refuses; `continuum watch`, or `continuum daemon` run in a terminal, also ends the stop. `continuum stop` says how many sessions run in a wrapper.
- Type `continue` to resume a session, after a usage limit or an API error, where no message of yours applies, instead of a long sentence that read like a tool's.
- Add `continuum message random on|off`, to type a phrase picked at random instead ("carry on", "keep going", "pick up where you left off", ...), never the same one twice in a row, and `continuum message random add "TEXT"` to pick from phrases of your own (`remove`, `reset`); `{agent}` and `{folder}` work in them. A message you set for a session, folder or agent, and your default message, still come first. Also in the menu, under Resume messages.

## [0.23.1] - 2026-12-15

- Stop ending sessions when the daemon stops. A closed session that Continuum resumes in the background (`codex exec resume`, `claude --print --resume`, `claude --bg --resume`, `grok --resume --single`) runs on as a child of the daemon, and the login item let the system end it together with the daemon. On macOS, launchd ended whatever was still in the daemon's process group: an agent command that runs to completion there (`claude --bg --resume`, `codex queue`) and anything it left running. On Linux, systemd ended every process the daemon had started. The login item now stops only the daemon (`AbandonProcessGroup` on macOS, `KillMode=process` on Linux), and the agent commands the daemon runs have a process group of their own, so Ctrl+C in `continuum watch` doesn't reach them either; `continuum send` still runs them in the foreground, where Ctrl+C cancels them. `continuum update` replaces the login item before it stops the old daemon, so the update itself ends nothing; until then `continuum doctor` says the login item is out of date.
- Type nothing more into any session once Continuum is told to stop. On macOS and Linux the daemon finishes the resume it is typing, so none is cut off halfway, and starts no other; those still due run when it starts again. `continuum stop` waits for that, up to three minutes, instead of reporting the daemon stopped while it was still at work, and says that your sessions keep running. `disable`, `enable` and `uninstall` now stop the daemon this way before they remove or restart the login item, which otherwise killed it a few seconds later even halfway through a resume, and `uninstall` removes nothing while it is still finishing one. In `continuum watch`, Ctrl+C says when it is waiting for a resume to finish, and a second Ctrl+C quits at once.

## [0.23.0] - 2026-12-14

- Add `continuum send SESSION "TEXT"`. It types a message into another session now, through the routes a resume uses: Continuum's wrapper, the session's tmux, Rex, zellij or other multiplexer pane, the Codex app server (which also reaches the Codex app), or, for a closed session, the agent's own resume command. It never types while the session is working on a turn: the screen must show no working indicator (`busy_patterns` in the rules) and be still, a Codex thread must be idle, and a session its agent reports busy waits on every route. In a multiplexer pane the input box must also be empty or show only the agent's placeholder (`input_placeholders`), so a draft is never merged into the message. Until then it tries again every 2 seconds, up to `--timeout`. One message at a time is typed into a session. A session waiting to resume after a usage limit or an API error is refused. A closed session is resumed only for a message you send, not an agent's. `-` reads the text from standard input, `--dry-run` shows the route without typing, and `--json` prints the result.
- Read the reply to a message. `continuum send --wait` prints it when the turn ends, and `continuum sent [ID]` lists recent messages or prints one reply. The reply comes from the agent's Stop hook (Claude Code, Codex, Grok Build, Muse Code, the Cursor CLI, Antigravity CLI), else its transcript (Claude Code, Codex), else the screen of the wrapper or pane it runs in. With Claude Code and the Cursor CLI, a reply is recorded only after the prompt hook has shown the message, so a turn that was running when the message was sent isn't taken for its reply; with Codex, the transcript's reply wins over the hook's. A screen reply ends at the next prompt, and survives the agent being quit after it answered. Messages and replies are kept in `~/.continuum/sends` for a day. History records each send, without its text.
- Add `continuum agent-send on|off [SESSION|FOLDER]`. Agents may send messages only once you turn this on, for every session or for the ones named; it is off by default, and only a person can turn it on. An agent is recognised by its process or, for a command it started detached, by the variables it sets. An agent's message starts with a note naming the sending session. Two sessions can exchange at most 10 messages in 30 minutes, and one session receives at most 30 from agents in an hour. An agent can't send to itself. These guard against mistakes and loops, not against an agent set on getting round them.
- The agent skill and `continuum agent-guide` now list `send` and `sent`.
- Recognise more menus before typing a resume or a message: numbered pickers with the cursor on any option (Claude Code's `/model`), and "Enter to confirm · Esc to exit" and "↑/↓ to navigate" footers.
- Drop control and bidirectional-override characters from resume messages and messages, and count their length in characters, not bytes.

## [0.22.0] - 2026-12-12

- Stop continuing a closed session in the background while its agent isn't open. A closed session can only be continued with the agent's own command (`codex queue`, `codex exec resume`, `claude --bg --resume`, `grok --resume --single`, a turn started in Codex's app server), and that runs where nobody is looking: Codex's app server is a background service that keeps working with no window open, so a resumed thread could start subagents and spend a whole usage window unseen. Continuum now runs those commands only while the agent is open somewhere, its CLI in a terminal or its desktop app. An app server, `codex exec`, `claude --print` and a background launch don't count as open. Otherwise the resume is held: `continuum status` shows `waiting for you to open the agent`, it goes ahead within a minute of the agent being opened, and after 24 hours it is parked as "needs you". A held resume does not keep the computer awake. Sessions that are open, and sessions still running in the agent's own background service (`claude --bg`), are not affected. While the OpenCode desktop app is open, opencode counts as open; `opencode serve` alone does not.
- Add `continuum background on|off|default` (`background_resumes` in `config.json`, and in the Scope menu) to continue closed sessions in the background whatever is open, as before. `continuum resume-now` always continues a held session right away.
- Tell you when a weekly limit is hit and the account holds a banked reset it could spend to lift it: a notification, a line in `continuum history`, and `banked reset available` in `continuum status`, once per limit of an account. Codex reports its reset credits with the account's limits, with their number and first expiry. Claude Code (`/limit-reset to use your ...`) and the Antigravity CLI (`N banked resets available`) show theirs next to the limit, which is read off the screen (`banked_reset_patterns` in the rules): for Claude Code in a session under `continuum run`, for Antigravity there or in a tmux pane. Continuum never spends a reset itself; once you do, it resumes the waiting sessions as before.

## [0.21.0] - 2026-12-12

- Add `continuum history`, the record of what Continuum did for reading: each limit a session hit and when its resume was planned, how each resume was delivered, limits that came back early, and everything skipped, retried, given up on or waiting for you, with the reason. Events are grouped by day. Name a session, a folder or `this` to follow one session; `--since`, `--agent`, `-n` and `--all` narrow or widen it; `--json` prints the stored records. Repeated reports of the same limit are shown once, and two sessions whose ids start alike are told apart. History now records each session's folder and the reason a resume stopped.
- Add `continuum debug on` and `off`. The running daemon, sessions that are already open and hooks follow the setting within seconds, so debug logging no longer needs `config.json` edited and the daemon restarted. `continuum debug` shows the state and lists every log with what it is for. `log_level` is read in any spelling the logger accepts (`DEBUG`, `verbose`).
- Add `wrapper.log`. The wrapper that types into a terminal now records each resume request and what happened to it: typed, declined with the reason, or sent but unconfirmed. With debug logging on it also records the limits it saw on screen, when the agent started and exited, and what each decision was based on, as sizes and flags; it never quotes the screen or what you typed. `continuum logs --wrapper` shows it.
- Add `continuum logs --grep TEXT` to show only lines that mention a session, a folder or a level.
- Include `wrapper.log` and `daemon.stderr.log` in `continuum diagnose`.

## [0.20.7] - 2026-12-12

- Stop taking a message that was already sent for an unsent draft. Agents show sent messages in the transcript behind the same marker as the input box, and the wrapper tried to clear that text, then gave up with "could not confirm that the existing input was cleared" over an empty input box. In Claude Code and Codex, which keep the terminal's cursor in their input box, text on screen that is the last message sent, by you or by Continuum, is no longer read as the input box when the cursor is further down, past other output. Other agents can be opted in with `cursor_at_input` in the rules. With nothing typed since, the resume is delivered. If you have typed, or pressed keys that can change the input box, the wrapper declines without touching anything, so another route or a retry can deliver it.
- Read keystrokes on Windows. A Windows terminal reports each key as a key event, not as plain characters, so the wrapper never knew what you had typed or sent there: an unsent draft was only ever read off the screen, and the fix above could not apply. Typing, editing keys and Enter are followed; after a paste, an emoji or an Alt code the draft is still read off the screen.
- Wait for a restored draft to appear before reporting that the restore could not be confirmed. An agent that draws the text as it takes it in was checked too early, and the resume was reported as needing attention although the draft was back.
- Resize the wrapper's copy of the agent's screen together with the agent's terminal instead of up to half a second later, so a redraw after a resize is recorded at the right size.

## [0.20.6] - 2026-12-10

- Stop repeated false "Limit back early" alerts after a usage limit has already reset. Answers in another session of the same account no longer move up a resume that is only waiting for its session to become reachable.
- Wait for Codex's prompt to settle empty after clearing a draft before typing the resume, and stop if a menu or prompt opens while clearing.

## [0.20.5] - 2026-12-06

- Cache live session lists, process tables, working directories, and `--help` checks within resolution passes and stop rebuilding `state.json` on idle daemon ticks, eliminating repeated `claude`, `muse`, `ps`, and `lsof` subprocess storms.
- Read process metadata (`Info`, `StartTime`) directly from the macOS kernel (`sysctl`) and Linux `/proc` (`Info`, `List`) instead of spawning `ps`.
- Stop unconditional state writes on idle transcript scans, scan Antigravity `transcript.jsonl` directly without walking steps or reading `transcript_full.jsonl`, cache subagent header checks, stat-cache config/scope/messages reads, and prevent a tight spin loop if a Codex quota poll finishes while settings or spool are blocked.
- Eliminate hot-path heap allocations in the PTY wrapper's ring buffer and ANSI screen emulator (`0 B/op`, `0 allocs/op`) and fix a stale-line map leak that re-scanned the rendered screen every 500ms while idle.

## [0.20.4] - 2026-12-04

- Count each confirmed conversation once in `continuum status`. Show terminals awaiting a conversation ID separately.
- Keep scheduled retries and live alerts visible in the default status and resume lists. Use `--all` to inspect parked resumes for closed or unconfirmed sessions.
- Cancel one or more named pending or parked resumes with `continuum cancel ID [ID ...]`. All selectors are checked before any cancellation. `cancel all` still targets pending retries.
- Keep a cancelled manual or billing hold from being scheduled again when its terminal redraws the same notice.

## [0.20.3] - 2026-12-04

- Recognize Codex provider token-rate errors in rollouts and terminal output. Wait two minutes before the first retry by default, then back off on repeated failures.
- Show the confirmed open count in `continuum status` and label scheduled sessions whose open state is unknown. Count sessions that Muse lists without a PID. A running desktop app or a terminal that switched conversations no longer inflates the count.
- Make the agent skill opt-in for new installs. Existing installs can remove it with `continuum update --no-skill`. Built-in monitoring and quota checks use no model tokens. A delivered resume uses the agent's normal allowance.
- Check the agent's advertised commands before querying its sessions or quota. Ignore command names that appear only in help prose.
- Preserve the current delivery route when older session events arrive. Report unreadable settings and daemon state. Verify that the installed daemon starts successfully after an update.

## [0.20.2] - 2026-12-02

- Hold interrupted deliveries for manual review and keep spool events until their state is saved.
- Pause scheduled resumes when Continuum or the agent is disabled, or when settings cannot be read.
- Check which conversation a wrapper holds before delivery. Preserve billing holds when merging duplicate stall reports.
- Support Windows batch shims in native resume commands. Run CI on macOS, Linux and Windows on amd64 and arm64.
- Fix reset parsing for past times marked “today” and zero countdowns. Keep reset times separate for different quota buckets.
- Clear resolved OpenCode alerts, target the exact job in CLI controls, and isolate integration test files and processes.

## [0.20.1] - 2026-12-01

### Added

- **`scripts/build-all.sh`.** Single build script that runs cross-platform `go vet`, optional `go test`, builds macOS/Linux/Windows (`amd64` and `arm64`) binaries, updates the `./continuum` symlink, and writes `dist/SHA256SUMS`.

### Fixed

- **Switching between subscription and API credits (Antigravity / Gemini API 429s).**
  - Antigravity transcript parsing now ignores in-flight SDK retry logs (`API error (attempt N): ...`) instead of raising a false `needs you` alert while the agent is still retrying on its own.
  - `NeverResume` no longer misclassifies retryable per-minute API 429 boilerplate (`check your plan and billing details` alongside `per minute` / `retryDelay` with non-zero limit) or `"billing period"` wording as a permanent billing stop.
  - `continued()` now clears `needs_user` jobs once a session produces post-error activity (e.g. after switching between subscription and API credits, adding credits, or signing back in), so `continuum status` no longer stays stuck on `needs you`.
- **Duplicate `@wrapper` jobs after reopening a session.** Sessions reopened in a new wrapper (such as Antigravity CLI, where hooks report `Location` without a PID) kept a stale `ended: true` flag, preventing `findTwin` from merging the wrapper's screen notice into the session's hook job and dropping its wrapper route. Live hooks with a terminal location or turn start now clear `Ended`, and `reconcileInstances` self-heals stale `Ended` flags on sessions attached to live wrappers.
- **`continuum cancel` and `resume-now` feedback.** Missing, non-pending, or non-resumable selectors now return a clear error instead of silently spooling a no-op; output prints the resolved session key (e.g. `claude:22359e66` even when given bare `22359e66`), and `continuum cancel` waits briefly for the running daemon to confirm cancellation.
- **Prevent duplicate or wasted AI turns:**
  - Partial/timed-out deliveries in `mux.Send`, Ghostty `terminal-app`, `typeViaPTY`, and synchronous native CLI commands now return `ErrUnconfirmed` (and `QueuedWarning` is checked before error handling) so Continuum never falls through to a second route or retries a turn that may already have been sent.
  - `runDue()` now persists state after each delivered job to eliminate the crash-before-save double-delivery window.
  - `adoptIfOpen` and `stillOnLimit` reject directory-only process guesses so old closed Codex sessions in a folder are not adopted when another Codex process is open there.
  - `continued()` now marks out-of-scope (`ignored`) jobs skipped on activity so widening scope later does not resume already-finished sessions.
  - Early limit lifts (`lifted.go`) enforce model matching when both sides report a model, skip closed/unreachable sessions on harnesses without headless resume commands, and include the short session ID in desktop notifications.
  - All harnesses (including Claude Code and Codex) inherit common billing, auth, and context-limit `never_resume_patterns`, and `unknown` stop failures no longer blindly retry as transient errors.
  - `StopFailure` hooks and Antigravity transcript error parsing prefer error metadata over model prose, extract nested `error.message`/`details`, and evaluate `NeverResume` across the full screen tail.
  - Claude transcripts filter `isSidechain: true` subagents and latch ignored entrypoints across lines; Codex rollout parsing handles string and externally-tagged `codex_error_info`; `HasStrongUIMarker` ignores regex syntax letters; wrapper delivery protects visible screen drafts even when the keystroke buffer reset.
  - `resettime.Parse` supports common timezone abbreviations (`PST`, `EDT`, `AEST`, etc.), lowercase ISO timestamps, `retry in about ...`, `wait N minutes`, `weeks`, and `HH:MM:SS` countdowns, prefers earlier clock times over trailing relative durations, and avoids false matches on `"may 1)"` lists and `[HH:MM:SS]` log timestamps.
  - Trimmed the always-loaded Continuum skill description frontmatter to reduce per-conversation prompt overhead.

## [0.20.0] - 2026-11-30

### Added

- **`continuum dismiss`.** Removes closed sessions from `continuum status`.
  `continuum dismiss closed` drops every closed row; `continuum dismiss ID`
  drops one. Waiting resumes for those sessions, including one parked as
  "needs you", are not retried. Open sessions stay. `continuum closed off`
  remains the setting that tracks only open sessions from then on.

### Fixed

- A Codex process in the same folder as a closed session was treated as that
  session still being open. Continuum refused to resume it, and after 24 hours
  parked a "needs you" row that stayed in `continuum status` after the session
  was gone. A process already known to be a different conversation no longer
  blocks the resume. A same-folder guess that never names this session is not
  frozen as "needs you", and an existing row of that kind is dropped once the
  session is closed.

## [0.19.0] - 2026-11-29

### Added

- Continuum checks Codex account quota while sessions are waiting for a known
  reset. It can resume eligible sessions after a banked reset or an early reset
  applied by OpenAI, even while Codex is idle. This works on macOS, Linux, and
  Windows with a Codex CLI that supplies account quota data.

### Fixed

- Codex rollout parsing preserves the metered quota when Codex emits an empty
  `premium` entry, so an answer on the restored plan can wake sessions waiting
  on that quota.

## [0.18.0] - 2026-11-28

### Changed

- Published the draft-handling options and Antigravity resume fixes from
  0.17.2 as a minor release. Builds are available for macOS, Linux, and Windows
  on both amd64 and arm64.

## [0.17.2] - 2026-11-28

### Added

- **Existing chat input handling (`draft_handling` / `continuum draft`).**
  Prevents Continuum from inserting its resume prompt into the middle of
  unsubmitted text in a wrapped agent's input box. Run `continuum draft restore`
  (default) to clear the draft, resume, and restore it afterwards, or
  `continuum draft submit` to press Enter on the existing text first and then
  send the resume prompt.

### Fixed

- **Closed non-headless sessions no longer retry endlessly after reset.** When
  a wrapper exits and clears a job's dead route under `track_closed_sessions`,
  agents without headless resume commands (such as Antigravity CLI) now fail
  cleanly with `ErrGone` at due time instead of retrying with backoff.
- **Antigravity CLI prompt transcripts no longer cancel pending resumes.**
  `USER_INPUT` lines in Antigravity `transcript.jsonl` now emit `TurnStart`
  activity (matching `PreInvocation` hooks) and preserve preceding completed
  `PLANNER_RESPONSE` answers, so sending a prompt that immediately hits quota
  no longer marks the session as continued.
- **Stale wrapper redraws no longer corrupt or duplicate pending resumes.**
  Wrapper deduplication now lasts for the full turn (resetting on Enter,
  daemon resume, or stall clearance) and ignores leading spinner lines above
  the matched limit line; daemon twin matching and merging now ensure
  authoritative hook/transcript reset times and limit timestamps always beat
  screen scrapes without clobbering retry backoff.

## [0.17.1] - 2026-11-28

### Fixed

- **Windows PowerShell profile directory resolution.** Scoped
  `FOLDERID_Documents` lookups to the active user home directory so overridden
  `USERPROFILE` environments cleanly resolve `<USERPROFILE>\Documents` while
  still supporting OneDrive Known Folder Move under the user's home folder, and
  updated shell round-trip tests for Windows PowerShell profiles.

## [0.17.0] - 2026-11-28

### Added

- **Closed-session tracking option (`track_closed_sessions` / `continuum closed`).**
  Run `continuum closed off` to track and resume only open sessions: pending
  resumes drop as soon as their session closes, closed transcripts are not
  scheduled, and `status`, `list`, and `sessions` omit closed sessions unless
  `--all` is passed.
- **Windows feature parity with macOS and Linux.**
  - Native Windows process inspection in `internal/proc`: `StartTime`
    (`GetProcessTimes`), `Args`, `Cwd`, `Environ` (`NtQueryInformationProcess` +
    PEB `RTL_USER_PROCESS_PARAMETERS` / `ProcessCommandLineInformation`), and
    full command lines in `List()`.
  - Windows ConPTY attached-terminal delivery (`internal/deliver/pty_windows.go`)
    so interactive `use_pty` resume commands (such as `claude-attach`) work on
    Windows.
  - PowerShell shell hook integration (`continuum shell-init pwsh|powershell`,
    installed into PowerShell 7 / Windows PowerShell profiles on Windows).
- **Codex hooks trust check in `continuum doctor`.** Flags `~/.codex/config.toml`
  `[hooks.state]` entries that lack `enabled = true` so users know why Codex is
  relying on rollout tailing.

### Changed

- **First-class wrapper instance model (`instances.json`) and daemon snapshot (`state.json`).**
  Separates running terminal/wrapper instances (`store.Instance`) from
  conversations (`store.Session`), emits explicit `wrapper_start` / `wrapper_exit`
  lifecycle events, recovers cleanly from crashed wrappers, and publishes one
  canonical live `Snapshot` from the daemon for CLI commands (`status`,
  `sessions`, `choose`) to eliminate daemon/CLI split-brain.
- **Per-agent drivers, explicit `JobPhase` state machine, and modular daemon.**
  Isolated agent-specific logic into dedicated drivers across `daemon`, `hooks`,
  and `deliver`, replaced overlapping job status booleans with `JobPhase` and
  atomic transitions (`internal/daemon/jobstate.go`), and split the monolithic
  `internal/daemon/daemon.go` into focused modules (`daemon.go`, `ingest.go`,
  `schedule.go`, `delivery.go`, `maintenance.go`, `snapshot.go`).

### Fixed

- **Codex open sessions no longer duplicated or falsely marked `closed`.**
  Unambiguous live Codex wrappers now bind to their rollout-discovered
  conversation (by argv resume, tracked `Instance.ActiveSessionID`, or unique
  directory wrapper), and ambiguous non-wrapped process scans leave `Checked`
  unset instead of reporting an active session as `closed`.
- **Antigravity CLI subagent conversations ignored.** Filters internal subagent
  transcripts (step 0 `SYSTEM`/`SYSTEM_MESSAGE` with `sender=`) across tailing,
  hooks, startup job reconciliation, and status views, and stops keep-awake from
  holding sleep open for closed non-headless jobs.

## [0.16.0] - 2026-11-27

### Added

- **Antigravity CLI (`agy`) 3-layer detection.** Continuum now combines three
  detection sources for Antigravity CLI so they back each other up and merge
  into a single scheduled resume:
  - **Lifecycle hooks** in `~/.gemini/config/hooks.json` under the `"continuum"`
    named hook (`SessionStart`, `PreInvocation`, `Stop`), returning the JSON
    `{}` response Antigravity requires and ignoring Antigravity 2.0 desktop app
    and IDE hooks that share the same file.
  - **Transcript tailing** of
    `~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript.jsonl`
    as a structured backup (filtering out `GENERIC` tool outputs and recording
    assistant replies mentioning limits as `reply` events).
  - **Wrapper PTY and multiplexer screen detection** as fallback, merging with
    hook/transcript events to upgrade reset times and fuller error messages.

### Fixed

- **Third-party and general quota-reached wording.** Generalized Antigravity's
  `individual quota reached` pattern and the common quota pattern to match
  `Third-party quota reached` and other `quota reached` messages (e.g.,
  `⚠ Third-party quota reached. ... Resets in 2h30m50s.`).
- **Model-safe early-lift for third-party quotas.** Answering with a Gemini
  model in another Antigravity session no longer falsely lifts a third-party
  quota limit early.
- **Process-scan safety and session status accuracy.** Generalized the
  ambiguous process-scan guard beyond Codex so closed sessions are never routed
  into a different live process in the same folder, ensured live wrapped
  sessions idle past 12 hours still appear in `continuum status`, and stripped
  `ANTIGRAVITY_*` variables in `CleanEnv` so non-CLI env vars cannot leak into
  the daemon or resumed children.

## [0.15.11] - 2026-11-26

### Fixed

- On Windows (and other systems without sysctl or /proc), a hook reads the
  process table once instead of once per ancestor.
- Leftover payload files from 0.15.9's hook hand-off are removed.
- The hook tests cover every agent's SessionStart, and that the ancestry
  follows the whole chain of parents.
- Docs: hooks run no `ps`; the only program one may start is the daemon,
  detached, when it isn't running.

## [0.15.10] - 2026-11-26

### Fixed

- Hooks start no program at all: the hook's ancestors, and an agent's name,
  arguments and environment, are read from the kernel (macOS sysctl, Linux
  /proc) instead of `ps`. Every hook returns in milliseconds even on a busy
  or monitored computer, and does its work before the agent continues again.
  This replaces 0.15.9's hand-off to a detached process: that one checked the
  process tree only after the hook had returned, by when the agent could have
  quit (its event dropped or misjudged), and its events could arrive after
  the agent's next ones (a resume wrongly reported as failed, a Cursor limit
  taken for the old one).

## [0.15.9] - 2026-11-26

### Fixed

- Continuum's per-turn hooks (Claude Code's prompt-submit and Stop, and the
  same events of Grok Build, Muse Code and the Cursor CLI) no longer hold up
  the agent. On a busy or monitored computer reading the process tree could
  take over 10 seconds, so 0.15.8's prompt-submit hook timed out before every
  prompt. They now hand their work to a detached process and return at once;
  the event keeps the time the hook ran.

- Claude Code's "You've hit your 5-hour limit" (and other limits named with a
  hyphen or dot, like "Opus 4.5") is now recognised when read off the screen:
  the pattern only allowed letters, digits and spaces before "limit". Hooks
  and transcripts were unaffected (they use the error code).
- A limit read off the screen of an out-of-date copy's pane (no session id) is
  no longer typed into it: when it comes due, Continuum looks up which
  conversation the process in that pane holds and resumes it as that
  conversation, with the same checks (scope, print-mode runs, the copy check).
  It drops it when that conversation has its own resume (or you cancelled it
  for this stall), is open in another process where it continued, or started
  after the limit. A pane that is back on a limit right after such a resume is
  resumed again as a further attempt of the same resume (up to the attempt
  limit; with backoff when it shows the reset that was just used).
- A resumed turn that fails with an error that is neither a limit nor an
  outage (the API refused the request) is reported: a notification, and
  `continuum status` shows "resumed, but its turn failed" until a later turn
  ends normally (for up to a day). Only the resumed turn counts (within 15 minutes, before it
  ends otherwise, counting from when typing it began); resuming again starts
  afresh. Such errors used to be dropped.
- A limit seen only on a pane's screen is no longer merged into the pending
  resume of a conversation in the same folder that has ended: that resume
  could be typed into the other pane, and the ended conversation never
  continued.
- A limit of a resumed turn reported by the agent itself (hook, transcript,
  rollout) while a slow delivery is still returning is no longer dropped as an
  old line.
- A screen-only resume whose terminal closed, for a stall its conversation's
  own resume covers, is dropped without a "won't resume" notification.
- A StopFailure that only gives a billing or sign-in error code (such as
  `authentication_failed`) now needs you, as the rules intended.

### Changed

- The out-of-date copy checks also cover Grok Build and Muse Code, once
  Continuum has seen on this computer that the process their hooks report is
  the one their own session list names (an entry of the list itself, not a
  guess; two different processes must agree; learned again when the agent's
  executable changes; checked with a backoff). Their hooks now report the process on every event, from the
  process tree they already read.
- The prompt-submit hooks (Claude Code, Grok Build, Muse Code) show no status
  line: they run on every prompt.
- `continuum status --json`: another process holding a conversation has state
  `copy` (`stale_copy` is only an out-of-date copy); the state codes are
  documented in `continuum status -h`.
- The end-to-end test covers an out-of-date copy, both when a hook reports its
  limit and when the limit shows only on its screen.

## [0.15.8] - 2026-11-26

### Changed

- Claude Code also gets Continuum's prompt-submit hook (`UserPromptSubmit`; it
  prints nothing, so adds nothing to the conversation). Typing in one copy of a
  conversation open in two processes makes that copy the one Continuum
  resumes straight away, instead of when its turn ends. The daemon adds the
  hook to existing installs by itself.

### Fixed

- A copy whose agent reports it working since before the other process took
  over is a stuck turn, not the copy in use: it is no longer typed into.

## [0.15.7] - 2026-11-26

### Fixed

- Waiting for an out-of-date copy (or for a session open somewhere Continuum
  can't type) gives up 24 hours after the wait began, not 24 hours after the
  limit: a weekly limit no longer gives up at once. Giving up now notifies you.
- Each reason to wait is notified when it starts, and a wait that ended no
  longer shows as one or stops the computer staying awake for retries.
- An out-of-date copy is also recognized when the process that continued the
  conversation still runs but has moved on to another conversation.
- Whether a quitting process was only a copy is decided from Claude Code's own
  list of open sessions, not the process name (which can be reused, or show as
  `node`).
- A hook event delivered after its session ended no longer reopens it or moves
  it back to its old pane.
- `continuum status` lists every session with a resume pending, including ones
  closed normally or seen more than 3 days ago; doesn't show a closed
  process's pane for a copy; and only promises to continue a closed
  conversation when it can.
- A resume dropped because its terminal closed now notifies you.

## [0.15.6] - 2026-11-26

### Fixed

- A Claude Code process is only treated as an out-of-date copy when it hasn't
  done anything since the process the hooks last heard from: one that is
  working, or whose status changed since, is the copy in use and is resumed.
  This also covers records that 0.15.4 left pointing at a copy that had quit.

## [0.15.5] - 2026-11-26

### Fixed

- Continuum no longer types a resume into an out-of-date copy of a Claude Code
  conversation: when the process that continued the conversation has closed
  and only an older copy is still open, it notifies you once and waits.
  Closing the copy lets it continue the conversation from the full transcript;
  typing in the copy carries on from there. `continuum status` shows such a
  copy as out of date.
- Closing one copy of a conversation open in two processes no longer marks
  the session closed, or drops the pane a pending resume would be typed into:
  the session's record stays with the process the hooks last heard from.
  Anything a session's process reports after it was marked closed marks it
  open again.

## [0.15.4] - 2026-11-26

### Fixed

- A conversation open in two processes (resumed again in another pane) is
  checked through the process Continuum's hooks last heard from, not whichever
  the agent lists first, and one process's status no longer overwrites the
  other's.
- `continuum status` lists such a conversation under the process Continuum
  resumes and shows the other as another copy (`"copy": true`, with its `pid`,
  in `--json`), instead of pinning the session to the stale pane and listing
  the real one as an unnamed wrapper. `continuum this` works in either copy.
- `continuum status` checks whether a session with a resume pending is still
  open, and marks a closed one as continuing in the background (or needing to
  be reopened, for agents without a resume command).
- A resume known only by a wrapper that has exited is dropped a few minutes
  later instead of staying listed until it is due.

## [0.15.3] - 2026-11-23

### Added

- `continuum recover all` checks every eligible Codex resume and retries each
  thread whose transcript shows no newer turn.

## [0.15.2] - 2026-11-23

### Added

- `continuum recover CODEX_THREAD_ID` can retry a detached Codex launch that an
  older Continuum marked delivered. It checks the exact thread's transcript
  for a newer turn before requeueing.

## [0.15.1] - 2026-11-23

### Fixed

- Continuum can resume a Codex thread already loaded by the local shared app
  server when it has no usable terminal route.
- The detached Codex fallback waits for a turn to start in the target thread
  before reporting success. An unconfirmed launch needs attention and does
  not send a second prompt automatically.

## [0.15.0] - 2026-11-22

### Added

- OpenCode Desktop and CLI can resume through an opt-in shared local server.
  Continuum checks the original session, its latest failure, and its queue
  before sending the continuation. See the [OpenCode setup guide](docs/agents.md#opencode-desktop-and-cli).

### Fixed

- If Codex queues a continuation and fails to reopen its thread, Continuum
  reports the queued message and prevents a second send.
- Terminal redraws no longer reschedule a stale usage limit. Changes to a
  reset time on a neighboring line still update the wait.
- Qwen Code's numeric UTC reset dates now retain their date and seconds.
- The shell hook recognizes the current `kilo` command and handles more
  one-shot, interactive, and administrative CLI invocations correctly.

## [0.14.2] - 2026-11-21

### Fixed
- A Codex conversation reopened with `codex resume <session-id>` appears once
  in status. Continuum sends the scheduled resume to its current wrapper
  when the old wrapper has closed.
- Codex hooks from the shared app server no longer record its inherited
  terminal as the conversation's location. Activity from a different
  conversation no longer cancels a pending resume with the same recorded
  terminal.

## [0.14.1] - 2026-11-21

### Changed
- **Continuum's hooks have a name.** Each hook entry now carries a `statusMessage`
  ("Continuum: tracks this session to resume it after usage limits") in Claude Code,
  Codex, Grok Build and Muse Code, so Codex no longer lists them as unnamed hooks. The
  daemon updates existing installs; Codex asks once to trust the changed hooks.
- **Grok Build, Muse Code and the Cursor CLI get a prompt-submit hook**
  (`UserPromptSubmit`, `beforeSubmitPrompt`). It says when a turn started, which banked
  reset detection now uses instead of assuming no answer takes over 10 minutes.
  A prompt submitted in a waiting session (`/usage`, `/model`) doesn't drop its resume.

### Fixed
- **A failed early resume waits for the reset it already knew.** When it hit the limit
  again with no reset time (a `rate_limit` StopFailure, a screen read), it retried on
  backoff until it gave up, instead of waiting for the original reset.
- **Banked resets for limits read off the screen.** A limit without a transcript (all
  of Cursor's) never matched a hook answer, which carries one, so it was never moved up.
- **A failed early resume only blocks its own limit.** It stopped answers from moving
  up every limit on the account, including other model families' and Codex limit ids.
  It now also keeps blocking until that limit's reset once the session is continued by
  hand or given up on, and only marks a resume failed when it hit the same limit.
- **Hook answers that don't show the limit lifted** no longer move resumes up: a turn
  that started before the limit (a long answer), one from Cursor's editor, and one from
  another model than the limited session's (Cursor's Auto).
- **Codex limits name the right limit.** The limit id comes from a rate-limit snapshot
  of the same turn that shows the limit full, not whatever snapshot was read last (a
  `/model` switch between them tagged the wrong limit), and so does its reset time. A
  turn that ends without an error no longer leaves a request marked in flight.
- **Cursor: an early resume that hits the limit again is seen.** Its limits only show
  on screen, and the notice after the resume was taken for the old one, so the session
  sat at the limit with nothing scheduled. A turn started there after the resume now
  makes it a new hit, which waits for the reset.
- **A session nothing can reach any more fails at once.** When its wrapper had exited
  (the terminal closed, or the computer restarted) and Continuum knew no session id or
  pane for it, it retried for hours, keeping the computer awake, until the attempts ran
  out. Seen with Antigravity CLI sessions after a restart.
- **A failed early resume is remembered until its reset,** not dropped with other
  finished resumes after 72 hours (a weekly reset can be further away).

## [0.14.0] - 2026-11-20

### Added
- **Banked resets for Codex, Grok Build, Muse Code and the Cursor CLI.** Spotting a
  limit that came back early now works beyond Claude Code:
  - **Codex** records the plan's limits with every answer. An answer to a request sent
    after another session's limit, with room left in every window of the same limit
    (`limit_id`), moves that session's resume up. Answers paid from credits leave the
    windows at 100% and don't count.
  - **Grok Build, Muse Code and the Cursor CLI**: a turn their Stop hook reports as
    ended normally, more than 10 minutes after another session's limit, does the same
    (`stop_hook_answers` in the rules).

  Checked live on Claude Code: a banked reset used during a weekly limit moved three
  waiting sessions from 114 hours away to 5 minutes, 10 seconds after the next answer.

### Changed
- **A wrong guess isn't repeated.** If a resume moved up because the limit looked
  lifted hits the limit again within 15 minutes, answers in the account's other
  sessions no longer move it up before its reset: they were paid some other way. A reset
  the agent reports used still does.

### Fixed
- **Codex sessions from different days are one account.** Codex keeps rollouts in
  dated folders, so a session started on another day wasn't matched to the same
  account, for example to learn the reset time another session had reported.

## [0.13.0] - 2026-11-20

### Added
- **Banked limit resets.** When you spend a limit reset (claude.ai Settings > Usage,
  the Desktop app, or Claude Code's `/limit-reset`), the account's limits come back
  before the reset Claude Code announced. Continuum used to wait for that original reset,
  which can be days away for a weekly limit. It now moves the account's waiting resumes
  up when Claude Code reports a reset used (`Reset used · 1 left`), or when another
  session of the same account gets an answer on the plan to a request sent after the
  limit hit. Answers paid from usage credits, Claude Code's own messages and grace-stop
  turns don't count, and a limit on one model family is lifted only by an answer from
  that family. A wrong guess costs one resume that hits the limit again and then waits
  for its reset. The old notice still on screen isn't taken for a new limit. The wording
  is data (`limit_reset_patterns` in the rules). If no other session is running,
  `continuum resume-now all` (now in the agent skill too) continues every waiting
  session.

## [0.12.1] - 2026-11-20

### Fixed
- **An agent wrapped under two commands is listed once.** `install` and `update`
  listed the Cursor CLI twice in their summary of what is covered (its `agent` and
  `cursor-agent` commands are both wrapped).

## [0.12.0] - 2026-11-20

### Added
- **Muse Code.** Meta's terminal agent (`muse`, running as `muse-bin-<version>`) is
  wrapped by the shell hook and recognised in tmux panes. `install` adds hooks to
  `~/.config/muse/settings.json` (`$XDG_CONFIG_HOME/muse`): Muse reports sessions,
  stalls (`StopFailure` with the error and its details) and replies the way Claude
  Code does. `muse sessions --json` tells Continuum which sessions are open. Muse
  runs hooks with a cleaned environment, so the hook reads the session's wrapper or
  pane from the Muse process itself. Muse reads Continuum's skill from
  `~/.claude/skills`. Continuum's checks run the launcher with
  `MUSE_NO_AUTO_UPDATE=1`, so they never start Muse's self-update.
- **Cursor CLI hooks and its `agent` command.** Cursor now installs its CLI as
  `agent`; the shell hook wraps that name too, but only while it is a link into
  Cursor's own install (`command_aliases` in the rules). `install` adds
  `~/.cursor/hooks.json` (`sessionStart`, `afterAgentResponse`, `stop`,
  `sessionEnd`), so Cursor sessions are tracked by their conversation id and folder,
  and a reply that only mentions a limit isn't taken for one. The Cursor editor and
  Grok Build read the same file: only runs by the Cursor CLI itself count, and the
  hooks are added only when the CLI is installed. The CLI runs under node, started as
  `agent`, and is recognised by its command line. `agent ls` (a picker
  that opens a session) is now wrapped; `models`, `worker`, `plugin` and others are
  passed through.
- **Limits on full-screen programs.** opencode 2 draws by moving the cursor and
  redraws its title after an error, so its limit message reached the wrapper only in
  pieces and was never detected. The wrapper now keeps a rendered copy of the screen
  for agents marked `screen_detection` in the rules (opencode), and a limit message
  shown since the last prompt or resume counts, even the same wording again. A menu
  or approval prompt drawn the same way is seen on the rendered screen too, so
  nothing is typed into it.

### Fixed
- **Grok Build stalls were reported twice.** Grok runs Claude Code's hooks as well as
  its own; the check for Continuum's own Grok hook searched the file as text and
  missed the escaped quotes in it, so the borrowed run reported every event again.
  The file is now parsed (the same check covers Cursor).
- **Print-mode runs of other agents are ignored.** Hooks from `grok -p`, `muse exec`,
  `agent -p` and other runs nobody types into no longer create sessions: the agent's
  command line is judged by the same rules the shell hook uses.
- **The test suite passes on Windows.** Tests there shared the real home folder
  (Windows takes it from `USERPROFILE`), wrote Windows paths unescaped into JSON, and
  expected Unix paths, file modes and links.

## [0.11.0] - 2026-11-19

### Fixed
- **Claude Code's grace stop is resumed.** On reaching the usage limit, Claude Code
  can now let the turn finish on a short allowance instead of failing it, so no
  limit error or `StopFailure` hook is written: only a note in the transcript
  (`usageLimitNote: "wrap_up"`), and a normal turn end. Continuum took the turn's own
  work for the session moving on and never resumed it. The end of such a turn is now
  a usage-limit stall. Its reset time, which the note doesn't give, is taken from
  another session of the same account that hit the same limit (or filled in when
  one does), with the unknown-reset backoff as the fallback. The wrapper seeing the
  screen change no longer cancels a resume that the transcript or a hook reported:
  Claude Code clears its "Usage limit reached" notice by itself at the reset, which
  dropped the resume minutes before it was due.
- **Sessions that hit a limit while the daemon was stopped are resumed when it
  starts.** A limit older than `catch_up_hours` (12h) was silently dropped, even when
  the session was still open and waiting on it and its reset hadn't come yet, so a
  weekly limit hit during a long stop was never resumed. Now an old limit is kept
  when its session is still open and hasn't moved on (later activity still cancels
  it), and the first scan after a start looks back 8 days for open sessions whose
  transcript ends on a limit (agents without hooks). A dropped old limit is logged
  at debug level.

### Added
- **Letter shortcuts in the interactive menu.** Every menu item can be picked by a
  letter from its label, shown in brackets (`[S]tatus`, `S[c]ope`, `Resume [m]essages`),
  as well as by its number. Letters are case-insensitive and unique within each menu.

## [0.10.2] - 2026-11-14

### Fixed
- **Compact reset durations (`Resets in 3h32m34s.`).** Antigravity CLI and Go-style
  compact durations without spaces between units now parse accurately instead of
  falling back to the 15m/30m unknown-reset backoff.
- **False-positive limit detection on user prompts and status lines.** `Classify`
  ignores interactive user input lines (`> ...`, `❯ ...`, `› ...`) and Continuum's
  own `⏸`/`▶` status log lines; the PTY wrapper clears its screen ring when Enter
  is pressed, checks the bottom 12 lines, and emits activity when a stalled session
  settles with non-limit output.
- **Open and active sessions in `status` and `list`.** `continuum status` and
  `continuum list` now show only currently open sessions and active resumes by
  default (`--all` includes closed sessions and finished resumes). Dormant
  background sessions from `claude agents --json` no longer pretend to be active
  now, wrapped sessions in Rex/multiplexers are no longer listed twice or repeated
  under `Other resumes:`, wrapper rows show their short wrapper ID in the `SESSION`
  column, and recycled OS PIDs no longer mark closed sessions as open.
- **Diagnostic logging and code review hardening.** Added `INFO`/`DEBUG` schedule
  and reconciliation logs, atomic lockfile creation across `scope`/`messages`,
  Windows PTY and process tree fixes, and safe binary replacement during `update`.

## [0.10.0] - 2026-11-13

### Added
- **Agents can control Continuum.** Wherever a command takes a session, `this` means
  the agent session running the command: `continuum exclude this`,
  `continuum message set --session this "…"`, `continuum cancel this`,
  `continuum resume-now this`. `continuum this` shows the session's state, where it
  runs, whether it's covered and the message it would get (`--json` for scripts).
  Continuum finds the session from the variable the agent sets (Claude Code, Grok
  Build, Antigravity), else from the agent's process, wrapper or pane.
- `install` gives Claude Code, Codex and Antigravity a short Continuum skill (Grok
  Build reads Claude's), so you can just ask your agent, for example "don't
  auto-resume this session". `--no-skill` leaves it out; uninstall removes it.
  `continuum agent-guide` prints the same guide for any other agent.

### Changed
- `update` leaves a daemon you stopped with `continuum stop` stopped. The login item
  is refreshed without starting it; it starts at your next login, or with
  `continuum start`.
- The README is short and for users; install details, what runs in the background,
  troubleshooting and agent control moved to [How it works](docs/how-it-works.md).
- `continuum detect` lists agents that read a message the same way together, and
  says when wording means "needs you" (billing, credits, sign-in) even without a
  limit phrase.

### Fixed
Found by testing the whole app by hand, in a sandbox, with real Claude Code, Grok
Build and Antigravity CLI sessions:
- Installing the skill reported "no such file or directory" although it was written.
- The `~/.local/bin/continuum` link the install plan listed wasn't made when that
  folder (on your PATH) didn't exist yet.
- `doctor` listed Grok Build twice.
- `uninstall` said "remove its hooks from …" after removing them, and left an empty
  `skills` folder it had made.
- `continuum message` showed folders as full paths instead of `~/…`.
- Install, update and uninstall output now lines up.

## [0.9.1] - 2026-11-13

A second independent review found the issues fixed below.

### Fixed
- **Typing into the wrong pane.** A pane id is only unique within its server or
  session: tmux's `%3` exists on every tmux server, screen's window 0 and zellij's pane
  0 in every session. The check before typing now also compares the server or session,
  so an agent in the same-numbered pane elsewhere no longer passes for the session's
  own. And a pane taken from Claude Code's session list keeps the tmux server the hooks
  recorded, instead of the default server's pane of the same number.
- A stall seen by both the tmux pane scanner and an agent's hook (Grok Build, and
  others in tmux) could be resumed twice: the scanner recorded the pane without its
  server, so the two never matched. For the same reason a reply that only mentioned a
  limit, or a session you had continued, didn't cancel a resume the scanner scheduled.
- The pane check's "started after the stall" test never worked in locales that write
  dates differently ("Fri 13 Nov" in Australia, German, French, …): `ps` is now asked
  in the C locale.
- A reply that mentioned a limit above its last 8 lines was still taken for a stall
  when the wrapper read it on screen (it reads the last 40). The whole reply counts
  now. A finished turn whose reply mentions limits also counts as activity again, so a
  resume you no longer need is dropped.
- Menus recognisable only across lines ("❯ Yes" above "No", or the cursor on a later
  option) were never detected: the rule for them could not match, as lines were
  checked one at a time. It now matches, and needs a selection marker so a reply that
  answers questions with "Yes" and "No" isn't taken for a menu.
- `continuum disable --keep-running` stopped the daemon anyway when the login item had
  started it (removing the login item stops its job). It is started again on its own.
- On Linux, `continuum stop` lasted past the next login: the start by the systemd user
  unit wasn't recognised as a login.
- On Windows the process tree was empty, so an agent started by another agent wasn't
  recognised, and a session that only inherited Grok's or Cursor's variables was
  reported as theirs.
- Installed from a shell that sets `CLAUDE_CONFIG_DIR`, `CODEX_HOME` or `GROK_HOME`,
  the daemon (started at login without those variables) watched the default folders,
  ran the agents' commands there, and could put hooks into a settings file you don't
  use. `install` and `update` now note the folders in `config.json` (`grok_home` is
  new), and the daemon passes them to the agents' commands.
- `continuum message reset` on a `messages.json` with a typo saved an empty file over
  all your messages. It now leaves the file alone and says so.
- `continuum message set "TEXT" --agent codex` set the default message to "TEXT --agent
  codex". Options after the message are refused.
- `continuum include 1` (or `unchoose`) removed every entry whose session id starts
  with what was typed, and `message reset --session 1` a message of such a session.
  An id prefix needs 4 characters, as elsewhere.
- Dropping a finished `continuum run --choose` from the scope could undo a `continuum
  choose` made at the same moment.
- A daemon starting at the instant `status` or a hook checked for one could exit as if
  another one ran.
- `continuum status` said a stopped daemon starts again at the next login even when
  there is no login item.
- With auto-start off, `update`'s list of changes said it would start the daemon, which
  it doesn't (it only restarts one that is running), and left out removing a login
  item.
- `install -h` didn't mention Grok Build's hook file.

## [0.9.0] - 2026-11-13

### Added
- `continuum disable` turns auto-start off: the login item is removed, hooks no longer
  start the daemon, and the running daemon stops (`--keep-running` leaves it running).
  `update` keeps the choice. `continuum enable` turns auto-start back on (and from
  standalone mode, switches to background mode).
- The interactive menu has "Start, stop or turn off auto-start", showing whether the
  daemon runs and whether it starts by itself.

### Changed
- `continuum status` shows `auto-start` (on at login and when an agent needs it, on
  when an agent needs it, or off) instead of `at login`, and says when you stopped the
  daemon.

## [0.8.0] - 2026-11-13

An independent review of the whole project found the issues fixed below.

### Added
- **Grok Build**: Continuum adds its own hook file (`~/.grok/hooks/continuum.json`),
  reads Grok's list of open sessions, knows Grok's limit and error messages, and
  continues a closed Grok session with `grok --resume`.
- **Antigravity CLI** (`agy`): recognised, wrapped by the shell hook, and its quota
  and capacity messages understood.
- **Cursor CLI**: more of its limit wording, and its billing messages are never retried.
- `continuum status` shows where each session really runs: `Rex (via Continuum)`,
  `iTerm2`, `Ghostty`, … instead of "terminal". Agents with no session list of their own
  (Antigravity, Cursor, Gemini, …) are listed while they run in Continuum's wrapper.
- `scan_tmux_socket` setting: which tmux server the pane scanner watches.

### Fixed
- **Typing into the wrong place.** Before typing into a pane, Continuum now finds the
  agent's own process in it (from the pane id every process there inherits) and checks
  that it's the session's process, in the foreground, and not suspended. If the agent
  quit and a shell, an editor or a new session has the pane, nothing is typed. A
  session's pane is forgotten when the session ends.
- A turn that ended normally with a reply that only *mentioned* a limit or an API error
  could be taken for a stall, and "continue" typed into the session later.
- Grok Build runs Claude Code's hooks, so Grok sessions were recorded as Claude Code
  sessions. Cursor, which can do the same, is recognised too.
- Print-mode and SDK runs (`claude -p`, Agent SDK scripts, `codex exec`, Codex subagent
  threads) and agents started by another agent's tool inherited their parent's pane.
  They're now left alone.
- `resume-now all` also resumed finished jobs: billing stops, cancelled resumes, and
  sessions that had continued by themselves. `all` now means pending resumes only, a
  billing or sign-in stop is never resumed, and a selector must name one session (an
  empty one, or a prefix shorter than 4 characters, matches nothing).
- `continuum stop` didn't hold: the next hook started the daemon again. It now stays
  stopped until `continuum start` or the next login. In standalone mode, `resume-now`
  and `cancel` no longer start a background daemon.
- Running `/usage` or another local command after a limit made Continuum think the
  session had continued, so it was never resumed.
- A weekday reset ("resets Mon 6pm") seen later the same day resolved to the past.
- Two Codex sessions in the same folder could be matched to each other's wrapper.
- The wrapper's menu check could miss a menu that later redraws pushed off the bottom
  of the screen. It now also checks everything shown since you last typed.
- Install, update and uninstall replaced a symlinked `settings.json` or `.zshrc`
  (dotfiles managers) with a regular file. They now write through the link, and keep
  the file's permissions.
- Uninstall gives a shell startup file back byte for byte, even without a final
  newline, and leaves alone a file whose Continuum block is damaged instead of deleting
  lines past it.
- `--purge` deletes only Continuum's own files, and keeps your settings backups if any
  file couldn't be restored.
- Choosing or excluding a folder through a symlink (or `/tmp` on macOS) never matched.
- On Windows: a session Claude Desktop or the Codex app may hold could be copied, and
  `update` failed while the daemon ran.
- Windows notifications could break on a curly quote in the message.
- Smaller fixes: messages from `config.json` or a hand-edited `messages.json` are typed
  as one line too; a message starting with `-` isn't read as an option; Ctrl+C works
  in the interactive menu after "Watch live"; a session waiting on a desktop app no
  longer keeps the computer awake; `diagnose` reports leave custom messages out even at
  debug level; `status` no longer reports another Continuum folder's login item; the
  systemd unit survives paths with spaces or `%`; screen captures stay private; the
  history and leftover wrapper folders no longer grow without bound; a settings backup
  isn't saved again when nothing changed.

### Changed
- Tests no longer run the real `claude` and `codex`. The integration tests use stand-in
  agent programs and their own tmux server, and include the case of an agent that quit.
- `docs/cli.md` no longer ends with three empty sections.

## [0.7.1] - 2026-11-12

### Fixed
- Sessions started before Continuum was installed showed "terminal" as where they
  run, even when they were running in Rex, tmux or another multiplexer. Continuum now
  reads the pane from the agent process's own environment (`REX_BLOCK`, `TMUX_PANE`,
  and so on).
- The same lookup lets Continuum type into those older sessions in place, instead of
  notifying you that it can't reach them.

## [0.7.0] - 2026-11-12

### Added
- `continuum status` lists every open session (and those active in the last 12
  hours), not only stalled ones. For each it shows its state (working, idle, waiting
  for you, usage limit with the resume time, API error, resumed, needs you, not
  resuming, closed), where it runs (tmux, Rex, a terminal, Claude Desktop,
  background), and whether Continuum covers it. `--all` adds closed sessions, and
  `--json` gives the same for scripts.
- `continuum sessions` shows the same table, plus which message each session would
  get. `--json` is supported.

### Changed
- Where a session runs is filled in from the hooks, even when the agent's own
  session list doesn't say.
- The interactive menu's status uses the new view.

## [0.6.0] - 2026-11-12

### Added
- Custom resume messages with `continuum message`: a default, per agent, per folder,
  and per session. The most specific one is used. Each can have a separate message
  for temporary API errors (`--outage`). `{agent}` and `{folder}` are replaced with
  the agent's name and the session's folder. `continuum message preview` shows the
  exact text a session would get.
- Set a session's message as you start it: `CONTINUUM_MESSAGE="…" claude`, or
  `continuum run --message "…"`.
- Interactive mode: `continuum` with no arguments in a terminal (or
  `continuum interactive`) opens a menu for status, sessions (choose, exclude, set a
  message, resume now, cancel), messages, scope, grace, watching live, doctor, logs,
  and install, update or uninstall.

### Changed
- Messages are always typed as one line: line breaks become spaces, so a message is
  never sent half-written.
- Session ids are shortened to 8 characters in listings.

## [0.5.0] - 2026-11-12

### Added
- Standalone mode. `continuum install` asks whether to run in the background (started
  at login) or standalone, where nothing runs in the background. `--background` and
  `--standalone` choose without asking.
- `continuum watch` runs Continuum in the terminal with readable live output. Ctrl+C
  stops it. `--takeover` replaces a running background daemon.
- `continuum logs [-f] [-n LINES] [--hooks]` shows or follows the daemon's log.
- `continuum diagnose [-o FILE]` writes a report for troubleshooting, with personal
  details removed.
- Log levels (`error`, `warn`, `info`, `debug`). Turn on debug with the `"log_level"`
  setting, `--debug`, or `CONTINUUM_DEBUG=1`. At debug level every event, check and
  delivery route is logged, and hooks log to `hooks.log`. Logs rotate at 5 MB.

### Changed
- Log messages are easier to read, for example
  "Claude Code · api · 5e551011 · usage limit · resumes 10:55 (in 2h)".
- `status` and `doctor` show the mode, and whether debug logging is on.

## [0.4.0] - 2026-11-12

First public release.

### Added
- `install`, `update` and `uninstall` list every file and item they will create,
  change or remove, with its location and purpose, and ask before doing anything.
  `--dry-run` shows the list only, and `--yes` skips the question.

### Changed
- `make build` now builds into `dist/` and points `./continuum` at the build.
- The README is shorter and written for users. The details moved to `docs/`.

## [0.3.0] - 2026-11-12

### Added
- `continuum update` applies a new version, keeping the choices you made at install.
- `continuum uninstall --purge` also removes Continuum's folder and the backups of
  your settings files.
- Uninstall checks that nothing is left behind, and puts settings files back exactly
  as they were.
- Sessions that are already open and waiting on a limit when Continuum starts are
  resumed.
- Ghostty support: agents in a plain Ghostty tab are typed into without focusing the
  window.

### Changed
- Hooks do nothing, and cause no errors, if Continuum is deleted without uninstalling.
- The daemon keeps Continuum's hooks up to date by itself.

### Fixed
- Two installs within the same second could overwrite the backup of the original
  settings file.
- A hook of yours whose path contained "continuum" could be mistaken for one of
  Continuum's.

## [0.2.0] - 2026-11-12

### Added
- Claude Desktop and Codex app support. Desktop sessions are never copied while the
  app may still have them open.
- Continuum notices when an agent updates, re-checks everything it relies on, repairs
  its hooks, and tells you if something changed.
- `install` ends with a summary of what's covered. `doctor` reports desktop apps and
  agent updates.

### Changed
- Waiting for a session that's open somewhere Continuum can't type into no longer
  counts as a failed attempt.

## [0.1.0] - 2026-11-12

### Added
- Resumes Claude Code, Codex and about 25 other agents after usage limits and API
  outages, in the same session, without needing window focus.
- Delivery through its own terminal wrapper (applied by a shell hook in any terminal),
  multiplexer panes (tmux, screen, zellij, herdr, Rex, WezTerm, kitty), or the agent's
  own command for closed sessions. It never starts a copy of an open session.
- Keeps the computer awake while a resume is near, so it works with the screen
  locked.
- Resumes all sessions, or only the ones you choose (`scope`, `choose`, `exclude`).
- `grace`: how long to wait for an agent's own auto-resume.
- Safety: never types into menus or approval prompts, and never retries billing or
  sign-in errors.
- Help for every command (`-h`), `doctor`, and docs in `docs/`.

[0.16.0]: ../../releases/tag/v0.16.0
[0.15.0]: ../../releases/tag/v0.15.0
[0.14.2]: ../../releases/tag/v0.14.2
[0.11.0]: ../../releases/tag/v0.11.0
[0.10.2]: ../../releases/tag/v0.10.2
[0.10.0]: ../../releases/tag/v0.10.0
[0.9.1]: ../../releases/tag/v0.9.1
[0.9.0]: ../../releases/tag/v0.9.0
[0.8.0]: ../../releases/tag/v0.8.0
[0.7.1]: ../../releases/tag/v0.7.1
[0.7.0]: ../../releases/tag/v0.7.0
[0.6.0]: ../../releases/tag/v0.6.0
[0.5.0]: ../../releases/tag/v0.5.0
[0.4.0]: ../../releases/tag/v0.4.0
[0.3.0]: ../../commit/ba6abd6
[0.2.0]: ../../commit/f559807
[0.1.0]: ../../commit/097e190

# How Continuum works

The details behind the [README](../README.md): how stalls are found, what is checked before anything is typed, and how Continuum stays safe and compatible.

## How it works

```
  observers                                   daemon                     delivery (first that works)
  ─────────                                   ──────                     ───────────────────────────
  Claude Code hooks (StopFailure, Stop, …)  ┐                            1. continuum run wrapper → PTY
  Claude transcripts  ~/.claude/projects    │   one job per stalled      2. multiplexer pane
  Codex rollouts      ~/.codex/sessions     ├─▶ session: scope, reset ─▶    tmux · screen · zellij · herdr
  Codex hooks (SessionStart, Stop)          │   time, "is it open?",        Rex · WezTerm · kitty
  Grok Build hooks, active_sessions.json    │                            3. terminal app (Ghostty)
  Muse Code hooks, muse sessions --json     │
  Cursor CLI hooks                          │
  wrapper (screen of any wrapped agent)     │   activity check, retries  4. agent commands, same session:
  tmux pane scan (any agent)                ┘                               open background session → claude attach
                                                                            closed session → claude --bg --resume <id>
                                                                                             codex queue --thread <id> --resume
```

Built-in monitoring reads session state and schedules retries without starting model turns. Only a delivered resume prompt and the resulting work use model tokens.

**Detection.** Several independent sources each report a stall on their own, so losing
one doesn't stop Continuum:

- Claude Code writes the error into its transcript (`isApiErrorMessage`,
  `error: "rate_limit"`) and fires a `StopFailure` hook.
- Claude Code's grace stop: on reaching the limit it may instead let the turn finish
  on a short allowance, with a note in the transcript (`usageLimitNote: "wrap_up"`)
  and no error. The end of that turn is the stall; the work it does meanwhile, and its
  `Stop` hook, aren't the session moving on.
- Codex records `usage_limit_exceeded`, plus the exact `resets_at` of the exhausted
  window, in its rollout file. A turn that ends with `rate_limit_exceeded` (for example,
  a provider token-rate limit) uses the transient retry schedule.
- Grok Build fires the same hooks (`StopFailure` with `rate_limit`, `server_error`, …),
  from `~/.grok/hooks/continuum.json`, and lists its open sessions in
  `~/.grok/active_sessions.json`. Grok also runs Claude Code's hooks; Continuum tells
  the two apart by the `GROK_*` variables Grok sets, so a Grok session is never taken
  for a Claude one.
- Muse Code fires Claude Code-style hooks (`StopFailure` with the error and its
  details) from `~/.config/muse/settings.json`, and `muse sessions --json` lists its
  open sessions. Muse runs hooks with a cleaned environment, so the hook reads the
  wrapper id or multiplexer pane from the Muse process itself.
- The Cursor CLI reports sessions starting and ending, and its replies, from
  `~/.cursor/hooks.json`; its limits are read off the screen. Cursor runs Claude
  Code's hooks too; those runs are ignored while Cursor's own is installed (the same
  goes for Grok Build).
- Hooks from runs nobody types into (`grok -p`, `muse exec`, `agent -p`) are ignored:
  the agent's own command line is judged by the same rules the shell hook uses.
- The wrapper and the tmux pane scanner read the bottom of the agent's screen. That's
  how every other agent is covered. A turn that ends normally with a reply that only
  *mentions* a limit ("the client now prints 'usage limit reached'"), anywhere in the
  reply, is not a stall: the `Stop` hook reports the reply, and limit text on screen
  that is part of it is ignored.
- Print-mode and SDK runs (`claude -p`, Agent SDK scripts, `codex exec`, Codex subagent
  threads) and agents started by another agent's tool are left alone. They inherit the
  pane of the session that started them, and nobody types into them.
- The desktop apps write the same transcript and rollout files, so Claude Desktop and
  Codex app sessions are seen too.

**Reset times** come from the exact time when the agent gives one (Codex), or from the
wording: "resets 10am (Australia/Sydney)", "try again at 5:53 PM", "in 2 hours 13
minutes", "in 30s", "resets Nov 14, 6pm", ISO times and weekdays. If no time can be
found, a limit is the account's: Continuum uses the reset another session of the same
account (same config folder) reported for the same limit, or, if none has, learns it
from the next one that does. Failing that, it retries with backoff. Transient errors (529 overloaded, 5xx, dropped
streams and provider token-rate errors) wait 2 minutes before the first resume by default.
Repeated failures back off to 5, 15, 30 and 60 minutes, subject to the attempt limit.

**A banked reset you hold.** Some providers grant limit resets to spend whenever you
choose. When a session hits its weekly limit and the account holds one, Continuum
tells you once, with a notification and a line in `continuum history`, and
`continuum status` shows `banked reset available` on the waiting session. It never
spends one for you. It learns of them from:

- **Codex:** the reset credits `account/rateLimits/read` reports with the account's
  limits (how many, and when the first expires), on the check described below.
- **Claude Code:** the line it shows next to the limit, `/limit-reset to use your ...`
  (`banked_reset_patterns` in the rules), read off the screen of a session running
  under `continuum run`. (Claude's panes are not scanned: its hooks report its limits.)
- **Antigravity CLI:** `N banked resets available` and `Use banked reset & retry` on
  its limit screen, read under `continuum run` or in a tmux pane.

A 5-hour limit is not announced: it resets sooner than a banked reset is worth.

**Limits that come back early.** A limit can be lifted before the reset it announced:
you spend a banked limit reset (Claude: claude.ai Settings > Usage, the Desktop app or
`/limit-reset`; Codex: the usage summary in ChatGPT or the Codex app). Continuum then
moves the account's waiting resumes up to now, instead of leaving them until the
original reset (days away for a weekly limit). The quota can also return early after
a reset applied by the provider. Continuum uses these signals:

- The agent reports a reset used: Claude Code's `Reset used · 1 left`, in any session
  of the account (`limit_reset_patterns` in the rules).
- While local Codex sessions are waiting for a known reset, Continuum checks
  `account/rateLimits/read` through the signed-in Codex CLI about once a minute.
  It first matches the blocked account and quota bucket to the wait, then confirms
  that included usage is available again. The request checks usage without starting
  a model turn. If the account response is unavailable or the reset has already
  happened by the first check, the transcript signal below still applies.
- Another session of the same account (same agent and config folder) gets an answer
  from the model, on the plan, to a request sent after the limit hit:
  - **Claude Code:** its transcript. Answers paid from usage credits
    (`fallback_credit`), Claude Code's own messages and the turn finishing on the grace
    allowance don't count. When the limit was for one family of models ("You've hit
    your Fable limit"), only an answer from that family counts.
  - **Codex:** the plan's limits it records with each answer. Room left in every
    window means the answer was on the plan (answers paid from credits leave them at
    100%), and it must be the same limit (`limit_id`) that was hit.
  - **Grok Build, Muse Code, the Cursor CLI:** a turn their Stop hook reports as ended
    normally, that their prompt-submit hook (`UserPromptSubmit`, Cursor's
    `beforeSubmitPrompt`) says started after the limit hit, in a session Continuum sees
    running in a terminal (Cursor's editor runs the CLI's hooks too). When the agent
    says which model answered (Cursor), it must be the model the limited session used:
    Cursor's Auto still answering after a limit on the premium models doesn't count.
    `stop_hook_answers` in the rules turns this on per agent.

The usual delay and the agent's own grace still apply. If the limit wasn't lifted
after all, the resume hits it again and waits for the reset that message names (or,
if it names none, the reset it was moved up from), and answers in the account's other
sessions (paid some other way) don't move that limit up again before then, even once
that session is continued by hand. Other limits of the account (another model
family's, another Codex `limit_id`) still can be. A reset the agent reports used still does. The old limit notice still on
screen isn't taken for a new limit. For agents that report neither (or if you used a
reset and no other session is running), `continuum resume-now all` continues every
waiting session.

**Before typing**, Continuum checks four things:

1. **Nobody has continued yet.** New activity in the transcript means you or the agent
   resumed it. So does Claude reporting the session busy since after the limit hit.
   The screen changing doesn't count when the transcript or a hook reported the
   stall: Claude Code clears its limit notice by itself when the limit resets.
2. **It's still the conversation that stalled.** If the agent's window has moved on to
   another conversation (`/clear`, `/resume`), Continuum leaves the old one alone.
3. **The pane still runs this session's agent, in front.** Every process in a pane
   carries the pane's id in its environment (`TMUX_PANE`, `REX_BLOCK`, …), and the
   server or session it belongs to (a pane id like `%3` exists on every tmux server).
   Continuum finds the agent's process that way and checks that it's the session's own process
   (or, if none was recorded, one that was already running when the session stalled),
   that it's in the foreground, and that it isn't suspended. If the agent quit and a
   shell, an editor or a new session now has the pane, nothing is typed. Where
   processes can't be checked (Windows, or macOS's own programs, whose environment is
   hidden), it falls back to the pane's foreground program and the agent's own screen
   markers. After a session ends, its pane is forgotten.
4. **No menu or approval prompt is open,** at the bottom of the screen, or (in the
   wrapper) anywhere in what the agent has shown since you last typed. Enter or a typed
   letter could pick an option.
   In testing, Codex showed an "Update available" menu where Enter means *Update now*.
   Grok's folder-trust screen takes a single `y`, and a Claude background session
   showed "Resume this conversation?". Continuum refuses all of these, then uses another
   route or retries later.

## Never a copy, never a new session

Continuum only ever continues the original session:

- **The session is open** in a terminal, pane or the wrapper: Continuum types into it
  there. For a Claude background session (`claude --bg`), it opens the session with
  `claude attach` in a hidden terminal, types, and closes that terminal. The session
  keeps running.
- **The session is closed** (the agent exited, or a background session isn't running):
  Continuum continues it under its own id with `claude --bg --resume <id>`,
  `codex queue --thread <id> --resume` or `grok --resume <id> --single <message>`. It's the same conversation, and nothing else
  has it open, so nothing is copied.
- **The session is closed and its agent isn't open anywhere.** Those commands run the
  session where nobody is looking: Codex's app server keeps working with no window, and
  a resumed turn can spend a whole usage window unseen. So by default Continuum runs
  them only while the agent is open somewhere, its CLI in a terminal or its desktop
  app. Helper processes (an app server, `codex exec`, `claude --print`, a background
  launch) don't count as open. Otherwise the resume is held: `continuum status` shows
  it waiting, it goes ahead within a minute of you opening the agent, and after 24
  hours it is parked as "needs you". A held resume doesn't keep the computer awake.
  `continuum resume-now` continues it right away, and `continuum background on`
  (`background_resumes`) continues closed sessions whatever is open, as before 0.22.
  A session that is open, or still running in the agent's own background service
  (`claude --bg`), is not affected. One that has stopped there is closed like any
  other, and is held.
- **Only an out-of-date copy is open.** The same conversation can be open in two
  processes (resumed again in another pane). Continuum resumes the one its hooks last
  heard from. If that one has closed (or moved on to another conversation) and only an
  older copy that hasn't done anything since is still open, Continuum doesn't type into
  it: the copy's memory of the conversation stops where the other process took over, so
  it would fork the conversation. `continuum status` shows it as an out-of-date copy.
  Close it and Continuum continues the conversation by itself (with the agent's own
  resume command, unless `allow_headless` is off), or type in it yourself to carry on
  from that copy. After 24 hours of waiting it is left to you. This needs hooks that
  name the exact process: Claude Code's always do; for Grok Build and Muse Code it is
  turned on once Continuum has seen, on this computer, that the process their hooks
  report is the one their own session list names (learned again when the agent's
  executable changes). A limit read off a pane's screen, with no session id, is looked
  up when it comes due: Continuum finds which conversation the process in that pane
  holds and treats it as that conversation's resume, with the same checks. It drops it
  if that conversation has its own resume, is open in another process where it
  continued, or started after the limit (a new conversation in the same pane).
- **The resumed turn fails.** If the turn Continuum started (within 15 minutes, before
  it ends any other way) ends on an error that is neither a limit nor an outage (the API
  refused the request, say), Continuum notifies you and `continuum status` shows
  "resumed, but its turn failed" until a later turn ends normally (for up to a day). This
  needs the agent's StopFailure hook (Claude Code, Grok Build, Muse Code), in a session
  typed into: a closed session continued in the background runs without the hooks that
  would report it.
- **It's open somewhere Continuum can't type**, such as an agent started in a plain
  terminal before the shell hook was installed, or a session open in a desktop app.
  Continuum doesn't start a copy. It notifies you, and keeps retrying in case the session
  becomes reachable.

Continuum learns whether a session is open from the agent itself. It uses
`claude agents --json`, the running-session files Claude keeps, Grok Build's
`active_sessions.json`, the process recorded by the hook, and a process scan for the
other agents. On Windows, which doesn't say which folder a process runs in, any running
process of the agent counts as possibly holding the session. If none of these can answer,
Continuum assumes the session is open. Set `"allow_copies": true` to allow the CLI route
anyway.

## Desktop apps

**Claude Desktop.** Claude Desktop runs Claude Code itself (it bundles its own copy).
Desktop sessions write the same transcripts, and load the same user hooks and plugins
from `~/.claude`, so `continuum install` covers them with nothing extra. That was
checked on a real machine: Desktop transcripts record Stop hooks from user-installed
plugins.

Continuum can't type into an app window, so it handles a stalled Desktop session like
this:

- **While Desktop may still hold the session,** Continuum never starts a copy. It
  notifies you once ("send any message there to continue now, or leave it"), then
  checks again every couple of minutes.
- **Once Desktop lets go,** Continuum continues the session by itself under its own id.
  You'll see the continued conversation when you next open it.
- **Knowing when Desktop has let go.** The safe default treats a Desktop session as held
  while the app is running. Continuum also watches Claude's own session list. Once that
  list has shown a Desktop session, Continuum trusts it for that version of Desktop's
  bundled Claude Code, and continues as soon as the session is no longer listed, with no
  need to quit the app. When Desktop updates its bundled Claude Code, Continuum goes
  back to the safe default until it sees a Desktop session in the list again.

**Codex shared app server.** If the terminal route is unavailable, Continuum
can start a turn in the exact thread already loaded by the local server. This
works for the Codex app and CLI sessions connected to that server. For closed
sessions, Continuum can use `codex queue`. If Codex accepts a queued prompt and
reports that it could not reopen the thread, Continuum asks you to open it.
Codex's server is a background service that outlives the app and the CLI, so
both routes wait for Codex itself to be open unless background resumes are on.
The detached `codex exec resume` fallback reports success after it sees a turn
start in the target thread.

**OpenCode.** With a [shared server configured](agents.md#opencode-desktop-and-cli),
Continuum reads final turn errors from the local API. Before resuming it checks that
the same failure is still the latest message, the session is idle, and the inbox
is empty. The original session receives the prompt through the API.

## Waiting for the agent's own resume

Claude Code tries to resume by itself after a reset while it's running, so Continuum
first gives it 5 minutes past the reset. That way the two never both continue the
session. Codex gets 30 seconds. The wait is skipped when the agent says it *won't*
resume (for example "Claude Code exited during the wait…"), or its process is gone.
Change it with one command; sessions already waiting are re-planned straight away:

```sh
continuum grace                  # show the current waits
continuum grace claude 10        # wait 10 minutes
continuum grace claude off       # continue right after the reset
continuum grace claude default   # back to 5 minutes
```

Apart from this wait, Continuum acts `delay_after_reset_seconds` (default 60) after the
reset. That margin allows for rounded reset times and clock differences. A resume
that's too early hits the limit again and is retried after 30 minutes.

## Locked screen, sleep and power

Nothing Continuum does needs the display, so a locked screen doesn't stop it. A
*sleeping* computer runs nothing, though. While a resume is due within
`keep_awake_hours` (default 8), and while a resumed session is still working, Continuum
asks the OS not to idle-sleep:

- macOS: `caffeinate -i -s`
- Linux: `systemd-inhibit --what=idle:sleep`
- Windows: `SetThreadExecutionState`

It releases that as soon as nothing is pending. The login service runs as a normal,
unthrottled background process. Closing a laptop lid on battery still sleeps; resumes
that came due while asleep run as soon as the computer wakes.

## Safety

- **Closed sessions from before installation are never revived.** Sessions that are
  open and stalled are picked up. After the daemon has been off, at most 12 hours
  (`catch_up_hours`) are caught up, except that a session that is still open and
  still waiting on a limit is resumed however long ago it stopped (up to 8 days, past
  a weekly limit). Anything the session did since (you typed in it, cleared it, or
  closed it) means it is left alone.
- **No unsafe typing.** It types only into the session's own agent process: never into
  menus, approval prompts, shells, editors or another session, and it never starts a
  copy of an open session.
- **Billing stops for you.** Billing, credit, spend-cap, sign-in and API-key errors are
  marked **needs you** and never retried, not even by `continuum resume-now`.
- **One stall, one resume,** even when the hook, transcript and screen all report it.
  It never types twice into the same pane for one stall.
- **Limits on retries.** It gives up after 8 attempts (`max_attempts`). When it
  detects a new quota window, the retry count starts over. It schedules resets up to
  `max_wait_hours` away (default 8 days).
- **Dry runs.** `"dry_run": true` logs what would happen without typing or running
  anything. Everything is recorded in `~/.continuum/history.jsonl`; `continuum history`
  shows it in plain words.
- **Hooks can't break an agent.** They take about 4 ms, print nothing, and always exit
  0, even on malformed input.

## What install sets up

Continuum installs under your user account without admin rights.

| What | Where | Why |
|---|---|---|
| The program | `~/.continuum/bin/continuum` | Run by everything below. |
| Command link | `~/.local/bin/continuum` (only if that folder is on your `PATH`) | So `continuum` works in any terminal. |
| Data folder | `~/.continuum/` | Settings (`config.json`, `scope.json`), scheduled resumes, `history.jsonl`, `daemon.log`, and a record of what was installed. |
| Claude Code hooks | `~/.claude/settings.json`: `SessionStart`, `UserPromptSubmit`, `StopFailure`, `Stop`, `SessionEnd` | Claude Code reports stalls, where each session runs, and which process a conversation is being used in. The agent waits for each hook, so they read what they need about processes from the kernel instead of running `ps`, and return in milliseconds (the first run of a newly installed binary can take a fraction of a second while macOS checks it). The only program a hook may start is the daemon, detached, when it isn't running. The prompt-submit hook shows no status line and prints nothing. This also covers Claude Desktop. |
| Codex hooks | `~/.codex/hooks.json`: `SessionStart`, `Stop` | Codex reports where each session runs. |
| Grok Build hooks | `~/.grok/hooks/continuum.json`, a file of Continuum's own: `SessionStart`, `UserPromptSubmit`, `StopFailure`, `Stop`, `SessionEnd` | Grok Build reports stalls, where each session runs, and its process. The prompt-submit hook shows no status line. Grok runs hooks in folders you have trusted. |
| Muse Code hooks | `~/.config/muse/settings.json`: `SessionStart`, `UserPromptSubmit`, `StopFailure`, `Stop`, `SessionEnd` | Muse Code reports stalls, its sessions and its process. The prompt-submit hook shows no status line. |
| Cursor CLI hooks | `~/.cursor/hooks.json`: `sessionStart`, `beforeSubmitPrompt`, `afterAgentResponse`, `stop`, `sessionEnd` | The Cursor CLI reports its sessions, when each turn starts, and its replies. |
| Antigravity CLI hooks | `~/.gemini/config/hooks.json`, under `"continuum"`: `SessionStart`, `PreInvocation`, `Stop` | Antigravity CLI reports when a session starts, runs or hits a limit, and where it runs. |
| Agent skill | `~/.claude/skills/continuum`, `~/.codex/skills/continuum`, `~/.gemini/config/skills/continuum` (for the agents you have) | Lets agents check and control Continuum for their own session (see [below](#agents-controlling-continuum)). Opt in with `install --with-skill`. |
| Shell hook | A marked block in `~/.zshrc`, `~/.bashrc` or fish's `conf.d/continuum.fish` | Runs interactive `claude`, `codex` and other installed agents under the wrapper, so Continuum can type into them. |
| Login item (background mode only) | macOS: `~/Library/LaunchAgents/dev.continuum.daemon.plist`. Linux: `~/.config/systemd/user/continuum.service`. Windows: scheduled task "Continuum". | Starts the background daemon when you log in. |
| Backups | `<file>.continuum-backup-<date-time>` next to each file it changes | Your file as it was before Continuum touched it. |

Each hook is one line that runs the program by its full path, for example
`/bin/sh -c '"/Users/you/.continuum/bin/continuum" hook claude 2>/dev/null || true'`.
Your other settings and hooks are left alone. `continuum uninstall` removes
all of this, and `--purge` also removes the data folder and the backups.

## What runs in the background

In standalone mode, nothing does: the work happens while `continuum watch` is open, and
hooks only queue events for it. In background mode:

- **One daemon**, `continuum daemon`, started at login. It uses about 25 MB of memory
  and well under 1% of one CPU core. It:
  - collects events from hooks every 5 seconds;
  - reads new lines of the agents' session files every 10 seconds;
  - looks at tmux panes running other agents every 15 seconds;
  - checks the hooks are intact, and whether an agent was updated, every 10 minutes.

  It types or runs anything only when a resume is due.
- **Hooks**, run by Claude Code, Codex, Grok Build, Muse Code, the Cursor CLI and Antigravity CLI on session events. Each takes a few
  milliseconds, drops a small event file in `~/.continuum/spool/`, and starts the
  daemon if it isn't running.
- **The wrapper**, around each agent started from your shell: two small processes,
  `continuum run` and `continuum __pty-helper`, which pass everything through. They
  exit when the agent does.
- **Keep-awake**, only while a resume is less than 8 hours away or a resumed session is
  still working. On macOS it's a `caffeinate` process, on Linux `systemd-inhibit`, and
  on Windows a system flag. It's released as soon as nothing is pending.

Check on it with `continuum status`, `continuum list` and `continuum logs -f`.

## Agents controlling Continuum

Agents run Continuum through their shell tool. Wherever a command takes a session,
`this` means the agent's own session:

```sh
continuum this                    # this session: state, where it runs, its message
continuum exclude this            # don't auto-resume it (include this: undo)
continuum message set --session this "Re-run the failing tests, then continue."
continuum cancel this             # cancel its scheduled resume
continuum resume-now this         # resume it now
```

Continuum finds the session from the variable the agent sets for its commands
(Claude Code's `CLAUDE_CODE_SESSION_ID`, Grok Build's `GROK_SESSION_ID`,
Muse Code's `MUSE_SESSION_ID`, Antigravity's `ANTIGRAVITY_CONVERSATION_ID`), else from the agent's process, or the
wrapper or pane it runs in, matched against what its hooks reported. Run outside an
agent, `this` is an error.

`install --with-skill` gives agents that read skills a short Continuum skill, so you can simply ask
("don't auto-resume this session", "when you resume, re-run the tests first"):
`~/.claude/skills/continuum` (Claude Code, and Grok Build, Muse Code, the Cursor CLI
and opencode, which read Claude's skills),
`~/.codex/skills/continuum` and `~/.gemini/config/skills/continuum` (Antigravity).
New installs omit the skill by default to avoid adding its description to agent context.
Use `continuum update --no-skill` to remove a previously installed Continuum skill. `continuum agent-guide` prints the same guide for
any other agent.

## Sending a session a message

`continuum send SESSION "TEXT"` types TEXT into the session as a new prompt,
now. It runs the delivery itself (no daemon needed) and uses the same routes and
checks as a resume. It types only into the session's own agent, never into a
shell, or into a menu or approval prompt that Continuum recognises (the
`blocking_patterns` in the rules: numbered menus, "Enter to confirm · Esc to
exit" footers and the like). It never starts a second copy of an open
session. On top of those checks, it waits until the session is free:

- **In Continuum's wrapper,** the agent's screen must show no working indicator
  (`esc to interrupt` and the like, `busy_patterns` in the rules) and must have
  been still for 1.5 seconds. A draft in the input box is set aside while the
  message is typed and put back after (never sent, whatever `draft_handling`
  says for resumes); the wrapper sees every key, so it can do this safely.
- **In a multiplexer pane,** the same, read with two captures 1.2 seconds apart.
  The input box must also be empty or show only the agent's placeholder
  (`input_placeholders` in the rules, such as Claude Code's `Try "…"`); a draft,
  or a screen where Continuum can't find the input box, holds the message.
- **In the Codex app server** (and the Codex app), the thread must be idle, not
  `active`.
- **In a terminal app** (Ghostty), only once the agent reports the session idle;
  Continuum can't read that window's screen.
- **A session the agent reports busy** (Claude Code's background service and
  session list) waits, whatever the route.
- **A closed session** is continued with the agent's own resume command, as
  `continuum resume-now` does, when you send the message; an agent's message
  doesn't wake a closed session unless background resumes are on. An ended
  session is found by its full id or 8+ characters of it, if Continuum recorded
  it.

While the session is busy, `send` tries again every 2 seconds, up to
`--timeout` (10 minutes). One message is typed into a session at a time, so
two sent at once never run together into one prompt. A session waiting to
resume after a usage limit or an API error is refused: the message would stop
the same way.

The reply is read from the best source the agent has:

1. **Its Stop hook.** Continuum's hooks record the reply (`last_assistant_message`,
   Cursor's `afterAgentResponse`) for each message still waiting on that
   session, in `~/.continuum/sends`. With agents whose prompt hook reports the
   prompt (Claude Code, the Cursor CLI), a turn is the message's own only after
   that hook has shown the message, so a turn already running when it was sent
   is never taken for its reply. With the others, a prompt submitted after the
   message's own ends the wait on the hook. A message to a closed session runs
   the agent in print mode, which Continuum's hooks otherwise ignore; its reply
   is still recorded.
2. **Its transcript** (Claude Code, Codex), from where it was when the message
   was typed: the turn that starts with the message, up to its end. Where the
   prompt hook can't show which turn is the message's (Codex), the transcript's
   reply wins over the hook's.
3. **Its screen,** for an agent in Continuum's wrapper or a multiplexer pane:
   the rows between the message's echo and the input box (or the next prompt),
   once the screen is still and shows no working indicator. It is what fits on
   the screen, so a long reply can be cut short; when the echo has scrolled away
   it is marked partial. The wrapper reads it whenever the turn ends; a pane is
   read only while `send --wait` or `continuum sent` runs.

If the turn ends on a usage limit or an API error, the reply is that error.
Messages and replies are kept for a day, readable only by you; history
records each send without its text.

**Agents sending messages.** `send` run by an agent needs
`continuum agent-send on`, for every session or for the ones named, and only
a person can turn it on. Continuum tells an agent by the same means as `this`
(the agent's process above the command), else by the variables agents give the
commands they run (`CLAUDE_CODE_SESSION_ID`, `CLAUDECODE`, a running wrapper's
`CONTINUUM_WRAPPER_ID`, ...). The message starts with a note:
`[Message from Codex session 019a0000 in web, sent with Continuum. Your reply goes back to it.]`.
Two sessions can exchange at most 10 messages in 30 minutes, and one session
receives at most 30 from agents in an hour. An agent can't send to itself.
These rules guard against mistakes and agents keeping each other busy; they
aren't a security boundary, since an agent that runs commands as you can do
what you can.

## Troubleshooting

```sh
continuum doctor                   # checks everything and says what to fix
continuum history                  # what happened, in plain words: limits, resumes, problems
continuum history api-server       # one session's or folder's story
continuum debug on                 # log why, not only what (`off` to stop)
continuum logs -f                  # follow the background daemon's log
continuum logs --wrapper           # what was typed into each terminal, or why not
continuum diagnose -o report.md    # a report for a bug report, personal details removed
```

There are two records, for two readers:

- **History is for people.** `continuum history` lists each limit a session hit, when
  its resume was planned, how it was delivered, and anything skipped, retried, given up
  on or waiting for you, with the reason. Name a session or folder to follow one
  session, or add `--since yesterday`.
- **Logs are for troubleshooting.** `daemon.log` records what the daemon did. After
  `continuum debug on` it also records why: every event, every check, and every delivery
  route tried. `wrapper.log` has one line for each resume typed into a terminal, or
  declined, with the reason; with debug on, also the limits each wrapper saw and what
  each decision was based on (whether text was typed, whether the input box was found,
  never the text itself). Hooks log one line per call to `hooks.log` while debug is on.
  With debug on, `daemon.log` quotes the screen lines its decisions rest on, so read a
  report before sharing it.

`continuum debug on` applies within seconds to the running daemon, to sessions that are
already open and to hooks; nothing needs restarting, and `continuum debug` shows the
state and where each log is. `daemon.log` rotates at 5 MB, the others at 2 MB.
`continuum watch --debug` shows the same decisions live in a terminal.

To report a problem: `continuum debug on`, let it happen again, then
`continuum diagnose -o report.md`. The report ends with the last lines of each log.

## Staying compatible with agent updates

Nothing can promise that a future agent release won't change something. Continuum is
built so most changes are absorbed, and the rest are visible and quick to fix:

- **Stable interfaces first.** Documented hooks, documented CLI flags (`--resume`,
  `--bg`, `claude agents --json`, `codex queue`), and the session files the agents
  already keep. Screen reading is a fallback for those two, and the main source only
  for agents that offer nothing else.
- **Wording, flags and commands are data.** Every message pattern, CLI flag, menu
  pattern and multiplexer command lives in
  [`default_rules.json`](../internal/rules/default_rules.json). Override any of it in
  `~/.continuum/rules.json` without rebuilding (`continuum rules --defaults` prints a
  starting point). A broken override is reported, and the built-in rules keep working.
- **Capability probing.** Before using an agent command, Continuum checks the installed
  agent's `--help` for the flags it needs. If a release drops `--bg`, it falls back to
  the next command instead of failing.
- **Lenient parsing.** Unknown fields in hooks, transcripts and session lists are
  ignored, and missing ones are tolerated.
- **Updates are noticed and handled automatically.** When an agent updates (its
  executable changes), the daemon re-checks everything it relies on. That covers its
  hooks, its resume commands, and whether it still reports its open sessions. If an
  update removed Continuum's hooks, the daemon re-adds them, keeping every other
  setting, and tells you. If something can't be repaired, it switches to the safe
  behaviour (only typing into terminals, never starting a copy) and tells you once,
  in plain words.
- **Desktop app updates too.** What Continuum learns about a desktop app is tied to the
  app's version, and re-checked when the app updates.
- **Unknown means careful.** When an update removes a field Continuum reads (for example
  where a session was started), Continuum assumes the cautious answer rather than the
  convenient one.
- **Drift shows up.** `continuum doctor` re-checks real limit messages against the
  rules, checks which resume commands the installed agents still support, the hooks,
  the desktop apps, and the result of the last update check.


# Command reference

Generated from `continuum <command> -h` by `make docs`. Every command also
prints this help itself with `-h` or `--help`.

```text
continuum - work never loses its momentum

Keeps AI coding agents (Claude Code, Codex, Grok Build, Muse Code, Cursor CLI,
opencode, Gemini CLI, Antigravity, Aider and more) working through usage limits and API outages. When an agent
stalls, Continuum waits for the limit to reset and continues the same session,
in place: never a copy, never a new session. Works in any terminal, with the
window unfocused or the screen locked.

Usage:
  continuum                     the interactive menu (in a terminal)
  continuum <command> [options] [arguments]
  continuum <command> -h        help for a command

Set up:
  install      Hook Continuum into your agents, shell and login items
  update       Apply this version: refresh hooks, shell hook and login item
  uninstall    Remove everything Continuum added
  doctor       Check agents, hooks, terminals and rules
  diagnose     Write a report for troubleshooting or a bug report
  debug        Turn detailed logs on or off, and show where the logs are
  interactive  A menu for everything Continuum does
  status       Show the daemon, hooks, open sessions and pending resumes
  version      Print the version

Sessions and resumes:
  sessions     List sessions with their state, and which message each gets
  list         Show scheduled and recent resumes
  history      What Continuum did, in plain words: limits, resumes, problems
  cancel       Cancel pending or parked resumes
  dismiss      Remove closed sessions from the status list
  resume-now   Resume now instead of waiting for the reset
  recover      Retry a Codex resume that an older Continuum marked delivered

Messages:
  send         Type a message into a session now, and get its reply
  sent         Show messages sent and their replies
  agent-send   Which sessions accept messages from other agents

All or chosen sessions:
  agents       Which coding agents Continuum covers: all, or only the ones you pick
  scope        Resume every session, or only the ones you choose
  choose       Choose sessions to resume (scope "chosen")
  unchoose     Remove sessions from the chosen list
  exclude      Never resume these sessions, whatever the scope
  include      Undo exclude

Tuning:
  grace        How long to let an agent resume by itself first
  closed       Track and resume closed sessions, or only open ones
  background   Resume closed sessions with nothing open, or wait for the agent
  draft        What to do with existing text in the chat input box on resume
  message      What Continuum types to continue a session
  detect       Show what Continuum makes of a message
  rules        Print the effective rules

Running agents:
  run          Run an agent under Continuum's terminal wrapper
  shell-init   Print the shell functions that wrap installed agents

Background daemon:
  watch        Run Continuum in this terminal, showing what it does
  logs         Show or follow what the background daemon is doing
  start        Start the background daemon
  stop         Stop Continuum: the daemon, and typing into any session
  disable      Turn auto-start off: nothing starts the daemon by itself
  enable       Turn auto-start back on (at login, and whenever an agent needs it)
  daemon       Run the daemon in the foreground (for debugging)

For agents:
  this         The agent session running this command: its state and settings
  agent-guide  Print a short guide for agents on controlling Continuum

Getting started:
  continuum install --dry-run     see what install would change
  continuum install               set everything up
  continuum doctor                check it

Files live in ~/.continuum (set CONTINUUM_HOME to move them): config.json,
scope.json, rules.json (overrides), history.jsonl (continuum history),
daemon.log (continuum logs; continuum debug lists every log).
Documentation: README.md, and docs/ in the source repository.
```

## install

```text
continuum install - Hook Continuum into your agents, shell and login items

Usage:
  continuum install [options]

  First shows every file and item it will create or change, where it is and
  what it is for, and asks you to confirm (default: no). --dry-run shows the
  list and stops; --yes skips the question (needed when there is no terminal to
  ask in, e.g. in scripts).

  Sets Continuum up so it works on its own from now on:

    1. Copies this binary to ~/.continuum/bin/continuum (and links it into
       ~/.local/bin when that folder is on your PATH).
    2. Adds hooks to ~/.claude/settings.json, ~/.codex/hooks.json,
       ~/.grok/hooks/continuum.json, ~/.config/muse/settings.json,
       ~/.cursor/hooks.json and ~/.gemini/config/hooks.json so Claude Code,
       Codex, Grok Build, Muse Code, the Cursor CLI and Antigravity CLI report
       stalls and where they run (only for agents you have, and only for those
       --agents names). Every other setting is kept, and a timestamped backup
       is saved first.
    3. Adds a marked block to your shell startup file (~/.zshrc, ~/.bashrc, fish
       conf.d) that runs interactive agents (claude, codex, gemini, opencode, ...)
       under Continuum, so it can type into them in any terminal.
    4. Starts the daemon at login (launchd on macOS, a systemd user unit on
       Linux, a scheduled task on Windows).

  Running it again updates everything in place. `continuum uninstall` reverses it.
  Limits that happened before installing are never resumed. Every agent is
  covered unless you pass --agents; `continuum agents` changes that any time.

Options:
  --agents AGENTS        Comma-separated AGENTS Continuum covers, e.g. claude or
                         claude,codex; it leaves every other agent alone: no
                         hooks, no shell hook, no resumes (default: every agent;
                         `continuum agents` changes it later).
  --background           Run in the background, started at login (the default;
                         skips the question).
  --dry-run              Show what would change, and change nothing.
  --no-copy              Use this binary where it is instead of copying it to
                         ~/.continuum/bin.
  --no-service           Do not add the login item; the daemon is started now
                         but not at the next login.
  --no-shell             Do not add the shell hook. Without it, agents in plain
                         terminals (no tmux etc.) can only be resumed if started
                         with `continuum run`.
  --no-skill             Remove Continuum's installed agent skill. Monitoring
                         and auto-resume work without it.
  --only AGENTS          Comma-separated AGENTS to add hooks for, e.g.
                         claude,codex (default: every installed agent that has
                         hooks).
  --standalone           Don't run in the background: no login item, and hooks
                         never start a daemon. Continuum works while `continuum
                         watch` is open in a terminal.
  --with-skill           Install the optional agent skill. Agents can include
                         its description in their model context.
  -y                     Same as --yes.
  --yes                  Don't ask for confirmation; go ahead (for scripts).
                         Also -y.
  -h, --help             Show this help.

Examples:
  continuum install --dry-run
  continuum install
  continuum install --agents claude
  continuum install --no-shell --only claude
  continuum install --yes
```

## update

```text
continuum update - Apply this version: refresh hooks, shell hook and login item

Usage:
  continuum update [options]

  Re-applies your install with the choices you made then (shell hook, login
  item, which agents), using the binary you run it from. Like install, it first
  lists everything it will change and asks you to confirm (--yes to skip). Use it after building
  or downloading a new version:

    git pull && bin=$(make -s build) && "$bin" update

  (`make build` prints the path of the binary it built.)

  It copies the new binary into place, rewrites Continuum's hooks in the
  agents' settings files in the current format (removing any an older version
  added that this one no longer uses), refreshes the shell hook and login item,
  and restarts the daemon on the new binary. Your settings, scope and history
  are kept.

  The daemon also keeps the hooks current by itself: if an agent update
  removes them, or they point at an old location, it rewrites them and tells
  you.

Options:
  --dry-run              Show what would change, and change nothing.
  --no-skill             Remove Continuum's installed agent skill. Monitoring
                         and auto-resume work without it.
  --with-skill           Install the optional agent skill. Agents can include
                         its description in their model context.
  -y                     Same as --yes.
  --yes                  Don't ask for confirmation; go ahead (for scripts).
                         Also -y.
  -h, --help             Show this help.

Examples:
  continuum update --dry-run
  continuum update --yes
  ./continuum-darwin-arm64 update
  bin=$(make -s build) && "$bin" update
```

## uninstall

```text
continuum uninstall - Remove everything Continuum added

Usage:
  continuum uninstall [options]

  First lists everything it will remove, change or keep, where it is and
  what it was for, and asks you to confirm (default: no; --yes to skip).

  Removes, in this order: the login item and the running daemon; Continuum's
  hooks from every event in the agents' settings files (any version's, keeping
  all of yours; the files go back to their original bytes); the shell hook
  block from every shell startup file; the ~/.local/bin link. Then it checks
  that nothing is left and says so.

  Without --purge, ~/.continuum is kept (settings, scope, history), so a later
  install picks up where you left off. With --purge it is deleted too, along
  with the backups Continuum saved of your settings files.

  Agent sessions running under Continuum at the time keep working normally.
  A terminal opened before keeps the shell hook until it closes, but runs its
  agents on their own, not under Continuum; install again to undo that.
  And if Continuum is ever deleted without uninstalling, its hooks stay
  harmless: they do nothing, silently, until removed.

Options:
  --dry-run              Show what would change, and change nothing.
  --purge                Also delete ~/.continuum (the binary, settings, scope,
                         history, logs) and the backups Continuum saved of your
                         settings files. Without it, those are kept so a later
                         install picks up where you left off.
  -y                     Same as --yes.
  --yes                  Don't ask for confirmation; go ahead (for scripts).
                         Also -y.
  -h, --help             Show this help.

Examples:
  continuum uninstall --dry-run
  continuum uninstall
  continuum uninstall --purge
  continuum uninstall --purge --yes
```

## doctor

```text
continuum doctor - Check agents, hooks, terminals and rules

Usage:
  continuum doctor

  Runs a full self-check and says what to fix:
    - the rules still recognise every known limit message,
    - each installed agent: version, hooks, which resume routes it supports, and
      whether Continuum can tell which of its sessions are open,
    - multiplexers and the shell hook,
    - scope, keep-awake and the no-copy guarantee.
  Run it after updating an agent. Exits 1 if something needs fixing.

Options:
  -h, --help             Show this help.
```

## diagnose

```text
continuum diagnose - Write a report for troubleshooting or a bug report

Usage:
  continuum diagnose [options]

  Collects what is needed to understand a problem: version and OS, install and
  mode, settings, each agent's version, hooks and resume commands, desktop and
  terminal apps, update checks, recent resumes and the end of the logs.

  Personal details are removed: your home folder becomes ~, your user name
  <user>, session ids their first 8 characters; your resume prompts are left
  out. The logs quote the limit and error messages agents showed and, with
  debug logging on, other lines from their screens. Read it before sharing.

  The report ends with the last lines of each log: daemon.log, wrapper.log,
  hooks.log, and daemon.stderr.log if the daemon ever crashed. For more detail
  in them first, run `continuum debug on`, let the problem happen again, then run
  diagnose (and `continuum debug off`).

Options:
  --lines LINES          How many of the last log LINES to include. (default
                         150)
  -o FILE                Write the report to FILE instead of printing it.
  -h, --help             Show this help.

Examples:
  continuum diagnose
  continuum diagnose -o continuum-report.md
```

## debug

```text
continuum debug - Turn detailed logs on or off, and show where the logs are

Usage:
  continuum debug [on|off]

  Without an argument, says whether debug logging is on and lists Continuum's
  logs with what each is for.

    on    also log why, not only what: every event the daemon receives, every
          check and delivery route it tries (daemon.log); the limits each
          terminal's wrapper saw and what each resume decision was based on
          (wrapper.log); one line per agent hook call (hooks.log)
    off   back to the normal log: what Continuum did

  The daemon, sessions that are already open and hooks follow the setting
  within seconds; nothing needs restarting. It is "log_level" in config.json.
  The logs rotate (daemon.log at 5 MB, the others at 2 MB), so leaving debug on
  cannot fill the disk.

  wrapper.log records decisions as sizes and flags, never the text on screen.
  With debug on, daemon.log quotes the lines of an agent's screen its decisions
  rest on: a limit or error message, sometimes the line in the input box. Read
  a report before you share it.

Options:
  -h, --help             Show this help.

Examples:
  continuum debug
  continuum debug on
  continuum logs -f
  continuum diagnose -o report.md
  continuum debug off
```

## interactive

```text
continuum interactive - A menu for everything Continuum does

Usage:
  continuum interactive
  (also: menu, i)

  Opens a menu: status, sessions (choose, exclude, set a resume message,
  resume now, cancel), resume messages, scope, grace, watching live, doctor,
  history, the log, and install, update or uninstall. Pick an item by its number or by
  the letter shown in brackets ([s]tatus, s[c]ope, ...). Running `continuum`
  with no arguments in a terminal opens it too.

Options:
  -h, --help             Show this help.
```

## status

```text
continuum status - Show the daemon, hooks, open sessions and pending resumes

Usage:
  continuum status [options]

  Shows confirmed open conversations and pending resumes. A running terminal
  whose conversation is still unknown appears in a separate table. Use --all
  to see recent closed sessions and parked resumes that need your attention.

    STATE    what it is doing: working, idle, waiting for you (a menu or
             prompt is open), usage limit · resumes 10:55 (in 2h),
             API error · retrying, resumed 10:55 by Continuum, needs you
             (billing, sign-in), not resuming (excluded or not chosen),
             closed, closed · usage limit (continued with the agent's own
             resume command once its agent is open, or in the background with
             `continuum background on`; "reopen it to continue" when it has
             none), limit reset · waiting for you to open the agent, banked reset
             available (a weekly limit the account could lift now), another copy (the same conversation is open in a second
             process; Continuum resumes the one its hooks last heard from),
             out-of-date copy (that process has closed or moved on and only an
             older copy is open: Continuum won't type into it, and continues
             the conversation once you close it)
    WHERE    where it runs: tmux, Rex, iTerm2, Claude Desktop, background...
             "(via Continuum)": through Continuum's wrapper
    COVERED  whether Continuum will resume it (see `continuum scope`)

  New sessions appear by themselves within seconds of starting; nothing needs
  registering. Agents that report their own state (Claude Code) show working
  or idle; for others the state comes from their recent activity.

  --json prints one object per row. A terminal without a confirmed conversation
  has an empty "session_id", "open": false, and its terminal ID in "wrapper".
  Its state is "wrapper" unless a resume job supplies the state.
  Session states include working, idle,
  waiting, limit, outage, resumed, needs_you, not_resuming, active, closed,
  not_running, copy (another process holding the same conversation; it has
  "copy": true and its "pid"), stale_copy (only an out-of-date copy is open).

Options:
  --all                  Also list sessions closed in the last 3 days (default:
                         only open sessions and pending resumes).
  --json                 Print the sessions as JSON (for scripts and other
                         apps).
  -h, --help             Show this help.

Examples:
  continuum status
  continuum status --all
  continuum status --json
```

## version

```text
continuum version - Print the version

Usage:
  continuum version

Options:
  -h, --help             Show this help.
```

## sessions

```text
continuum sessions - List sessions with their state, and which message each gets

Usage:
  continuum sessions [options]

  Lists the agent sessions that are open now (from the agents themselves) and
  those seen recently, with their ids, names, state and folder, and whether the
  current scope covers them. Use the ID or NAME with choose, exclude, cancel.

Options:
  --all                  Include sessions closed in the last 3 days even when
                         closed-session tracking is off.
  --json                 Print JSON (for scripts and other apps).
  -h, --help             Show this help.
```

## list

```text
continuum list - Show scheduled and recent resumes

Usage:
  continuum list [options]
  (also: ls, jobs)

  Shows every resume Continuum is waiting to do (when, and where it will type)
  and recent resumes for open sessions. Use --all to see parked resumes whose
  session is closed or unconfirmed. States:
    pending      waiting for the reset
    delivered    resumed
    skipped      the session continued without Continuum, or moved on
    not_chosen   outside the scope (choose it to resume it)
    needs_user   automatic retries stopped. See the result for the reason.
                 Cancel the ID to clear it, or check the session yourself.
    failed       gave up: max_attempts tries failed, or the session closed and
                 Continuum has no way to continue it
    cancelled    you cancelled it

Options:
  --all                  Include finished resumes for closed sessions (default:
                         active resumes and open sessions).
  --json                 Print JSON instead of a table (for scripts and other
                         apps).
  -h, --help             Show this help.

Examples:
  continuum list
  continuum list --all --json
```

## history

```text
continuum history - What Continuum did, in plain words: limits, resumes, problems

Usage:
  continuum history [options] [SESSION|FOLDER|this]

  A timeline for reading: each limit a session hit and when its resume was
  planned, each resume and how it was delivered, limits that came back early,
  and everything that was skipped, retried, given up on or needs you, with the
  reason. The latest 30 events are shown, oldest first, grouped by day.

    ⏸  a session stalled; a resume is planned     ▶  resumed
    ⏩  the limit came back before its reset       ↻  retrying
    ✋  needs you (the reason follows)             ✕  gave up
    …  waiting for the session to be reachable    ·  not resumed, cancelled
                                                     or out of scope

  Name a session (its id or the first 4+ characters), a folder, or `this` to
  see one session's story. An agent reports the same limit many times; those
  repeats are left out here, and a stop that is reported again within six
  hours shows once.

  This is the record for people. For troubleshooting, `continuum logs` shows what
  the daemon did and why (see `continuum debug`). --json prints the stored records
  (~/.continuum/history.jsonl, kept up to 5 MB plus one older file).

Arguments:
  SESSION    a session id or its first 4+ characters, optionally agent:ID
  FOLDER     a folder name (api-server) or path (., ~/src/api-server)
  this       the agent session running this command (for agents)

Options:
  --agent AGENT          Only this AGENT's sessions: claude, codex, ...
  --all                  Show everything on record, not only the latest events.
  --json                 Print the records as they are stored, one JSON object
                         per line, repeats included (for scripts). The same
                         options choose which.
  -n EVENTS              Show the latest EVENTS only. Without it: the latest 30,
                         or with --since everything since then. (default 30)
  --since WHEN           Only events since WHEN: a time span (90m, 12h, 3d, 1w),
                         today, yesterday, or a date (2026-12-01).
  -h, --help             Show this help.

Examples:
  continuum history
  continuum history --since yesterday
  continuum history api-server
  continuum history 4f2c1d9e -n 100
  continuum history --agent codex --since 1w
  continuum history --all --json
```

## cancel

```text
continuum cancel - Cancel pending or parked resumes

Usage:
  continuum cancel ID [ID ...] | all

  Name one or more resumes to cancel, including ones marked needs_user.
  Cancelled resumes remain in `continuum list --all` and `continuum history`.
  The agent conversation is kept. Use all to cancel every pending retry.

Arguments:
  ID         a resume from `continuum list`, a session id, or its first 4+ characters (it must name one session)
  this       the agent session running this command (for agents)
  all        every pending resume

Options:
  -h, --help             Show this help.

Examples:
  continuum cancel claude:4f2c1d9e
  continuum cancel codex:1a2b3c4d codex:8e7f6a5b
  continuum cancel this
  continuum cancel all
```

## dismiss

```text
continuum dismiss - Remove closed sessions from the status list

Usage:
  continuum dismiss ID|closed

  Drops closed sessions from `continuum status`. A closed session that still has a
  resume waiting, including one parked as "needs you", is left alone from then
  on: Continuum will not resume it. Open sessions are kept.

    continuum dismiss 01a224c5    one closed session
    continuum dismiss closed      every closed session in the status list

  To track and resume only open sessions from now on, use `continuum closed off`.
  That also drops a resume as soon as its session closes. `continuum closed on`
  restores the default, which keeps closed sessions queued.

Arguments:
  ID         a session id, or its first 4+ characters (it must name one closed session)
  closed     every closed session in `continuum status`

Options:
  -h, --help             Show this help.

Examples:
  continuum dismiss 01a224c5
  continuum dismiss closed
```

## resume-now

```text
continuum resume-now - Resume now instead of waiting for the reset

Usage:
  continuum resume-now ID|all
  (also: now)

  Useful when you bought extra usage or the limit was lifted early. The usual
  safety checks (still stalled, no menu open, never a copy) still apply. Naming a
  session also retries one that finished (resumed, skipped, cancelled, failed);
  `all` covers pending resumes only. A billing or sign-in stop is never resumed.

Arguments:
  ID         a resume from `continuum list`, a session id, or its first 4+ characters (it must name one session)
  this       the agent session running this command (for agents)
  all        every pending resume

Options:
  -h, --help             Show this help.
```

## recover

```text
continuum recover - Retry a Codex resume that an older Continuum marked delivered

Usage:
  continuum recover CODEX_THREAD_ID|all

  Use when an older Continuum marked a detached Codex launch as delivered.
  Continuum checks the thread transcript for a new turn before retrying.
  Use `all` to check and retry every eligible Codex thread. Find full thread IDs
  with `continuum list --all --json`.

Options:
  -h, --help             Show this help.
```

## send

```text
continuum send - Type a message into a session now, and get its reply

Usage:
  continuum send [options] SESSION TEXT|-

  Types TEXT into SESSION as a new prompt, now, through the same routes a
  resume uses: Continuum's wrapper, the multiplexer pane (tmux, Rex, zellij,
  ...), the Codex app server (which also reaches the Codex app), or the agent's
  own command when the session is closed. It never types into a shell, or into
  a menu or approval prompt it recognises. While the session is working on a
  turn, or its input box holds a draft or a menu, it waits until the session is
  free (up to --timeout). TEXT is typed on one line (line breaks become spaces),
  at most 4000 characters; - reads it from standard input.

  SESSION is a session id (or its first 4+ characters), its full name, agent:id,
  a wrapper from `continuum sessions` (wrapper:ID), or a folder with one open
  session in it.

  The reply is read from the agent's Stop hook (Claude Code, Codex, Grok Build,
  Muse Code, the Cursor CLI, Antigravity CLI), else its transcript (Claude Code,
  Codex), else its screen (any agent in Continuum's wrapper or a multiplexer
  pane: what the screen shows, so a long reply may be cut; a pane is read only
  while send --wait or sent runs). --wait prints it when the turn ends;
  otherwise `continuum sent ID` prints it later.

  An agent can send too, through its shell tool, once the user allows it with
  `continuum agent-send on` (only a person can). Its message starts with a
  note saying which session sent it, and two sessions can send each other at
  most 10 messages in 30 minutes, so agents can't keep each other busy. An
  agent's message doesn't resume a closed session in the background.

  Exit status: 0 sent (and, with --wait, replied); 3 sent but no reply before
  --timeout; 1 not sent, or the turn ended on an error.

Arguments:
  SESSION    id, first 4+ characters, full name, agent:id, wrapper:ID, or a folder
  TEXT       the message (several words are joined); - reads standard input

Options:
  --dry-run              Show how the message would be typed, without typing it.
  --json                 Print the result as JSON.
  --timeout DURATION     How long to wait for the session to be free and, with
                         --wait, for its reply. (default 10m0s)
  --wait                 Wait for the reply and print it.
  -h, --help             Show this help.

Examples:
  continuum send api-refactor "Run the tests and tell me what fails."
  continuum send 1a2b3c4d --wait "What are you working on? One line."
  continuum send ~/src/api --wait --timeout 3m "Summarise your last change."
  continuum send codex:01a26ecc --wait - < question.txt
```

## sent

```text
continuum sent - Show messages sent and their replies

Usage:
  continuum sent [options] [ID]

  Without ID, lists the messages sent in the last day, and whether each has a
  reply. With ID (from `continuum send` or the list; its first 4+ characters
  do), prints the reply: its text on standard output, where it was read from on
  standard error. --wait waits for it.

  Messages and replies are kept in ~/.continuum/sends for a day, readable only by
  you. History records each send without its text.

  Exit status: 0 replied; 3 no reply yet; 1 the message wasn't typed, or the turn
  ended on an error.

Options:
  --json                 Print as JSON.
  --timeout DURATION     How long --wait waits. (default 10m0s)
  --wait                 Wait for the reply if it hasn't come yet.
  -h, --help             Show this help.

Examples:
  continuum sent
  continuum sent 7f3a91c2
  continuum sent 7f3a --wait --timeout 5m
  continuum sent 7f3a --json
```

## agent-send

```text
continuum agent-send - Which sessions accept messages from other agents

Usage:
  continuum agent-send [on|off] [SESSION|FOLDER ...]
  (also: agent-messages)

  Whether an agent may use `continuum send` (you always may). Off by
  default.

    continuum agent-send                   show the setting
    continuum agent-send on                every session accepts messages from agents
    continuum agent-send on SESSION|DIR    only these sessions (or every session
                                           started in a folder)
    continuum agent-send off               none does (the default)
    continuum agent-send off SESSION|DIR   stop allowing one of them

  Only a person can turn it on; an agent can turn it off. Saved in
  ~/.continuum/agent-messages.json. Two sessions can send each other at most 10
  messages in 30 minutes, and one session can receive at most 30 from agents in
  an hour. These guard against mistakes and loops; they aren't a security
  boundary.

Options:
  -h, --help             Show this help.

Examples:
  continuum agent-send
  continuum agent-send on
  continuum agent-send on api-refactor ~/src/web
  continuum agent-send off
```

## agents

```text
continuum agents - Which coding agents Continuum covers: all, or only the ones you pick

Usage:
  continuum agents [only|on|off AGENT...|all]
  (also: agent)

  Every agent is covered by default. Cover only the agents you name, or turn
  some off:

    continuum agents                     list the agents installed here, and which are covered
    continuum agents only claude         only Claude Code; agents installed later stay off
    continuum agents only claude,codex   only these two
    continuum agents off codex agy       every agent except these
    continuum agents on codex            cover one again
    continuum agents all                 every agent (the default)

  An agent that is off is left alone: Continuum takes its hooks and its skill
  out of the agent's folder (~/.codex/hooks.json, ~/.gemini/config/hooks.json,
  ...), new terminals stop wrapping its command, and the daemon neither watches
  its sessions nor resumes them. Nothing of Continuum's runs it or attaches to
  it: a terminal opened before you turned it off runs it directly, without
  starting Continuum; `continuum send` refuses its sessions; and the daemon,
  `status`, `sessions`, `doctor` and `diagnose` never run its program, not
  even for --help or its session list. A session started before you turned it
  off keeps its wrapper (its terminal) until it exits, but nothing is typed
  into it. Grok Build and Cursor also run Claude Code's hooks: with Claude Code
  on and them off, that hook starts in their sessions and does nothing.
  Turning an agent on adds its hooks back.
  Resumes already waiting for an agent you turn off are held until you turn it
  on again.

  Saved as "harnesses" in ~/.continuum/config.json ({"*": false, "claude": true}
  for Claude Code only) and applies within seconds. `continuum install --agents claude`
  chooses at install time.

Arguments:
  AGENT      an agent's name or command: claude, codex, agy (Antigravity CLI), gemini, cursor-agent, ... (`continuum rules --agents`); several with spaces or commas

Options:
  -h, --help             Show this help.

Examples:
  continuum agents
  continuum agents only claude
  continuum agents off codex agy
  continuum agents on codex
  continuum agents all
```

## scope

```text
continuum scope - Resume every session, or only the ones you choose

Usage:
  continuum scope [all|chosen]

  Without an argument, shows the scope and the chosen and excluded entries.
    all      resume every session (the default)
    chosen   resume only sessions picked with `continuum choose`
  Excluded sessions are never resumed in either mode. Changes apply within
  seconds, also to sessions that are already waiting.

Options:
  -h, --help             Show this help.

Examples:
  continuum scope
  continuum scope chosen
  continuum scope all
```

## choose

```text
continuum choose - Choose sessions to resume (scope "chosen")

Usage:
  continuum choose ID|NAME|FOLDER...

  Adds sessions to the chosen list. A session chosen while it is already
  waiting on a limit is scheduled straight away. To choose a session as you
  start it: CONTINUUM_CHOOSE=1 claude, or continuum run --choose -- codex.

Arguments:
  ID         a session id or id prefix (see `continuum sessions`), optionally agent:ID
  NAME       a session name, e.g. Claude's "api-refactor" (prefix works)
  FOLDER     a path (., ~/work/api): every session started in it or below

Options:
  -h, --help             Show this help.

Examples:
  continuum choose api-refactor
  continuum choose 4f2c1d9e ~/work/api
  continuum choose .
```

## unchoose

```text
continuum unchoose - Remove sessions from the chosen list

Usage:
  continuum unchoose ID|NAME|FOLDER|all

Options:
  -h, --help             Show this help.
```

## exclude

```text
continuum exclude - Never resume these sessions, whatever the scope

Usage:
  continuum exclude ID|NAME|FOLDER...

Options:
  -h, --help             Show this help.

Examples:
  continuum exclude ~/scratch
  continuum exclude nightly-job
```

## include

```text
continuum include - Undo exclude

Usage:
  continuum include ID|NAME|FOLDER|all

Options:
  -h, --help             Show this help.
```

## grace

```text
continuum grace - How long to let an agent resume by itself first

Usage:
  continuum grace [AGENT MINUTES|off|default]

  Some agents (Claude Code) try to resume on their own after a reset while
  they are running. Continuum waits this long past the reset before it
  continues the session itself, so the two never both continue it. The wait is
  skipped when the agent says it won't resume or its process has exited.
  Default: 5 minutes for Claude, 30 seconds for Codex. Applies within seconds,
  also to sessions already waiting.

Arguments:
  AGENT      claude, codex, ...
  MINUTES    minutes to wait (decimals allowed)
  off        don't wait: continue right after the reset
  default    back to the built-in wait

Options:
  -h, --help             Show this help.

Examples:
  continuum grace
  continuum grace claude 10
  continuum grace claude off
```

## closed

```text
continuum closed - Track and resume closed sessions, or only open ones

Usage:
  continuum closed [on|off|default]

  By default, Continuum keeps stalled sessions queued after their terminal
  closes (continuing them in the background if the agent supports it, or waiting
  for you to reopen them).

  Turn this off to track only open sessions: pending resumes are dropped as soon
  as their session closes, closed sessions are not scheduled from transcripts,
  and `continuum status`, `list` and `sessions` omit closed sessions unless `--all` is given.
  Sessions already listed can be removed with `continuum dismiss closed` without changing this setting.
  Sets `track_closed_sessions` in ~/.continuum/config.json and applies within seconds.

Arguments:
  on         track and resume closed sessions (the default)
  off        only track open sessions; drop resumes once a session closes
  default    back to the built-in default (on)

Options:
  -h, --help             Show this help.

Examples:
  continuum closed
  continuum closed off
  continuum closed on
```

## background

```text
continuum background - Resume closed sessions with nothing open, or wait for the agent

Usage:
  continuum background [on|off|default]

  A closed session can only be continued with the agent's own command, which
  runs it where nobody is looking (Codex's app server, a headless Claude). By
  default Continuum does that only while the agent is open somewhere: its CLI in
  a terminal, or its desktop app. With the agent closed, the resume is held:
  `continuum status` shows it waiting, and it goes ahead within a minute of you
  opening the agent. After 24 hours it is parked as "needs you".

  Turn this on to continue closed sessions in the background whatever is open,
  as Continuum did before 0.22. `continuum resume-now` always continues a held
  session right away, whatever this setting.

  Sessions that are open are not affected: Continuum types into those. Nor is
  a session still running in the agent's own background service (claude --bg);
  one that has stopped there is closed like any other.
  Sets `background_resumes` in ~/.continuum/config.json and applies within a minute.
  (This is about resumes. Whether Continuum itself runs in the background is
  `continuum install --standalone` or `--background`.)

Arguments:
  on         continue closed sessions in the background, even with nothing open
  off        wait until the agent is open (the default)
  default    back to the built-in default (off)

Options:
  -h, --help             Show this help.

Examples:
  continuum background
  continuum background on
  continuum background off
```

## draft

```text
continuum draft - What to do with existing text in the chat input box on resume

Usage:
  continuum draft [restore|submit|default]
  (also: drafts)

  Controls what Continuum does when a wrapped agent's input box already has
  unsubmitted text at resume time:

    restore  clear the existing text, send the resume prompt, then put your
             draft back in the input box (the default)
    submit   press Enter to send your existing text first, then send the resume
             prompt

  Sets `draft_handling` in ~/.continuum/config.json. The setting applies
  to sessions running in wrappers started with this version.

Arguments:
  restore    clear draft, resume, then put draft back (the default)
  submit     press Enter on existing text first, then resume (alias: send)
  default    back to the built-in default (restore)

Options:
  -h, --help             Show this help.

Examples:
  continuum draft
  continuum draft restore
  continuum draft submit
```

## message

```text
continuum message - What Continuum types to continue a session

Usage:
  continuum message [show | set | reset | preview | random] [options] [TEXT]
  (also: messages, msg)

  Shows or changes the resume message. The most specific one is used:

    1. a message for that session
    2. a message for the folder it runs in (the deepest folder wins)
    3. a message for the agent (claude, codex, ...)
    4. the agent's prompt in resume_prompts in ~/.continuum/config.json (the
       older way to set one)
    5. your default message
    6. with random phrases on, a phrase picked at random: "carry on", "keep
       going", "pick up where you left off", ... or ones you add
    7. the built-in message: "continue"

  Each can have a separate message for temporary API errors (--outage).
  {agent} and {folder} are replaced by the agent's name and the session's
  folder. Messages are typed as one line: line breaks become spaces.

  To give a session its own message as you start it:
    CONTINUUM_MESSAGE="Only fix the failing test, then stop." claude
    continuum run --message "..." -- codex

    continuum message                     show every message, and what each open
                                          session would get
    continuum message set "TEXT"          your default message
    continuum message set --agent A "TEXT"
    continuum message set --session ID|NAME "TEXT"
    continuum message set --folder PATH "TEXT"
    continuum message set --outage ...    the message after a temporary API error
    continuum message reset [--agent A | --session S | --folder F | --all] [--outage]
    continuum message preview ID|NAME     the exact text a session would get
    continuum message random on|off       a phrase picked at random, or "continue"
    continuum message random add "TEXT"   a phrase of yours to pick from (once
                                          you add one, only yours are used)
    continuum message random remove "TEXT"|NUMBER, random reset (built-in phrases)

Options:
  -h, --help             Show this help.

Examples:
  continuum message set "Limit reset. Re-read the plan, then continue in {folder}."
  continuum message set --session api-refactor "Finish the migration only."
  continuum message set --agent codex --outage "Retry the last step."
  continuum message reset --all
  continuum message random on
  continuum message random add "ok, back to it"
```

## detect

```text
continuum detect - Show what Continuum makes of a message

Usage:
  continuum detect [options] [TEXT|-]

  Classifies TEXT (or standard input with -) the way the daemon would: which
  agent, what kind of stall, and when the limit resets. Handy for checking a
  new agent message against the rules.

Options:
  --harness AGENT        Only check the rules of AGENT (claude, codex, gemini,
                         ...).
  -h, --help             Show this help.

Examples:
  continuum detect "You've hit your usage limit. Try again at 5:53 PM."
  continuum detect --harness gemini "Quota exceeded ... try again in 2h"
  pbpaste | continuum detect -
```

## rules

```text
continuum rules - Print the effective rules

Usage:
  continuum rules [options]

  Everything Continuum knows about agents and multiplexers is data: limit
  wording, menus to avoid, CLI flags, multiplexer commands. Override or extend
  any of it in ~/.continuum/rules.json (merged by name; null deletes a key), no
  rebuild needed. A broken override is reported and the built-in rules are used.

Options:
  --agents               List the supported agents as a table: command, how
                         Continuum recognises it, how it resumes it.
  --defaults             Print the built-in rules, without your overrides (a
                         starting point for ~/.continuum/rules.json).
  -h, --help             Show this help.

Examples:
  continuum rules
  continuum rules --defaults > ~/.continuum/rules.json
```

## run

```text
continuum run - Run an agent under Continuum's terminal wrapper

Usage:
  continuum run [options] [--] COMMAND [ARGS...]

  Runs COMMAND in a terminal Continuum owns, passing all input and output
  through unchanged (colours, mouse, resizing, paste, Ctrl+C, Ctrl+Z / fg).
  Continuum watches the screen for limit messages and types the resume prompt
  into this same session when the limit resets. Works in any terminal emulator,
  focused or not. The shell hook from `install` does this for you automatically.

Options:
  --auto                 Wrap only interactive sessions; run anything else
                         (print mode, --version, subcommands, pipes) directly.
                         Used by the shell hook.
  --choose               Add this session to the chosen sessions for as long as
                         it runs (for `continuum scope chosen`). Same as
                         CONTINUUM_CHOOSE=1.
  --harness AGENT        Treat the command as AGENT: claude, codex, gemini, ...
                         or generic. Guessed from COMMAND when empty.
  --message TEXT         Use TEXT as the resume message for this session only.
                         Same as CONTINUUM_MESSAGE.
  -h, --help             Show this help.

Examples:
  continuum run -- claude
  continuum run --harness generic -- my-agent --model x
  continuum run --choose -- codex
```

## shell-init

```text
continuum shell-init - Print the shell functions that wrap installed agents

Usage:
  continuum shell-init [zsh|bash|fish|pwsh|powershell]

  Prints one function per installed agent (claude, codex, gemini, opencode,
  grok, ...) that runs interactive sessions under `continuum run --auto`. Print
  mode, --version, subcommands, pipes and redirects run the agent directly.
  The block `install` adds to your shell startup file evaluates this at each shell
  start, so newly installed agents are picked up automatically. Skip it once
  with CONTINUUM_NO_WRAP=1 <agent> or `command <agent>` (PowerShell:
  $env:CONTINUUM_NO_WRAP=1). Choose the commands with "shell_hook_agents" in
  config.json.

Options:
  -h, --help             Show this help.

Examples:
  eval "$(continuum shell-init zsh)"
  continuum shell-init fish | source
  continuum shell-init pwsh | Out-String | Invoke-Expression
```

## watch

```text
continuum watch - Run Continuum in this terminal, showing what it does

Usage:
  continuum watch [options]

  The standalone mode: Continuum runs in the foreground and prints what it
  notices and does (stalls, scheduled resumes, resumes, skips), until you press
  Ctrl+C. Nothing runs in the background. Hooks and the shell hook keep
  collecting events while it isn't running; it catches up on them (up to
  catch_up_hours back) when it next runs. A session still open and waiting on
  a limit is resumed however long ago it stopped (up to 8 days).

  Only one Continuum runs at a time. If the background daemon is running,
  `watch` says so; --takeover stops it and watches here instead.

  Install in standalone mode with `continuum install --standalone`.

Options:
  --debug                Also show why: every event, check and delivery route.
  --takeover             If Continuum is already running in the background, stop
                         it and watch here instead.
  -h, --help             Show this help.

Examples:
  continuum watch
  continuum watch --debug
  continuum watch --takeover
```

## logs

```text
continuum logs - Show or follow what the background daemon is doing

Usage:
  continuum logs [options]
  (also: log)

  Prints the end of ~/.continuum/daemon.log. Levels: info (default) records what
  Continuum did; debug (`continuum debug on`, `watch --debug`, `daemon --debug`, or
  CONTINUUM_DEBUG=1) also records why: every event, check and delivery route.
  The log rotates to daemon.log.1 at 5 MB.

  --wrapper shows wrapper.log instead: one line for each resume typed into a
  terminal (or declined, with the reason), written by the `continuum run` wrapper
  of that terminal and marked with the wrapper's id and agent. With debug
  logging on it also records the limits each wrapper saw and what each resume
  decision was based on. --hooks shows hooks.log: one line per agent hook
  call, written while debug logging is on. Both rotate at 2 MB.

  For a readable record of limits and resumes, use `continuum history`.

Options:
  -f                     Keep printing new lines as they are written (Ctrl+C to
                         stop).
  --grep TEXT            Only lines containing TEXT, ignoring case: a session's
                         short id, a folder, "warn".
  --hooks                Show hooks.log (one line per agent hook call, written
                         when debug logging is on) instead of daemon.log.
  -n LINES               How many of the last LINES to show. (default 40)
  --wrapper              Show wrapper.log (each resume typed into a terminal by
                         `continuum run`; with debug logging on, also the limits
                         it saw and what each decision was based on) instead of
                         daemon.log.
  -h, --help             Show this help.

Examples:
  continuum logs
  continuum logs -f
  continuum logs -n 200
  continuum logs --grep 4f2c1d9e
  continuum logs --wrapper
  continuum logs --hooks
```

## start

```text
continuum start - Start the background daemon

Usage:
  continuum start

Options:
  -h, --help             Show this help.
```

## stop

```text
continuum stop - Stop Continuum: the daemon, and typing into any session

Usage:
  continuum stop

  Stops the background daemon, or `continuum watch`, and any other daemon still
  running for this Continuum folder (one that lost its lock file when
  ~/.continuum was deleted while it ran). Each finishes the resume it is typing
  first, so none is cut off halfway.

  Your agent sessions keep running, including those it resumed in the
  background. Sessions in Continuum's wrapper (`continuum run`, which the shell
  hook starts) keep running too: the wrapper is the session's terminal, so it
  ends only when the agent does. Until `continuum start` the wrappers type
  nothing into them, and `continuum send` refuses. An agent started meanwhile,
  also in a terminal opened before the stop, runs on its own, not under a
  wrapper: in a plain terminal (no tmux, Rex, ...) Continuum can't type into it
  once it runs again. Installed --standalone, where stopping is how a watch is
  ended, the shell hook keeps wrapping agents.

  It stays stopped (hooks don't start it again) until `continuum start`, or until
  your next login if auto-start is on. To keep it from starting at all, use
  `continuum disable`. Hooks and wrappers still note limits, so those that reset
  meanwhile are caught up when it runs again.

Options:
  -h, --help             Show this help.
```

## disable

```text
continuum disable - Turn auto-start off: nothing starts the daemon by itself

Usage:
  continuum disable [options]

  Removes the login item and stops hooks from starting the daemon, and stops it now
  (unless --keep-running). Hooks still note stalls, so limits that reset meanwhile are
  caught up the next time Continuum runs: `continuum start` (until you stop it or log
  out) or `continuum watch`. `update` keeps this choice. Undo with `continuum enable`.

Options:
  --keep-running         Leave the daemon running now; only stop it from
                         starting by itself.
  -h, --help             Show this help.

Examples:
  continuum disable
  continuum disable --keep-running
```

## enable

```text
continuum enable - Turn auto-start back on (at login, and whenever an agent needs it)

Usage:
  continuum enable

  Adds the login item back, lets hooks start the daemon, and starts it now. From
  standalone mode, this switches to background mode.

Options:
  -h, --help             Show this help.
```

## daemon

```text
continuum daemon - Run the daemon in the foreground (for debugging)

Usage:
  continuum daemon [options]

Options:
  --debug                Log every decision (events, checks, delivery routes) to
                         daemon.log, and to this terminal if there is one.
  --once                 Run one pass (collect events, resume what is due) and
                         exit.
  -h, --help             Show this help.
```

## this

```text
continuum this - The agent session running this command: its state and settings

Usage:
  continuum this [options]
  (also: self)

  For agents, through their shell tool. Wherever a command takes a session
  (`exclude`, `include`, `choose`, `unchoose`, `message --session`, `cancel`,
  `resume-now`), `this` means the agent's own session. Continuum finds it from the
  agent's environment, its process, or the wrapper or pane it runs in.

Options:
  --json                 Print it as JSON.
  -h, --help             Show this help.

Examples:
  continuum this
  continuum this --json
  continuum exclude this
  continuum message set --session this "Re-run the tests, then continue."
```

## agent-guide

```text
continuum agent-guide - Print a short guide for agents on controlling Continuum

Usage:
  continuum agent-guide

  The guide available as a skill with install --with-skill. Tell
  any other agent to run it.

Options:
  -h, --help             Show this help.
```

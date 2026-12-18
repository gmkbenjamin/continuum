package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// helpEntry documents one command. Options are not listed here: they are
// read from the command's real flag set, so help never drifts from the code.
type helpEntry struct {
	Name     string
	Aliases  []string
	Group    string
	Args     string // usage after the command name, e.g. "[options] ID|all"
	Summary  string // one line, for the command list
	Detail   string // paragraphs
	ArgsHelp [][2]string
	Examples []string
	Hidden   bool
}

var groups = []string{"Set up", "Sessions and resumes", "Messages", "All or chosen sessions", "Tuning", "Running agents", "Background daemon", "For agents", "Internal"}

var helpEntries = []helpEntry{
	{
		Name: "install", Group: "Set up", Args: "[options]",
		Summary: "Hook Continuum into your agents, shell and login items",
		Detail: `First shows every file and item it will create or change, where it is and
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

Running it again updates everything in place. ` + "`continuum uninstall`" + ` reverses it.
Limits that happened before installing are never resumed. Every agent is
covered unless you pass --agents; ` + "`continuum agents`" + ` changes that any time.`,
		Examples: []string{"continuum install --dry-run", "continuum install", "continuum install --agents claude", "continuum install --no-shell --only claude", "continuum install --yes"},
	},
	{
		Name: "update", Group: "Set up", Args: "[options]",
		Summary: "Apply this version: refresh hooks, shell hook and login item",
		Detail: `Re-applies your install with the choices you made then (shell hook, login
item, which agents), using the binary you run it from. Like install, it first
lists everything it will change and asks you to confirm (--yes to skip). Use it after building
or downloading a new version:

  git pull && bin=$(make -s build) && "$bin" update

(` + "`make build`" + ` prints the path of the binary it built.)

It copies the new binary into place, rewrites Continuum's hooks in the
agents' settings files in the current format (removing any an older version
added that this one no longer uses), refreshes the shell hook and login item,
and restarts the daemon on the new binary. Your settings, scope and history
are kept.

The daemon also keeps the hooks current by itself: if an agent update
removes them, or they point at an old location, it rewrites them and tells
you.`,
		Examples: []string{"continuum update --dry-run", "continuum update --yes", "./continuum-darwin-arm64 update", `bin=$(make -s build) && "$bin" update`},
	},
	{
		Name: "uninstall", Group: "Set up", Args: "[options]",
		Summary: "Remove everything Continuum added",
		Detail: `First lists everything it will remove, change or keep, where it is and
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
harmless: they do nothing, silently, until removed.`,
		Examples: []string{"continuum uninstall --dry-run", "continuum uninstall", "continuum uninstall --purge", "continuum uninstall --purge --yes"},
	},
	{
		Name: "doctor", Group: "Set up",
		Summary: "Check agents, hooks, terminals and rules",
		Detail: `Runs a full self-check and says what to fix:
  - the rules still recognise every known limit message,
  - each installed agent: version, hooks, which resume routes it supports, and
    whether Continuum can tell which of its sessions are open,
  - multiplexers and the shell hook,
  - scope, keep-awake and the no-copy guarantee.
Run it after updating an agent. Exits 1 if something needs fixing.`,
	},
	{
		Name: "diagnose", Group: "Set up", Args: "[options]",
		Summary: "Write a report for troubleshooting or a bug report",
		Detail: `Collects what is needed to understand a problem: version and OS, install and
mode, settings, each agent's version, hooks and resume commands, desktop and
terminal apps, update checks, recent resumes and the end of the logs.

Personal details are removed: your home folder becomes ~, your user name
<user>, session ids their first 8 characters; your resume prompts are left
out. The logs quote the limit and error messages agents showed and, with
debug logging on, other lines from their screens. Read it before sharing.

The report ends with the last lines of each log: daemon.log, wrapper.log,
hooks.log, and daemon.stderr.log if the daemon ever crashed. For more detail
in them first, run ` + "`continuum debug on`" + `, let the problem happen again, then run
diagnose (and ` + "`continuum debug off`" + `).`,
		Examples: []string{"continuum diagnose", "continuum diagnose -o continuum-report.md"},
	},
	{
		Name: "debug", Group: "Set up", Args: "[on|off]",
		Summary: "Turn detailed logs on or off, and show where the logs are",
		Detail: `Without an argument, says whether debug logging is on and lists Continuum's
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
a report before you share it.`,
		Examples: []string{"continuum debug", "continuum debug on", "continuum logs -f", "continuum diagnose -o report.md", "continuum debug off"},
	},
	{
		Name: "interactive", Aliases: []string{"menu", "i"}, Group: "Set up",
		Summary: "A menu for everything Continuum does",
		Detail: `Opens a menu: status, sessions (choose, exclude, set a resume message,
resume now, cancel), resume messages, scope, grace, watching live, doctor,
history, the log, and install, update or uninstall. Pick an item by its number or by
the letter shown in brackets ([s]tatus, s[c]ope, ...). Running ` + "`continuum`" + `
with no arguments in a terminal opens it too.`,
	},
	{
		Name: "status", Group: "Set up", Args: "[options]",
		Summary: "Show the daemon, hooks, open sessions and pending resumes",
		Detail: `Shows confirmed open conversations and pending resumes. A running terminal
whose conversation is still unknown appears in a separate table. Use --all
to see recent closed sessions and parked resumes that need your attention.

  STATE    what it is doing: working, idle, waiting for you (a menu or
           prompt is open), usage limit · resumes 10:55 (in 2h),
           API error · retrying, resumed 10:55 by Continuum, needs you
           (billing, sign-in), not resuming (excluded or not chosen),
           closed, closed · usage limit (continued with the agent's own
           resume command once its agent is open, or in the background with
           ` + "`continuum background on`" + `; "reopen it to continue" when it has
           none), limit reset · waiting for you to open the agent, banked reset
           available (a weekly limit the account could lift now), another copy (the same conversation is open in a second
           process; Continuum resumes the one its hooks last heard from),
           out-of-date copy (that process has closed or moved on and only an
           older copy is open: Continuum won't type into it, and continues
           the conversation once you close it)
  WHERE    where it runs: tmux, Rex, iTerm2, Claude Desktop, background...
           "(via Continuum)": through Continuum's wrapper
  COVERED  whether Continuum will resume it (see ` + "`continuum scope`" + `)

New sessions appear by themselves within seconds of starting; nothing needs
registering. Agents that report their own state (Claude Code) show working
or idle; for others the state comes from their recent activity.

--json prints one object per row. A terminal without a confirmed conversation
has an empty "session_id", "open": false, and its terminal ID in "wrapper".
Its state is "wrapper" unless a resume job supplies the state.
Session states include working, idle,
waiting, limit, outage, resumed, needs_you, not_resuming, active, closed,
not_running, copy (another process holding the same conversation; it has
"copy": true and its "pid"), stale_copy (only an out-of-date copy is open).`,
		Examples: []string{"continuum status", "continuum status --all", "continuum status --json"},
	},
	{
		Name: "version", Aliases: []string{"--version", "-v"}, Group: "Set up",
		Summary: "Print the version",
	},
	{
		Name: "sessions", Group: "Sessions and resumes", Args: "[options]",
		Summary: "List sessions with their state, and which message each gets",
		Detail: `Lists the agent sessions that are open now (from the agents themselves) and
those seen recently, with their ids, names, state and folder, and whether the
current scope covers them. Use the ID or NAME with choose, exclude, cancel.`,
	},
	{
		Name: "list", Aliases: []string{"ls", "jobs"}, Group: "Sessions and resumes", Args: "[options]",
		Summary: "Show scheduled and recent resumes",
		Detail: `Shows every resume Continuum is waiting to do (when, and where it will type)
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
  cancelled    you cancelled it`,
		Examples: []string{"continuum list", "continuum list --all --json"},
	},
	{
		Name: "history", Group: "Sessions and resumes", Args: "[options] [SESSION|FOLDER|this]",
		Summary: "What Continuum did, in plain words: limits, resumes, problems",
		Detail: `A timeline for reading: each limit a session hit and when its resume was
planned, each resume and how it was delivered, limits that came back early,
and everything that was skipped, retried, given up on or needs you, with the
reason. The latest 30 events are shown, oldest first, grouped by day.

  ⏸  a session stalled; a resume is planned     ▶  resumed
  ⏩  the limit came back before its reset       ↻  retrying
  ✋  needs you (the reason follows)             ✕  gave up
  …  waiting for the session to be reachable    ·  not resumed, cancelled
                                                   or out of scope

Name a session (its id or the first 4+ characters), a folder, or ` + "`this`" + ` to
see one session's story. An agent reports the same limit many times; those
repeats are left out here, and a stop that is reported again within six
hours shows once.

This is the record for people. For troubleshooting, ` + "`continuum logs`" + ` shows what
the daemon did and why (see ` + "`continuum debug`" + `). --json prints the stored records
(~/.continuum/history.jsonl, kept up to 5 MB plus one older file).`,
		ArgsHelp: [][2]string{
			{"SESSION", "a session id or its first 4+ characters, optionally agent:ID"},
			{"FOLDER", "a folder name (api-server) or path (., ~/src/api-server)"},
			{"this", "the agent session running this command (for agents)"},
		},
		Examples: []string{"continuum history", "continuum history --since yesterday", "continuum history api-server", "continuum history 4f2c1d9e -n 100", "continuum history --agent codex --since 1w", "continuum history --all --json"},
	},
	{
		Name: "cancel", Group: "Sessions and resumes", Args: "ID [ID ...] | all",
		Summary:  "Cancel pending or parked resumes",
		Detail:   "Name one or more resumes to cancel, including ones marked needs_user.\nCancelled resumes remain in `continuum list --all` and `continuum history`.\nThe agent conversation is kept. Use all to cancel every pending retry.",
		ArgsHelp: [][2]string{{"ID", "a resume from `continuum list`, a session id, or its first 4+ characters (it must name one session)"}, {"this", "the agent session running this command (for agents)"}, {"all", "every pending resume"}},
		Examples: []string{"continuum cancel claude:4f2c1d9e", "continuum cancel codex:1a2b3c4d codex:8e7f6a5b", "continuum cancel this", "continuum cancel all"},
	},
	{
		Name: "dismiss", Group: "Sessions and resumes", Args: "ID|closed",
		Summary: "Remove closed sessions from the status list",
		Detail: `Drops closed sessions from ` + "`continuum status`" + `. A closed session that still has a
resume waiting, including one parked as "needs you", is left alone from then
on: Continuum will not resume it. Open sessions are kept.

  continuum dismiss 01a224c5    one closed session
  continuum dismiss closed      every closed session in the status list

To track and resume only open sessions from now on, use ` + "`continuum closed off`" + `.
That also drops a resume as soon as its session closes. ` + "`continuum closed on`" + `
restores the default, which keeps closed sessions queued.`,
		ArgsHelp: [][2]string{{"ID", "a session id, or its first 4+ characters (it must name one closed session)"}, {"closed", "every closed session in `continuum status`"}},
		Examples: []string{"continuum dismiss 01a224c5", "continuum dismiss closed"},
	},
	{
		Name: "resume-now", Aliases: []string{"now"}, Group: "Sessions and resumes", Args: "ID|all",
		Summary:  "Resume now instead of waiting for the reset",
		Detail:   "Useful when you bought extra usage or the limit was lifted early. The usual\nsafety checks (still stalled, no menu open, never a copy) still apply. Naming a\nsession also retries one that finished (resumed, skipped, cancelled, failed);\n`all` covers pending resumes only. A billing or sign-in stop is never resumed.",
		ArgsHelp: [][2]string{{"ID", "a resume from `continuum list`, a session id, or its first 4+ characters (it must name one session)"}, {"this", "the agent session running this command (for agents)"}, {"all", "every pending resume"}},
	},
	{
		Name: "recover", Group: "Sessions and resumes", Args: "CODEX_THREAD_ID|all",
		Summary: "Retry a Codex resume that an older Continuum marked delivered",
		Detail:  "Use when an older Continuum marked a detached Codex launch as delivered.\nContinuum checks the thread transcript for a new turn before retrying.\nUse `all` to check and retry every eligible Codex thread. Find full thread IDs\nwith `continuum list --all --json`.",
	},
	{
		Name: "send", Group: "Messages", Args: "[options] SESSION TEXT|-",
		Summary: "Type a message into a session now, and get its reply",
		Detail: `Types TEXT into SESSION as a new prompt, now, through the same routes a
resume uses: Continuum's wrapper, the multiplexer pane (tmux, Rex, zellij,
...), the Codex app server (which also reaches the Codex app), or the agent's
own command when the session is closed. It never types into a shell, or into
a menu or approval prompt it recognises. While the session is working on a
turn, or its input box holds a draft or a menu, it waits until the session is
free (up to --timeout). TEXT is typed on one line (line breaks become spaces),
at most 4000 characters; - reads it from standard input.

SESSION is a session id (or its first 4+ characters), its full name, agent:id,
a wrapper from ` + "`continuum sessions`" + ` (wrapper:ID), or a folder with one open
session in it.

The reply is read from the agent's Stop hook (Claude Code, Codex, Grok Build,
Muse Code, the Cursor CLI, Antigravity CLI), else its transcript (Claude Code,
Codex), else its screen (any agent in Continuum's wrapper or a multiplexer
pane: what the screen shows, so a long reply may be cut; a pane is read only
while send --wait or sent runs). --wait prints it when the turn ends;
otherwise ` + "`continuum sent ID`" + ` prints it later.

An agent can send too, through its shell tool, once the user allows it with
` + "`continuum agent-send on`" + ` (only a person can). Its message starts with a
note saying which session sent it, and two sessions can send each other at
most 10 messages in 30 minutes, so agents can't keep each other busy. An
agent's message doesn't resume a closed session in the background.

Exit status: 0 sent (and, with --wait, replied); 3 sent but no reply before
--timeout; 1 not sent, or the turn ended on an error.`,
		ArgsHelp: [][2]string{{"SESSION", "id, first 4+ characters, full name, agent:id, wrapper:ID, or a folder"}, {"TEXT", "the message (several words are joined); - reads standard input"}},
		Examples: []string{
			`continuum send api-refactor "Run the tests and tell me what fails."`,
			`continuum send 1a2b3c4d --wait "What are you working on? One line."`,
			`continuum send ~/src/api --wait --timeout 3m "Summarise your last change."`,
			"continuum send codex:01a26ecc --wait - < question.txt",
		},
	},
	{
		Name: "sent", Group: "Messages", Args: "[options] [ID]",
		Summary: "Show messages sent and their replies",
		Detail: `Without ID, lists the messages sent in the last day, and whether each has a
reply. With ID (from ` + "`continuum send`" + ` or the list; its first 4+ characters
do), prints the reply: its text on standard output, where it was read from on
standard error. --wait waits for it.

Messages and replies are kept in ~/.continuum/sends for a day, readable only by
you. History records each send without its text.

Exit status: 0 replied; 3 no reply yet; 1 the message wasn't typed, or the turn
ended on an error.`,
		Examples: []string{"continuum sent", "continuum sent 7f3a91c2", "continuum sent 7f3a --wait --timeout 5m", "continuum sent 7f3a --json"},
	},
	{
		Name: "agent-send", Aliases: []string{"agent-messages"}, Group: "Messages", Args: "[on|off] [SESSION|FOLDER ...]",
		Summary: "Which sessions accept messages from other agents",
		Detail: `Whether an agent may use ` + "`continuum send`" + ` (you always may). Off by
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
boundary.`,
		Examples: []string{"continuum agent-send", "continuum agent-send on", "continuum agent-send on api-refactor ~/src/web", "continuum agent-send off"},
	},
	{
		Name: "this", Aliases: []string{"self"}, Group: "For agents", Args: "[options]",
		Summary:  "The agent session running this command: its state and settings",
		Detail:   "For agents, through their shell tool. Wherever a command takes a session\n(`exclude`, `include`, `choose`, `unchoose`, `message --session`, `cancel`,\n`resume-now`), `this` means the agent's own session. Continuum finds it from the\nagent's environment, its process, or the wrapper or pane it runs in.",
		Examples: []string{"continuum this", "continuum this --json", "continuum exclude this", "continuum message set --session this \"Re-run the tests, then continue.\""},
	},
	{
		Name: "agent-guide", Group: "For agents",
		Summary: "Print a short guide for agents on controlling Continuum",
		Detail:  "The guide available as a skill with install --with-skill. Tell\nany other agent to run it.",
	},
	{
		Name: "agents", Aliases: []string{"agent"}, Group: "All or chosen sessions", Args: "[only|on|off AGENT...|all]",
		Summary: "Which coding agents Continuum covers: all, or only the ones you pick",
		Detail: `Every agent is covered by default. Cover only the agents you name, or turn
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
starting Continuum; ` + "`continuum send`" + ` refuses its sessions; and the daemon,
` + "`status`" + `, ` + "`sessions`" + `, ` + "`doctor`" + ` and ` + "`diagnose`" + ` never run its program, not
even for --help or its session list. A session started before you turned it
off keeps its wrapper (its terminal) until it exits, but nothing is typed
into it. Grok Build and Cursor also run Claude Code's hooks: with Claude Code
on and them off, that hook starts in their sessions and does nothing.
Turning an agent on adds its hooks back.
Resumes already waiting for an agent you turn off are held until you turn it
on again.

Saved as "harnesses" in ~/.continuum/config.json ({"*": false, "claude": true}
for Claude Code only) and applies within seconds. ` + "`continuum install --agents claude`" + `
chooses at install time.`,
		ArgsHelp: [][2]string{{"AGENT", "an agent's name or command: claude, codex, agy (Antigravity CLI), gemini, cursor-agent, ... (`continuum rules --agents`); several with spaces or commas"}},
		Examples: []string{"continuum agents", "continuum agents only claude", "continuum agents off codex agy", "continuum agents on codex", "continuum agents all"},
	},
	{
		Name: "scope", Group: "All or chosen sessions", Args: "[all|chosen]",
		Summary: "Resume every session, or only the ones you choose",
		Detail: `Without an argument, shows the scope and the chosen and excluded entries.
  all      resume every session (the default)
  chosen   resume only sessions picked with ` + "`continuum choose`" + `
Excluded sessions are never resumed in either mode. Changes apply within
seconds, also to sessions that are already waiting.`,
		Examples: []string{"continuum scope", "continuum scope chosen", "continuum scope all"},
	},
	{
		Name: "choose", Group: "All or chosen sessions", Args: "ID|NAME|FOLDER...",
		Summary: "Choose sessions to resume (scope \"chosen\")",
		Detail: `Adds sessions to the chosen list. A session chosen while it is already
waiting on a limit is scheduled straight away. To choose a session as you
start it: CONTINUUM_CHOOSE=1 claude, or continuum run --choose -- codex.`,
		ArgsHelp: [][2]string{
			{"ID", "a session id or id prefix (see `continuum sessions`), optionally agent:ID"},
			{"NAME", "a session name, e.g. Claude's \"api-refactor\" (prefix works)"},
			{"FOLDER", "a path (., ~/work/api): every session started in it or below"},
		},
		Examples: []string{"continuum choose api-refactor", "continuum choose 4f2c1d9e ~/work/api", "continuum choose ."},
	},
	{
		Name: "unchoose", Group: "All or chosen sessions", Args: "ID|NAME|FOLDER|all",
		Summary: "Remove sessions from the chosen list",
	},
	{
		Name: "exclude", Group: "All or chosen sessions", Args: "ID|NAME|FOLDER...",
		Summary:  "Never resume these sessions, whatever the scope",
		Examples: []string{"continuum exclude ~/scratch", "continuum exclude nightly-job"},
	},
	{
		Name: "include", Group: "All or chosen sessions", Args: "ID|NAME|FOLDER|all",
		Summary: "Undo exclude",
	},
	{
		Name: "grace", Group: "Tuning", Args: "[AGENT MINUTES|off|default]",
		Summary: "How long to let an agent resume by itself first",
		Detail: `Some agents (Claude Code) try to resume on their own after a reset while
they are running. Continuum waits this long past the reset before it
continues the session itself, so the two never both continue it. The wait is
skipped when the agent says it won't resume or its process has exited.
Default: 5 minutes for Claude, 30 seconds for Codex. Applies within seconds,
also to sessions already waiting.`,
		ArgsHelp: [][2]string{{"AGENT", "claude, codex, ..."}, {"MINUTES", "minutes to wait (decimals allowed)"}, {"off", "don't wait: continue right after the reset"}, {"default", "back to the built-in wait"}},
		Examples: []string{"continuum grace", "continuum grace claude 10", "continuum grace claude off"},
	},
	{
		Name: "closed", Group: "Tuning", Args: "[on|off|default]",
		Summary: "Track and resume closed sessions, or only open ones",
		Detail: `By default, Continuum keeps stalled sessions queued after their terminal
closes (continuing them in the background if the agent supports it, or waiting
for you to reopen them).

Turn this off to track only open sessions: pending resumes are dropped as soon
as their session closes, closed sessions are not scheduled from transcripts,
and ` + "`continuum status`" + `, ` + "`list`" + ` and ` + "`sessions`" + ` omit closed sessions unless ` + "`--all`" + ` is given.
Sessions already listed can be removed with ` + "`continuum dismiss closed`" + ` without changing this setting.
Sets ` + "`track_closed_sessions`" + ` in ~/.continuum/config.json and applies within seconds.`,
		ArgsHelp: [][2]string{{"on", "track and resume closed sessions (the default)"}, {"off", "only track open sessions; drop resumes once a session closes"}, {"default", "back to the built-in default (on)"}},
		Examples: []string{"continuum closed", "continuum closed off", "continuum closed on"},
	},
	{
		Name: "background", Group: "Tuning", Args: "[on|off|default]",
		Summary: "Resume closed sessions with nothing open, or wait for the agent",
		Detail: `A closed session can only be continued with the agent's own command, which
runs it where nobody is looking (Codex's app server, a headless Claude). By
default Continuum does that only while the agent is open somewhere: its CLI in
a terminal, or its desktop app. With the agent closed, the resume is held:
` + "`continuum status`" + ` shows it waiting, and it goes ahead within a minute of you
opening the agent. After 24 hours it is parked as "needs you".

Turn this on to continue closed sessions in the background whatever is open,
as Continuum did before 0.22. ` + "`continuum resume-now`" + ` always continues a held
session right away, whatever this setting.

Sessions that are open are not affected: Continuum types into those. Nor is
a session still running in the agent's own background service (claude --bg);
one that has stopped there is closed like any other.
Sets ` + "`background_resumes`" + ` in ~/.continuum/config.json and applies within a minute.
(This is about resumes. Whether Continuum itself runs in the background is
` + "`continuum install --standalone`" + ` or ` + "`--background`" + `.)`,
		ArgsHelp: [][2]string{{"on", "continue closed sessions in the background, even with nothing open"}, {"off", "wait until the agent is open (the default)"}, {"default", "back to the built-in default (off)"}},
		Examples: []string{"continuum background", "continuum background on", "continuum background off"},
	},
	{
		Name: "draft", Aliases: []string{"drafts"}, Group: "Tuning", Args: "[restore|submit|default]",
		Summary: "What to do with existing text in the chat input box on resume",
		Detail: `Controls what Continuum does when a wrapped agent's input box already has
unsubmitted text at resume time:

  restore  clear the existing text, send the resume prompt, then put your
           draft back in the input box (the default)
  submit   press Enter to send your existing text first, then send the resume
           prompt

Sets ` + "`draft_handling`" + ` in ~/.continuum/config.json. The setting applies
to sessions running in wrappers started with this version.`,
		ArgsHelp: [][2]string{{"restore", "clear draft, resume, then put draft back (the default)"}, {"submit", "press Enter on existing text first, then resume (alias: send)"}, {"default", "back to the built-in default (restore)"}},
		Examples: []string{"continuum draft", "continuum draft restore", "continuum draft submit"},
	},
	{
		Name: "message", Aliases: []string{"messages", "msg"}, Group: "Tuning", Args: "[show | set | reset | preview | random] [options] [TEXT]",
		Summary: "What Continuum types to continue a session",
		Detail: `Shows or changes the resume message. The most specific one is used:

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
  continuum message random remove "TEXT"|NUMBER, random reset (built-in phrases)`,
		Examples: []string{`continuum message set "Limit reset. Re-read the plan, then continue in {folder}."`, `continuum message set --session api-refactor "Finish the migration only."`, `continuum message set --agent codex --outage "Retry the last step."`, "continuum message reset --all", "continuum message random on", `continuum message random add "ok, back to it"`},
	},
	{
		Name: "detect", Group: "Tuning", Args: "[options] [TEXT|-]",
		Summary:  "Show what Continuum makes of a message",
		Detail:   "Classifies TEXT (or standard input with -) the way the daemon would: which\nagent, what kind of stall, and when the limit resets. Handy for checking a\nnew agent message against the rules.",
		Examples: []string{`continuum detect "You've hit your usage limit. Try again at 5:53 PM."`, `continuum detect --harness gemini "Quota exceeded ... try again in 2h"`, "pbpaste | continuum detect -"},
	},
	{
		Name: "rules", Group: "Tuning", Args: "[options]",
		Summary: "Print the effective rules",
		Detail: `Everything Continuum knows about agents and multiplexers is data: limit
wording, menus to avoid, CLI flags, multiplexer commands. Override or extend
any of it in ~/.continuum/rules.json (merged by name; null deletes a key), no
rebuild needed. A broken override is reported and the built-in rules are used.`,
		Examples: []string{"continuum rules", "continuum rules --defaults > ~/.continuum/rules.json"},
	},
	{
		Name: "run", Group: "Running agents", Args: "[options] [--] COMMAND [ARGS...]",
		Summary: "Run an agent under Continuum's terminal wrapper",
		Detail: `Runs COMMAND in a terminal Continuum owns, passing all input and output
through unchanged (colours, mouse, resizing, paste, Ctrl+C, Ctrl+Z / fg).
Continuum watches the screen for limit messages and types the resume prompt
into this same session when the limit resets. Works in any terminal emulator,
focused or not. The shell hook from ` + "`install`" + ` does this for you automatically.`,
		Examples: []string{"continuum run -- claude", "continuum run --harness generic -- my-agent --model x", "continuum run --choose -- codex"},
	},
	{
		Name: "shell-init", Group: "Running agents", Args: "[zsh|bash|fish|pwsh|powershell]",
		Summary: "Print the shell functions that wrap installed agents",
		Detail: `Prints one function per installed agent (claude, codex, gemini, opencode,
grok, ...) that runs interactive sessions under ` + "`continuum run --auto`" + `. Print
mode, --version, subcommands, pipes and redirects run the agent directly.
The block ` + "`install`" + ` adds to your shell startup file evaluates this at each shell
start, so newly installed agents are picked up automatically. Skip it once
with CONTINUUM_NO_WRAP=1 <agent> or ` + "`command <agent>`" + ` (PowerShell:
$env:CONTINUUM_NO_WRAP=1). Choose the commands with "shell_hook_agents" in
config.json.`,
		Examples: []string{`eval "$(continuum shell-init zsh)"`, "continuum shell-init fish | source", "continuum shell-init pwsh | Out-String | Invoke-Expression"},
	},
	{
		Name: "watch", Group: "Background daemon", Args: "[options]",
		Summary: "Run Continuum in this terminal, showing what it does",
		Detail: `The standalone mode: Continuum runs in the foreground and prints what it
notices and does (stalls, scheduled resumes, resumes, skips), until you press
Ctrl+C. Nothing runs in the background. Hooks and the shell hook keep
collecting events while it isn't running; it catches up on them (up to
catch_up_hours back) when it next runs. A session still open and waiting on
a limit is resumed however long ago it stopped (up to 8 days).

Only one Continuum runs at a time. If the background daemon is running,
` + "`watch`" + ` says so; --takeover stops it and watches here instead.

Install in standalone mode with ` + "`continuum install --standalone`" + `.`,
		Examples: []string{"continuum watch", "continuum watch --debug", "continuum watch --takeover"},
	},
	{
		Name: "logs", Aliases: []string{"log"}, Group: "Background daemon", Args: "[options]",
		Summary: "Show or follow what the background daemon is doing",
		Detail: `Prints the end of ~/.continuum/daemon.log. Levels: info (default) records what
Continuum did; debug (` + "`continuum debug on`" + `, ` + "`watch --debug`" + `, ` + "`daemon --debug`" + `, or
CONTINUUM_DEBUG=1) also records why: every event, check and delivery route.
The log rotates to daemon.log.1 at 5 MB.

--wrapper shows wrapper.log instead: one line for each resume typed into a
terminal (or declined, with the reason), written by the ` + "`continuum run`" + ` wrapper
of that terminal and marked with the wrapper's id and agent. With debug
logging on it also records the limits each wrapper saw and what each resume
decision was based on. --hooks shows hooks.log: one line per agent hook
call, written while debug logging is on. Both rotate at 2 MB.

For a readable record of limits and resumes, use ` + "`continuum history`" + `.`,
		Examples: []string{"continuum logs", "continuum logs -f", "continuum logs -n 200", "continuum logs --grep 4f2c1d9e", "continuum logs --wrapper", "continuum logs --hooks"},
	},
	{
		Name: "start", Group: "Background daemon",
		Summary: "Start the background daemon",
	},
	{
		Name: "stop", Group: "Background daemon",
		Summary: "Stop Continuum: the daemon, and typing into any session",
		Detail: `Stops the background daemon, or ` + "`continuum watch`" + `, and any other daemon still
running for this Continuum folder (one that lost its lock file when
~/.continuum was deleted while it ran). Each finishes the resume it is typing
first, so none is cut off halfway.

Your agent sessions keep running, including those it resumed in the
background. Sessions in Continuum's wrapper (` + "`continuum run`" + `, which the shell
hook starts) keep running too: the wrapper is the session's terminal, so it
ends only when the agent does. Until ` + "`continuum start`" + ` the wrappers type
nothing into them, and ` + "`continuum send`" + ` refuses. An agent started meanwhile,
also in a terminal opened before the stop, runs on its own, not under a
wrapper: in a plain terminal (no tmux, Rex, ...) Continuum can't type into it
once it runs again. Installed --standalone, where stopping is how a watch is
ended, the shell hook keeps wrapping agents.

It stays stopped (hooks don't start it again) until ` + "`continuum start`" + `, or until
your next login if auto-start is on. To keep it from starting at all, use
` + "`continuum disable`" + `. Hooks and wrappers still note limits, so those that reset
meanwhile are caught up when it runs again.`,
	},
	{
		Name: "disable", Group: "Background daemon", Args: "[options]",
		Summary:  "Turn auto-start off: nothing starts the daemon by itself",
		Detail:   "Removes the login item and stops hooks from starting the daemon, and stops it now\n(unless --keep-running). Hooks still note stalls, so limits that reset meanwhile are\ncaught up the next time Continuum runs: `continuum start` (until you stop it or log\nout) or `continuum watch`. `update` keeps this choice. Undo with `continuum enable`.",
		Examples: []string{"continuum disable", "continuum disable --keep-running"},
	},
	{
		Name: "enable", Group: "Background daemon",
		Summary: "Turn auto-start back on (at login, and whenever an agent needs it)",
		Detail:  "Adds the login item back, lets hooks start the daemon, and starts it now. From\nstandalone mode, this switches to background mode.",
	},
	{
		Name: "daemon", Group: "Background daemon", Args: "[options]",
		Summary: "Run the daemon in the foreground (for debugging)",
	},
	{
		Name: "hook", Group: "Internal", Args: "AGENT",
		Summary: "Called by agent hooks (reads the hook payload on stdin)",
		Detail:  "Used by the hooks `install` adds. Always silent and always exits 0, so it can\nnever disturb the agent.",
		Hidden:  true,
	},
	{
		Name: "help", Group: "Internal", Args: "[COMMAND]",
		Summary: "Show help for Continuum or a command",
		Hidden:  true,
	},
}

func findHelp(name string) *helpEntry {
	for i := range helpEntries {
		e := &helpEntries[i]
		if e.Name == name {
			return e
		}
		for _, a := range e.Aliases {
			if a == name {
				return e
			}
		}
	}
	return nil
}

// usageText is the top-level help.
func usageText() string {
	var b strings.Builder
	b.WriteString(`continuum - work never loses its momentum

Keeps AI coding agents (Claude Code, Codex, Grok Build, Muse Code, Cursor CLI,
opencode, Gemini CLI, Antigravity, Aider and more) working through usage limits and API outages. When an agent
stalls, Continuum waits for the limit to reset and continues the same session,
in place: never a copy, never a new session. Works in any terminal, with the
window unfocused or the screen locked.

Usage:
  continuum                     the interactive menu (in a terminal)
  continuum <command> [options] [arguments]
  continuum <command> -h        help for a command

`)
	byGroup := map[string][]helpEntry{}
	for _, e := range helpEntries {
		if !e.Hidden {
			byGroup[e.Group] = append(byGroup[e.Group], e)
		}
	}
	for _, g := range groups {
		list := byGroup[g]
		if len(list) == 0 {
			continue
		}
		b.WriteString(g + ":\n")
		for _, e := range list {
			fmt.Fprintf(&b, "  %-12s %s\n", e.Name, e.Summary)
		}
		b.WriteString("\n")
	}
	b.WriteString(`Getting started:
  continuum install --dry-run     see what install would change
  continuum install               set everything up
  continuum doctor                check it

Files live in ~/.continuum (set CONTINUUM_HOME to move them): config.json,
scope.json, rules.json (overrides), history.jsonl (continuum history),
daemon.log (continuum logs; continuum debug lists every log).
Documentation: README.md, and docs/ in the source repository.
`)
	return b.String()
}

// printHelp writes a command's help. fs, if given, supplies the options.
func printHelp(w io.Writer, name string, fs *flag.FlagSet) {
	e := findHelp(name)
	if e == nil {
		fmt.Fprintf(w, "continuum: no help for %q\n\n%s", name, usageText())
		return
	}
	fmt.Fprintf(w, "continuum %s - %s\n\nUsage:\n  continuum %s", e.Name, e.Summary, e.Name)
	if e.Args != "" {
		fmt.Fprint(w, " "+e.Args)
	}
	fmt.Fprintln(w)
	if len(e.Aliases) > 0 {
		var al []string
		for _, a := range e.Aliases {
			if !strings.HasPrefix(a, "-") {
				al = append(al, a)
			}
		}
		if len(al) > 0 {
			fmt.Fprintf(w, "  (also: %s)\n", strings.Join(al, ", "))
		}
	}
	if e.Detail != "" {
		fmt.Fprintf(w, "\n%s\n", indent(e.Detail, "  "))
	}
	if len(e.ArgsHelp) > 0 {
		fmt.Fprintln(w, "\nArguments:")
		for _, a := range e.ArgsHelp {
			fmt.Fprintf(w, "  %-10s %s\n", a[0], a[1])
		}
	}
	fmt.Fprintln(w, "\nOptions:")
	if fs != nil {
		var names []string
		fs.VisitAll(func(f *flag.Flag) { names = append(names, f.Name) })
		sort.Strings(names)
		for _, n := range names {
			f := fs.Lookup(n)
			left := "--" + f.Name
			if len(f.Name) == 1 {
				left = "-" + f.Name
			}
			if !isBoolFlag(f) {
				left += " " + valueName(f)
			}
			desc := f.Usage
			if !isBoolFlag(f) {
				_, desc = flag.UnquoteUsage(f)
			}
			if !isBoolFlag(f) && f.DefValue != "" {
				desc += " (default " + f.DefValue + ")"
			}
			fmt.Fprintf(w, "  %-22s %s\n", left, wrapText(desc, 25, 80))
		}
	}
	fmt.Fprintf(w, "  %-22s %s\n", "-h, --help", "Show this help.")
	if len(e.Examples) > 0 {
		fmt.Fprintln(w, "\nExamples:")
		for _, x := range e.Examples {
			fmt.Fprintln(w, "  "+x)
		}
	}
}

func isBoolFlag(f *flag.Flag) bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

func valueName(f *flag.Flag) string {
	if name, _ := flag.UnquoteUsage(f); name != "" {
		return strings.ToUpper(name)
	}
	return "VALUE"
}

func indent(s, pre string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = pre + l
		}
	}
	return strings.Join(lines, "\n")
}

// wrapText wraps s to width, indenting continuation lines by col.
func wrapText(s string, col, width int) string {
	words := strings.Fields(s)
	var b strings.Builder
	n := col
	for i, w := range words {
		if i > 0 {
			if n+1+len(w) > width {
				b.WriteString("\n" + strings.Repeat(" ", col))
				n = col
			} else {
				b.WriteByte(' ')
				n++
			}
		}
		b.WriteString(w)
		n += len(w)
	}
	return b.String()
}

// errHelpShown means help was printed: exit 0 quietly.
var errHelpShown = errors.New("help shown")

// newFlagSet returns a flag set whose -h/--help prints the command's help.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

// parseFlags parses args, printing help for -h/--help.
func parseFlags(fs *flag.FlagSet, args []string) error {
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		printHelp(os.Stdout, fs.Name(), fs)
		return errHelpShown
	}
	if err != nil {
		return fmt.Errorf("%v (see `continuum %s -h`)", err, fs.Name())
	}
	return nil
}

// flagCommands lists the commands that parse options; their help shows them.
var flagCommands = map[string]bool{"send": true, "sent": true, "this": true, "agent-guide": true, "disable": true, "enable": true, "status": true, "sessions": true, "diagnose": true, "watch": true, "logs": true, "history": true, "install": true, "update": true, "uninstall": true, "run": true, "list": true, "detect": true, "rules": true, "daemon": true}

// subcommandCommands have subcommands with their own options; their help
// text documents every option.
var subcommandCommands = map[string]bool{"message": true}

// wantsHelp reports whether args ask for help: -h/--help/help before any
// "--" (and, for run, before the agent's own command).
func wantsHelp(cmd string, args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" || a == "-help" {
			return true
		}
		if cmd == "run" && !strings.HasPrefix(a, "-") {
			return false
		}
	}
	return false
}

# Continuum

**When your AI coding agent hits its usage limit, Continuum picks the work back up
after the limit resets.**

Continuum watches Claude Code, Codex, Grok Build, Muse Code, Cursor CLI, OpenCode and
other coding agents. When one stops on a usage limit or a temporary API error,
Continuum waits for the reset and resumes the same conversation. It can resume a
closed conversation when the agent supports it. It does that only while the agent
is open somewhere (its CLI or its desktop app), unless you turn on background
resumes with `continuum background on`.

Monitoring, scheduling and quota checks use no model tokens. A resume sends a
prompt to your agent and the resumed turn uses your plan or API credits as usual.

```
You've hit your session limit · resets 10am
                                  ⋮   (Continuum waits)
10:01  › continue
```

- **Any terminal:** Terminal, iTerm2, Ghostty, VS Code, tmux, screen, zellij, Rex, and more.
- **Safe:** it types only into the session's own agent, never into a shell, an editor, a
  menu or an approval prompt, and it never retries billing or sign-in errors.
- **Optional agent skill:** ask one "don't auto-resume this session" or "when you
  resume, re-run the tests first".
- **Local:** Continuum keeps session data on your machine. macOS, Linux and Windows.

## Queued prompts and usage resets

Some agents let you queue follow-up prompts while a turn is running. Codex CLI and
GitHub Copilot CLI queue these follow-ups for the next turn. Whether a queued prompt
waits for a usage reset depends on the client.
[Codex CLI queue](https://learn.chatgpt.com/docs/cli/reference) ·
[GitHub Copilot CLI queue](https://docs.github.com/en/copilot/how-tos/copilot-cli/use-copilot-cli/steer-agents#queue-a-prompt-to-be-processed-next)

Claude Code can wait in an eligible interactive session signed in with a claude.ai
subscription and continue the interrupted task after the reset. Keep the session
open for this to work. If you send a new prompt during the wait, Claude Code submits
it immediately and starts waiting again if it hits the limit.
[Claude Code usage-limit behavior](https://code.claude.com/docs/en/interactive-mode#wait-for-a-usage-limit-to-reset)

Continuum schedules a resume for a stalled session and skips it if the session has
already continued. For Claude Code, it gives the running agent five minutes by
default after a known reset to continue on its own. [Grace period settings](docs/cli.md#grace)

While Codex sessions are waiting for a known reset, Continuum checks quota through
the signed-in Codex CLI. It can pick up banked and provider-issued resets even
while Codex is idle. When a weekly limit is hit and the account holds a banked
reset (Codex, Claude Code, Antigravity CLI), Continuum tells you, so you can spend
it instead of waiting days. It never spends one itself. [How early reset detection works](docs/how-it-works.md#how-it-works)

## Install

Download the matching binary for macOS, Linux or Windows (amd64 or arm64).
Use `darwin-arm64` for Apple silicon and `darwin-amd64` for Intel Macs.
[Latest release](https://github.com/gmkbenjamin/continuum/releases/latest)

```sh
chmod +x continuum-darwin-arm64
xattr -d com.apple.quarantine continuum-darwin-arm64   # macOS: the download isn't notarized
./continuum-darwin-arm64 install
```

On Linux, use your binary name and skip `xattr`. On Windows, run
`continuum-windows-amd64.exe install` from the download folder in Command Prompt,
or use the arm64 executable.

To build from source with Go 1.26 or later, run `make build`. It prints the
binary's path: `$TMPDIR/project-builds/continuum/dist`, or `dist/` (linked as
`./continuum`) when `TMPDIR` is unset or you pass `DIST_DIR=dist`.
[Get Go](https://go.dev/dl/)

`install` lists everything it will change and asks first. Choose **background**
(recommended: starts at login) or **standalone** (works only while `continuum watch` is
open). Then open a new terminal tab.

## Use

There's nothing to do: when a limit resets, the session continues and you get a
notification. Run `continuum` on its own for a menu, or:

```sh
continuum status            # confirmed open sessions, pending resumes, and their coverage
continuum list              # scheduled and recent resumes
continuum resume-now <id>   # don't wait for the reset (`all`: every waiting session)
continuum cancel <id>       # leave a session stalled
continuum closed off        # track and resume open sessions only (`on` restores default)
continuum background on     # resume closed sessions even with the agent not open anywhere
continuum dismiss closed    # remove closed sessions already shown in status
continuum history           # what Continuum did, in plain words
continuum doctor            # check everything
```

```sh
continuum stop              # stop until `continuum start`, or your next login
continuum start             # start again
continuum disable           # no auto-start at all (`continuum enable` undoes it)
```

Stopping Continuum never stops your agent sessions, including those it resumed in
the background. Sessions under its wrapper (`continuum run`) keep running too: the
wrapper is their terminal, so it stays until the agent exits, and types nothing into
them until `continuum start`. `update` leaves a daemon you stopped stopped.

**Choose agents.** Every agent is covered unless you pick some. An agent that is off
is left alone: no hooks or skill in its folder, no shell hook, no resumes, and
Continuum never runs it or starts it as a child process.

```sh
continuum agents                  # which agents are installed, and which are covered
continuum agents only claude      # just Claude Code; agents installed later stay off
continuum agents off codex agy    # every agent except these
continuum agents all              # every agent again
```

`continuum install --agents claude` chooses at install time.

**Choose sessions.** Every session is covered unless you narrow it:

```sh
continuum scope chosen      # only sessions you choose…
continuum choose <name|folder>
continuum exclude <name|folder>   # …or never these
continuum scope all
```

**Resume messages.** Continuum types `continue`. Change what's typed, for everything
or one agent, folder or session (`{agent}` and `{folder}` are filled in):

```sh
continuum message set "Limit reset. Re-read the plan, then continue in {folder}."
continuum message set --session api-refactor "Finish the migration only, then stop."
```

Or have it pick a phrase at random each time, so a resume reads like something you
typed ("carry on", "keep going", "pick up where you left off", …), from the built-in
phrases or your own:

```sh
continuum message random on
continuum message random add "ok, back to it"   # once you add one, only yours are used
continuum message random off                    # back to "continue"
```

## Send a session a message

`continuum send` types a prompt into another session now and can wait for its
reply. Use it from a script, or let one agent ask another:

```sh
continuum send api-refactor "Run the tests and tell me what fails."
continuum send 1a2b3c4d --wait "What are you working on? One line."   # prints the reply
continuum sent                    # what was sent in the last day, and the replies
continuum sent 7f3a91c2 --wait    # a reply, when it comes
```

It uses the same routes as a resume. These include Continuum's wrapper, the
session's tmux, Rex or zellij pane, the Codex app server (which also reaches
the Codex app), and the agent's own resume command for a closed session. It
never types into a session that is working on a turn, or over a draft or a
menu it recognises; it waits until the session is free. Replies come from the agent's Stop hook (Claude Code, Codex,
Grok Build, Muse Code, the Cursor CLI, Antigravity CLI), else its transcript
(Claude Code, Codex), else its screen. A
session open in Claude's desktop app can't be typed into.

Agents can send messages only once you allow it, for every session or for
some:

```sh
continuum agent-send on                     # any session accepts messages from agents
continuum agent-send on api-refactor ~/web  # only these
continuum agent-send off                    # the default
```

Only a person can turn it on. An agent's message starts with a note naming
the session that sent it. Two sessions can exchange at most 10 messages in 30
minutes, so agents can't keep each other busy. These are guards against
mistakes, not a security boundary.

## From your agent

Agents control Continuum through their shell, and `this` means their own session:

```sh
continuum this                    # this session's state and message
continuum exclude this            # don't auto-resume it
continuum message set --session this "Re-run the failing tests, then continue."
continuum send api-refactor --wait "Is the migration done?"   # once you allow it
```

Use `continuum update --with-skill` if you want to manage Continuum by asking
your agent. Agents may include the skill description in their context. New
installs skip it by default. To remove it, run `continuum update --no-skill`.

## History and troubleshooting

`continuum history` is the record for people: each limit, when its resume was planned,
how it was delivered, and anything that was skipped or needs you, with the reason.

```
Today, Saturday 12 December
  08:42  Codex · api-server · 01a25fc9  ⏸ hit its usage limit · resume planned for Thu 18:40, when it resets
  15:00  Codex · api-server · 01a25fc9  ⏩ limit back early: Codex reports included usage is available again · resume moved up to 15:01 from Thu 18:40
  15:01  Codex · api-server · 01a25fc9  ▶ resumed · typed into its terminal
```

```sh
continuum history api-server        # one session or folder (`this` from an agent)
continuum history --since yesterday
```

When something goes wrong, the logs say why:

```sh
continuum debug on                  # log every event, check and delivery route
continuum logs -f                   # the daemon; `--wrapper` for what was typed in a terminal
continuum diagnose -o report.md     # one report for a bug report, personal details removed
continuum debug off
```

Debug logging applies within seconds, without restarting anything.
[Troubleshooting](docs/how-it-works.md#troubleshooting)

## Supported agents

- **Fully:** Claude Code (CLI, IDE, Desktop), Codex (CLI, app), Grok Build, Muse Code.
- **With hooks:** Cursor CLI (`agent`), which reports its sessions; limits are read
  off its screen.
- **OpenCode:** terminal support and an optional shared server connection for the
  desktop app and CLI. [OpenCode setup](docs/agents.md#opencode-desktop-and-cli)
- **In any terminal:** Gemini CLI, Antigravity CLI, Qwen Code, Aider, GitHub
  Copilot CLI and more: [the full list](docs/agents.md).
- **Not covered:** agents inside an editor window (the Cursor, Windsurf and Antigravity
  editors' own agents, VS Code Copilot Chat). Their command-line agents work.

## Update and uninstall

```sh
./continuum-darwin-arm64 update   # a newly downloaded version, keeping your choices
continuum uninstall               # remove it all; keep your settings
continuum uninstall --purge       # and delete settings, history and backups
```

Both show what they'll change and ask first. A settings file you haven't changed since
install gets back its exact original bytes.

## Limitations

- A sleeping computer can't resume anything. Continuum keeps it awake while a resume is
  near, but closing a laptop lid on battery still sleeps it; overdue resumes run on wake.
- Continuum sends a notification when a session is still open and no delivery
  route can reach it.
- WezTerm, kitty and Ghostty have limited end-to-end test coverage.

## More

[How it works](docs/how-it-works.md) · [Settings](docs/configuration.md) ·
[Agents](docs/agents.md) · [Commands](docs/cli.md) · [Changelog](CHANGELOG.md)

Run `make test` for unit tests and `make integration` for the Unix terminal suite.
`scripts/build-all.sh` builds all six binaries and writes checksums, in the same
folder as `make build`.

package main

// install, update and uninstall: Continuum's whole footprint outside its own
// folder, and how it is added, refreshed and removed.
//
//   outside ~/.continuum            added by       refreshed by        removed by
//   agent hooks (settings files)    install        update, the daemon  uninstall
//   shell hook block (rc files)     install        update              uninstall
//   login item (launchd/systemd/…)  install        update              uninstall
//   ~/.local/bin/continuum link     install        update              uninstall
//   backups *.continuum-backup-*    install        -                   uninstall --purge
//   ~/.continuum (binary, data)     install        -                   uninstall --purge

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/daemon"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/hooks"
	"github.com/continuum-dev/continuum/internal/rules"
	"github.com/continuum-dev/continuum/internal/service"
)

type installOptions struct {
	Copy, Shell, Service, Dry bool
	Standalone                bool // no background daemon: `continuum watch` only
	NoAutostart               bool // `continuum disable`: background mode, started by hand only
	NoSkill                   bool // don't give agents the Continuum skill
	Only                      string
	Agents                    []string // --agents: cover only these (config "harnesses")
	Update                    bool     // re-applying a previous install
}

const withSkillHelp = "Install the optional agent skill. Agents can include its description in their model context."
const noSkillHelp = "Remove Continuum's installed agent skill. Monitoring and auto-resume work without it."

func cmdInstall(args []string) error {
	fs := newFlagSet("install")
	noService := fs.Bool("no-service", false, "Do not add the login item; the daemon is started now but not at the next login.")
	noCopy := fs.Bool("no-copy", false, "Use this binary where it is instead of copying it to ~/.continuum/bin.")
	dry := fs.Bool("dry-run", false, "Show what would change, and change nothing.")
	only := fs.String("only", "", "Comma-separated `AGENTS` to add hooks for, e.g. claude,codex (default: every installed agent that has hooks).")
	agents := fs.String("agents", "", "Comma-separated `AGENTS` Continuum covers, e.g. claude or claude,codex; it leaves every other agent alone: no hooks, no shell hook, no resumes (default: every agent; `continuum agents` changes it later).")
	withSkill := fs.Bool("with-skill", false, withSkillHelp)
	noSkill := fs.Bool("no-skill", false, noSkillHelp)
	noShell := fs.Bool("no-shell", false, "Do not add the shell hook. Without it, agents in plain terminals (no tmux etc.) can only be resumed if started with `continuum run`.")
	standalone := fs.Bool("standalone", false, "Don't run in the background: no login item, and hooks never start a daemon. Continuum works while `continuum watch` is open in a terminal.")
	background := fs.Bool("background", false, "Run in the background, started at login (the default; skips the question).")
	yes := fs.Bool("yes", false, "Don't ask for confirmation; go ahead (for scripts). Also -y.")
	fs.BoolVar(yes, "y", false, "Same as --yes.")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *noSkill && *withSkill {
		return errors.New("choose either --with-skill or --no-skill")
	}
	if *standalone && *background {
		return errors.New("choose either --standalone or --background")
	}
	o := installOptions{Copy: !*noCopy, Shell: !*noShell, Service: !*noService, Only: *only, Standalone: *standalone, NoSkill: !*withSkill}
	if strings.TrimSpace(*agents) != "" {
		r, err := rules.Cached(core.GetPaths().Rules)
		if err != nil {
			return err
		}
		if o.Agents, err = resolveAgents(r, []string{*agents}); err != nil {
			return err
		}
	}
	if !*standalone && !*background && !*yes && !*dry && stdinIsTerminal() {
		s, err := askMode(os.Stdin)
		if err != nil {
			return err
		}
		o.Standalone = s
	}
	if o.Standalone {
		o.Service = false
	}
	return planAndInstall(o, *dry, *yes, "Continuum will make these changes:", "Install Continuum?")
}

// installSettings loads the settings install works from; --agents applies
// on top (saved to config.json when install goes ahead).
func installSettings(p core.Paths, o installOptions) (core.Config, *rules.Rules, error) {
	cfg, err := core.LoadConfig(p.Config)
	if err != nil {
		return cfg, nil, fmt.Errorf("load %s: %w", p.Config, err)
	}
	if len(o.Agents) > 0 {
		cfg.Harnesses = chosenAgents(o.Agents)
	}
	r, err := rules.Cached(p.Rules)
	return cfg, r, err
}

// planAndInstall shows what install (or update) will do, asks, and does it.
func planAndInstall(o installOptions, dry, yes bool, title, question string) error {
	p := core.GetPaths()
	cfg, r, err := installSettings(p, o)
	if err != nil {
		return err
	}
	printPlan(os.Stdout, title, installPlanItems(o, p, cfg, r), installFooterFor(cfg, r))
	if dry {
		fmt.Println("(dry run: nothing was changed)")
		return nil
	}
	if err := confirm(question, yes, os.Stdin); err != nil {
		if errors.Is(err, errDeclined) {
			fmt.Println("Cancelled. Nothing was changed.")
			return nil
		}
		return err
	}
	return doInstall(o)
}

// installOptionsFromRecord: the choices made at install, which update keeps.
func installOptionsFromRecord(rec *daemon.Install) installOptions {
	return installOptions{Copy: rec.Copy || rec.Version == "", Shell: rec.Shell || rec.Version == "",
		Service: (rec.Service || rec.Version == "") && !rec.Standalone && !rec.NoAutostart, Only: rec.Only, Update: true,
		Standalone: rec.Standalone, NoAutostart: rec.NoAutostart && !rec.Standalone, NoSkill: rec.NoSkill}
}

func cmdUpdate(args []string) error {
	fs := newFlagSet("update")
	withSkill := fs.Bool("with-skill", false, withSkillHelp)
	noSkill := fs.Bool("no-skill", false, noSkillHelp)
	dry := fs.Bool("dry-run", false, "Show what would change, and change nothing.")
	yes := fs.Bool("yes", false, "Don't ask for confirmation; go ahead (for scripts). Also -y.")
	fs.BoolVar(yes, "y", false, "Same as --yes.")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	p := core.GetPaths()
	rec, ok := daemon.LoadInstall(p)
	if !ok {
		return errors.New("Continuum is not installed here; run `continuum install`")
	}
	o := installOptionsFromRecord(rec)
	if *noSkill && *withSkill {
		return errors.New("choose either --with-skill or --no-skill")
	}
	if *noSkill || *withSkill {
		o.NoSkill = *noSkill
	}
	title := fmt.Sprintf("Updating Continuum %s → %s, with the choices you made at install. These changes will be made:", orUnknown(rec.Version), core.Version)
	return planAndInstall(o, *dry, *yes, title, "Update Continuum?")
}

func orUnknown(v string) string {
	if v == "" {
		return "(earlier version)"
	}
	return v
}

func doInstall(o installOptions) error {
	p := core.GetPaths()
	if err := p.Ensure(); err != nil {
		return err
	}
	cfg, r, err := installSettings(p, o)
	if err != nil {
		return err
	}
	if len(o.Agents) > 0 && !o.Dry {
		if err := setConfigKey(p, "harnesses", cfg.Harnesses); err != nil {
			return err
		}
		fmt.Println("agents:    Continuum covers " + agentsSummary(cfg, r))
	}
	if !o.Dry {
		cfg, err = pinAgentHomes(p, cfg)
		if err != nil {
			return err
		}
		_ = os.Remove(p.Uninstalled())
	}
	bin := self()
	if o.Copy {
		name := "continuum"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		dst := filepath.Join(p.Home, "bin", name)
		if !o.Dry {
			if err := copySelf(dst); err != nil {
				return fmt.Errorf("copy binary: %w", err)
			}
		}
		bin = dst
		fmt.Println("binary:   ", tildePath(bin))
		linkIntoPath(bin, o.Dry)
	}

	want := map[string]bool{}
	for _, h := range strings.Split(o.Only, ",") {
		if h = strings.TrimSpace(h); h != "" {
			want[h] = true
		}
	}
	var hooked []string
	for _, t := range hooks.Targets(cfg) {
		if !cfg.HarnessEnabled(t.Harness) {
			// An agent Continuum doesn't cover: its folder is left alone,
			// and hooks an earlier install added there are taken out.
			if st, _ := hooks.Status(t, ""); st != hooks.StateMissing {
				verb := "hooks removed from"
				if o.Dry {
					verb = "would have removed hooks from"
				} else if _, err := hooks.Uninstall(t, false); err != nil {
					fmt.Printf("%-10s %v\n", t.Harness+":", err)
					continue
				}
				fmt.Printf("%-10s %s %s (not covered: `continuum agents`)\n", t.Harness+":", verb, tildePath(t.Path))
			}
			continue
		}
		if len(want) > 0 && !want[t.Harness] {
			continue
		}
		h := r.Harness(t.Harness)
		_, binErr := deliver.Binary(cfg, h)
		_, dirErr := os.Stat(filepath.Dir(t.Path))
		if binErr != nil && (dirErr != nil || h.HookRequiresCLI) && len(want) == 0 {
			fmt.Printf("%-10s not found, skipped\n", t.Harness+":")
			continue
		}
		before, _ := hooks.Status(t, bin)
		changed, err := hooks.Install(t, bin, o.Dry)
		if err != nil {
			fmt.Printf("%-10s %v\n", t.Harness+":", err)
			continue
		}
		hooked = append(hooked, t.Harness)
		verb := map[string]string{hooks.StateMissing: "hooks added to", hooks.StatePartial: "hooks completed in", hooks.StateOutdated: "hooks updated in"}[before]
		if !changed || verb == "" {
			verb = "hooks up to date in"
		} else if o.Dry {
			verb = "would have " + verb
		}
		fmt.Printf("%-10s %s %s\n", t.Harness+":", verb, tildePath(t.Path))
	}

	if o.Shell {
		for _, line := range installShell(bin, o.Dry) {
			fmt.Println(line)
		}
	}
	if o.NoSkill {
		if err := removeSkills(cfg, o.Dry); err != nil {
			return err
		}
	} else if r != nil {
		for _, c := range skillCandidates(cfg) {
			if !cfg.HarnessEnabled(c.harness) && ourSkill(c.dir) {
				if !o.Dry {
					_ = os.Remove(skillFile(c.dir))
					_ = os.Remove(c.dir)
					_ = os.Remove(filepath.Dir(c.dir))
				}
				fmt.Printf("%-10s %s %s (not covered: `continuum agents`)\n", "skill:", map[bool]string{true: "would remove", false: "removed"}[o.Dry], tildePath(c.dir))
			}
		}
		for _, line := range installSkills(cfg, r, bin, o.Dry) {
			fmt.Println(line)
		}
	}
	wasRunning := false
	// You stopped the daemon (`continuum stop`): an update keeps it stopped,
	// until you start it or log in again. A fresh install starts it.
	keepStopped := o.Update && stoppedByUser(p) && !daemonRunning(p)
	if !o.Dry {
		syncAgentsOff(p)
		if err := saveInstall(p, &daemon.Install{
			Bin: bin, Hooks: hooked, At: time.Now(), Version: core.Version,
			Shell: o.Shell, Service: o.Service, Copy: o.Copy, Only: o.Only, Standalone: o.Standalone, NoAutostart: o.NoAutostart, NoSkill: o.NoSkill,
		}); err != nil {
			return fmt.Errorf("save install record: %w", err)
		}
		// A daemon still running an older binary would keep old behaviour:
		// stop it so the new one takes over (or, in standalone mode, so
		// nothing runs in the background).
		if wasRunning = daemonRunning(p); wasRunning {
			if o.Service && !o.Standalone && !o.NoAutostart && serviceInstalled(p) {
				// Replace the login item first: systemd applies the unit's
				// KillMode as the daemon stops, and an older unit would end
				// the sessions it resumed in the background.
				if _, err := serviceInstall(bin, p, false); err != nil {
					return fmt.Errorf("install login item: %w", err)
				}
			}
			if !stopRunning(p) || daemonRunning(p) {
				return errors.New("the previous daemon is still running; retry the update after it stops")
			}
			if o.Standalone {
				fmt.Println("daemon:    background daemon stopped (standalone mode)")
			}
		}
		if o.Standalone || o.NoAutostart {
			if err := setConfigKey(p, "autostart_daemon", false); err != nil {
				return err
			}
			if serviceInstalled(p) {
				if err := serviceUninstall(p); err != nil {
					return err
				}
				fmt.Println("service:   login item removed (" + map[bool]string{true: "standalone mode", false: "auto-start is off"}[o.Standalone] + ")")
			}
		} else {
			if err := setConfigKey(p, "autostart_daemon", nil); err != nil {
				return err
			}
		}
	}
	if o.Standalone {
		// nothing runs in the background
	} else if o.NoAutostart {
		// started by hand only: keep it running if it was
		if wasRunning && !o.Dry {
			if startErr := startDaemon(bin); startErr != nil {
				return startErr
			}
		}
	} else if o.Service {
		if o.Dry {
			plan, err := service.MakePlan(bin, p)
			if err != nil {
				fmt.Println("service:  ", err)
			} else if plan.File != "" {
				fmt.Println("service:   would write", plan.File)
			} else if len(plan.Commands) > 0 {
				fmt.Println("service:   would run", strings.Join(plan.Commands[0], " "))
			}
		} else if plan, err := serviceInstall(bin, p, !keepStopped); err != nil {
			if !keepStopped {
				if startErr := startDaemon(bin); startErr != nil {
					return errors.Join(err, startErr)
				}
			}
			return fmt.Errorf("install login item: %w", err)
		} else {
			if !keepStopped {
				if err := waitForDaemon(p, 0); err != nil {
					return err
				}
			}
			where := plan.File
			if where == "" {
				where = "scheduled task Continuum"
			}
			fmt.Println("service:   starts at login via", tildePath(where))
		}
	} else if !o.Dry && !keepStopped {
		if startErr := startDaemon(bin); startErr != nil {
			return startErr
		}
	}
	if keepStopped && !o.Dry {
		fmt.Println("daemon:    left stopped, as you stopped it (`continuum start` starts it)")
	}
	if o.Dry {
		return nil
	}
	if o.NoAutostart {
		fmt.Println()
		fmt.Printf("✅ Continuum is updated to %s. Auto-start is off (`continuum disable`):\n", core.Version)
		fmt.Println("   it runs only after `continuum start`; `continuum enable` turns auto-start back on.")
		return nil
	}
	if o.Standalone {
		fmt.Println()
		fmt.Println("✅ Continuum is installed in standalone mode. Nothing runs in the background.")
		fmt.Println("   Run `continuum watch` in a terminal whenever you want stalled sessions")
		fmt.Println("   resumed; it shows what it does. Events are collected in the meantime.")
		return nil
	}
	fmt.Println()
	if o.Update {
		fmt.Printf("✅ Continuum is updated to %s. Covered:\n", core.Version)
	} else {
		fmt.Println("✅ Continuum is on. Covered from now on:")
	}
	for _, line := range coverageSummary(r) {
		fmt.Println("   • " + line)
	}
	fmt.Println()
	if !o.Update {
		fmt.Println("Nothing else to do. When a limit resets, the session continues by itself, in")
		fmt.Println("place. Open a new terminal tab to load the shell hook. Useful later:")
		fmt.Println("   continuum status      what's waiting      continuum doctor   full check")
		fmt.Println("   continuum scope       all or chosen        continuum -h       every command")
	}
	return nil
}

// pinAgentHomes notes in config.json the agents' folders this shell names
// ($CLAUDE_CONFIG_DIR, $CODEX_HOME, $GROK_HOME). The daemon started at login
// doesn't see those variables: without this it would watch the default
// folders, and put hooks back into a settings file you don't use.
func pinAgentHomes(p core.Paths, cfg core.Config) (core.Config, error) {
	home, _ := os.UserHomeDir()
	for _, a := range []struct {
		key, env, name, def string
		set                 *string
	}{
		{"claude_home", "CLAUDE_CONFIG_DIR", "Claude Code", ".claude", &cfg.ClaudeHome},
		{"codex_home", "CODEX_HOME", "Codex", ".codex", &cfg.CodexHome},
		{"grok_home", "GROK_HOME", "Grok Build", ".grok", &cfg.GrokHome},
		{"muse_home", "XDG_CONFIG_HOME", "Muse Code", filepath.Join(".config", "muse"), &cfg.MuseHome},
		{"antigravity_data_dir", "ANTIGRAVITY_APP_DATA_DIR", "Antigravity CLI", filepath.Join(".gemini", "antigravity-cli"), &cfg.AntigravityData},
	} {
		dir := os.Getenv(a.env)
		if a.key == "muse_home" && dir != "" {
			// Muse Code keeps its settings in $XDG_CONFIG_HOME/muse; noted
			// only when that is a real Muse folder (the variable is common).
			if !filepath.IsAbs(dir) || !exists(filepath.Join(dir, "muse")) {
				continue
			}
			dir = filepath.Join(dir, "muse")
		}
		if a.key == "antigravity_data_dir" && dir != "" {
			if !core.IsAntigravityCLIDataDir(dir, os.Getenv("ANTIGRAVITY_LS_VERSION")) {
				continue
			}
		}
		if dir == "" || *a.set != "" {
			continue
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		if filepath.Clean(dir) == filepath.Join(home, a.def) {
			continue // the default: nothing to note
		}
		if err := setConfigKey(p, a.key, dir); err != nil {
			return cfg, err
		}
		*a.set = dir
		fmt.Printf("%-10s %s's folder is %s ($%s); noted in config.json for the daemon\n", "settings:", a.name, tildePath(dir), a.env)
	}
	return cfg, nil
}

func cmdUninstall(args []string) error {
	fs := newFlagSet("uninstall")
	dry := fs.Bool("dry-run", false, "Show what would change, and change nothing.")
	purge := fs.Bool("purge", false, "Also delete ~/.continuum (the binary, settings, scope, history, logs) and the backups Continuum saved of your settings files. Without it, those are kept so a later install picks up where you left off.")
	yes := fs.Bool("yes", false, "Don't ask for confirmation; go ahead (for scripts). Also -y.")
	fs.BoolVar(yes, "y", false, "Same as --yes.")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	p := core.GetPaths()
	cfg, _ := core.LoadConfig(p.Config)
	items := uninstallPlanItems(p, cfg, *purge)
	changes := 0
	for _, it := range items {
		if it.Action != "keep" && it.Action != "none" {
			changes++
		}
	}
	if changes == 0 {
		fmt.Println("Continuum isn't installed here: there is nothing to remove.")
		// Uninstalled by an older version: terminals opened before may
		// still run agents under the shell hook.
		if !*dry && markUninstalled(p) {
			fmt.Println("Terminals opened while it was installed now run agents on their own, not under")
			fmt.Printf("Continuum (noted in %s; `continuum install` undoes it).\n", tildePath(p.Uninstalled()))
		}
		return nil
	}
	// The binary terminals opened before call, read before the record goes.
	var hookBin string
	if rec, ok := daemon.LoadInstall(p); ok {
		hookBin = rec.Bin
	}
	printPlan(os.Stdout, "Continuum will make these changes:", items, []string{"Agent sessions running right now keep working normally; they just won't be resumed after a limit any more."})
	if *dry {
		fmt.Println("(dry run: nothing was changed)")
		return nil
	}
	if err := confirm("Uninstall Continuum?", *yes, os.Stdin); err != nil {
		if errors.Is(err, errDeclined) {
			fmt.Println("Cancelled. Nothing was changed.")
			return nil
		}
		return err
	}
	say := func(what, msg string) { fmt.Printf("%-10s %s\n", what+":", msg) }

	// 1. Stop the daemon and remove the login item first, so nothing re-adds
	// what is removed next. The daemon goes first, and gracefully: removing
	// the login item kills a daemon it started a few seconds later, even
	// halfway through typing a resume.
	if anyDaemon(p) {
		if !stopDaemon(p) {
			return errors.New("the daemon hasn't stopped yet: it is finishing a resume. Nothing was removed; run `continuum uninstall` again in a minute")
		}
		say("daemon", "stopped")
	}
	if service.Installed(p) {
		if err := service.Uninstall(p); err != nil {
			say("service", err.Error())
		} else {
			say("service", "login item removed")
		}
	}

	// 2. Agent hooks: every Continuum hook, in every event, any version.
	restoreFailed := false
	for _, t := range hooks.Targets(cfg) {
		changed, err := hooks.Uninstall(t, false)
		switch {
		case err != nil:
			restoreFailed = true
			say(t.Harness, err.Error())
		case changed:
			say(t.Harness, "removed its hooks from "+tildePath(t.Path))
		}
	}
	// The agents' Continuum skill.
	if err := removeSkills(cfg, false); err != nil {
		return err
	}
	// 3. Shell hook blocks, in every shell's startup file.
	for _, line := range uninstallShell(false) {
		if strings.Contains(line, "left alone") || strings.Contains(line, ": open ") || strings.Contains(line, "denied") {
			restoreFailed = true
		}
		fmt.Println(line)
	}
	// 4. The ~/.local/bin link.
	home, _ := os.UserHomeDir()
	link := filepath.Join(home, ".local", "bin", "continuum")
	if target, err := os.Readlink(link); err == nil && strings.Contains(target, ".continuum") {
		os.Remove(link)
		say("link", "removed "+tildePath(link))
	}
	os.Remove(daemon.InstallPath(p))
	markUninstalled(p)

	// 5. --purge: backups and Continuum's own folder.
	if *purge {
		var backups []string
		for _, t := range hooks.Targets(cfg) {
			backups = append(backups, hooks.Backups(t.Path)...)
		}
		for _, rc := range allRCs() {
			m, _ := filepath.Glob(rc.Path + ".continuum-backup-*")
			backups = append(backups, m...)
		}
		switch {
		case restoreFailed && len(backups) > 0:
			// They may be the only copy of a file Continuum couldn't put back.
			say("backups", fmt.Sprintf("kept %d backup(s) of your settings files, because a file above couldn't be restored", len(backups)))
		case len(backups) > 0:
			for _, b := range backups {
				os.Remove(b)
			}
			say("backups", fmt.Sprintf("deleted %d backup(s) of your settings files", len(backups)))
		}
		if err := purgeHome(p.Home); err != nil {
			say("data", "not all deleted: "+err.Error())
		} else {
			say("data", "deleted "+tildePath(p.Home))
		}
	}

	// 6. Check nothing is left behind.
	left := leftovers(p, cfg, *purge)
	// A binary outside the folder (install --no-copy) outlives the purge,
	// and terminals opened before still call it: they need the note. Kept
	// after the check, which would create the daemon's lock file in it.
	if *purge && hookBin != "" && exists(hookBin) && !pathInside(hookBin, p.Home) {
		if os.MkdirAll(p.Home, 0o700) == nil && markUninstalled(p) {
			say("data", "kept only "+tildePath(p.Uninstalled())+": terminals opened before still call "+tildePath(hookBin)+", and it has them run agents on their own")
		}
	}
	fmt.Println()
	if len(left) == 0 {
		if *purge {
			fmt.Println("✅ Continuum is completely removed. Agent sessions still running under it keep")
			fmt.Println("   working normally; they just won't be resumed after a limit any more.")
		} else {
			fmt.Printf("✅ Continuum is uninstalled. Your settings and history are kept in %s\n", p.Home)
			fmt.Println("   (`continuum uninstall --purge` deletes them too).")
		}
		return nil
	}
	fmt.Println("Uninstalled, but these are still there:")
	for _, l := range left {
		fmt.Println("   • " + l)
	}
	return errors.New("some parts could not be removed")
}

// safeToPurge refuses to delete anything that doesn't look like Continuum's
// own folder.
func safeToPurge(dir string) error {
	clean := filepath.Clean(dir)
	home, _ := os.UserHomeDir()
	if clean == "/" || clean == filepath.Clean(home) || clean == "." || len(clean) < 4 {
		return fmt.Errorf("%s is not a Continuum folder", dir)
	}
	return nil
}

// markUninstalled leaves the note that terminals opened before uninstall
// read: their shell hook is loaded until they close, and with the note it
// runs their agents directly instead of under `continuum run`. Only into a
// Continuum folder that exists; install removes it. False if not written.
func markUninstalled(p core.Paths) bool {
	return os.WriteFile(p.Uninstalled(), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600) == nil
}

// pathInside: path is dir or somewhere under it.
func pathInside(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ownFiles are the files and folders Continuum keeps in its folder. Purge
// deletes only these, then the folder itself if nothing else is left in it,
// so a CONTINUUM_HOME pointed at a folder with other things in it keeps them.
var ownFiles = []string{
	"bin", "bin-path", "spool", "wrappers",
	"config.json", "rules.json", "scope.json", "scope.json.lock", "messages.json", "messages.json.lock",
	"install.json", "compat.json",
	"jobs.json", "sessions.json", "offsets.json", "history.jsonl", "history.jsonl.1",
	"daemon.log", "daemon.log.1", "daemon.stderr.log", "daemon.lock", "daemon.pid",
	"hooks.log", "hooks.log.1", "wrapper.log", "wrapper.log.1", "stopped",
	"sends", "agent-messages.json", "agent-messages.json.lock",
	"agents-off", "state.json", "uninstalled",
}

// purgeHome deletes Continuum's files in dir, then dir if it is empty.
func purgeHome(dir string) error {
	if err := safeToPurge(dir); err != nil {
		return err
	}
	var errs []string
	for _, name := range ownFiles {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			errs = append(errs, err.Error())
		}
	}
	// Temporary and per-attempt log files Continuum writes next to its own.
	for _, pat := range []string{".tmp-*", "native-*.log"} {
		if matches, _ := filepath.Glob(filepath.Join(dir, pat)); len(matches) > 0 {
			for _, f := range matches {
				_ = os.Remove(f)
			}
		}
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		if entries, _ := os.ReadDir(dir); len(entries) > 0 {
			errs = append(errs, fmt.Sprintf("%s still holds files that aren't Continuum's (%d); left them, and the folder, in place", dir, len(entries)))
		} else {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// leftovers lists anything of Continuum's still present after uninstalling.
func leftovers(p core.Paths, cfg core.Config, purged bool) []string {
	var out []string
	for _, t := range hooks.Targets(cfg) {
		if st, _ := hooks.Status(t, ""); st != hooks.StateMissing {
			out = append(out, "hooks in "+t.Path)
		}
	}
	for _, rc := range allRCs() {
		if data, err := os.ReadFile(rc.Path); err == nil && strings.Contains(string(data), blockStart) {
			out = append(out, "shell hook in "+rc.Path)
		}
	}
	if service.Installed(p) {
		out = append(out, "login item")
	}
	for _, dir := range allSkillDirs(cfg) {
		if ourSkill(dir) {
			out = append(out, "the Continuum skill in "+dir)
		}
	}
	if daemonRunning(p) {
		out = append(out, "a running daemon")
	}
	home, _ := os.UserHomeDir()
	if target, err := os.Readlink(filepath.Join(home, ".local", "bin", "continuum")); err == nil && strings.Contains(target, ".continuum") {
		out = append(out, "~/.local/bin/continuum")
	}
	if purged {
		if _, err := os.Stat(p.Home); err == nil {
			out = append(out, p.Home)
		}
		for _, t := range hooks.Targets(cfg) {
			for _, b := range hooks.Backups(t.Path) {
				out = append(out, b)
			}
		}
	}
	return out
}

// askMode asks how Continuum should run. It returns true for standalone.
func askMode(in io.Reader) (bool, error) {
	fmt.Println("How should Continuum run?")
	fmt.Println("  1. In the background, started at login (recommended): sessions resume even")
	fmt.Println("     when no terminal is open.")
	fmt.Println("  2. Standalone: only while `continuum watch` is open in a terminal, showing")
	fmt.Println("     what it does. Nothing runs in the background.")
	fmt.Print("Choose 1 or 2 [1]: ")
	line, _ := lineReader(in).ReadString('\n')
	fmt.Println()
	switch strings.TrimSpace(line) {
	case "", "1":
		return false, nil
	case "2":
		return true, nil
	}
	return false, fmt.Errorf("please answer 1 or 2")
}

package main

// `continuum agents`: which coding agents Continuum covers. Every agent is
// covered by default; you can turn some off, or cover only the ones you name.
// An agent that is off is left alone entirely: Continuum takes its hooks and
// skill out of the agent's own folder, the shell hook stops wrapping it, and
// the daemon neither watches nor resumes it.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/daemon"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/hooks"
	"github.com/continuum-dev/continuum/internal/rules"
	"github.com/continuum-dev/continuum/internal/store"
)

const agentsUsage = `usage: continuum agents [only|on|off AGENT...|all]

Which coding agents Continuum covers. Every agent is covered by default.
  continuum agents                     list the agents and which are covered
  continuum agents only claude         cover only these; agents installed later stay off
  continuum agents off codex agy       stop covering these
  continuum agents on codex            cover these again
  continuum agents all                 cover every agent (the default)
AGENT is an agent's name or command: claude, codex, agy, gemini, cursor-agent, ...`

func cmdAgents(args []string) error {
	p := core.GetPaths()
	cfg, err := core.LoadConfig(p.Config)
	if err != nil {
		return fmt.Errorf("load %s: %w", p.Config, err)
	}
	r, err := rules.Cached(p.Rules)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		printAgents(os.Stdout, cfg, r)
		return nil
	}
	verb := strings.ToLower(args[0])
	names, err := resolveAgents(r, args[1:])
	if err != nil {
		return err
	}
	next := map[string]bool{}
	for k, v := range cfg.Harnesses {
		next[k] = v
	}
	named := map[string]bool{}
	switch verb {
	case "only":
		if len(names) == 0 {
			return errors.New("name the agents to cover, e.g. `continuum agents only claude`\n\n" + agentsUsage)
		}
		next = map[string]bool{core.AllAgents: false}
		for _, n := range names {
			next[n], named[n] = true, true
		}
	case "on", "enable", "add":
		if len(names) == 0 {
			return errors.New("name the agents to cover, e.g. `continuum agents on codex`\n\n" + agentsUsage)
		}
		for _, n := range names {
			next[n], named[n] = true, true
		}
	case "off", "disable", "remove":
		if len(names) == 0 {
			return errors.New("name the agents to stop covering, e.g. `continuum agents off codex`\n\n" + agentsUsage)
		}
		for _, n := range names {
			next[n] = false
		}
	case "all", "default", "reset":
		if len(names) > 0 {
			return errors.New("`continuum agents all` takes no agent names\n\n" + agentsUsage)
		}
		next = nil
	default:
		return errors.New(agentsUsage)
	}
	next = normalizeAgents(next)
	var value any
	if next != nil {
		value = next
	}
	if err := setConfigKey(p, "harnesses", value); err != nil {
		return err
	}
	newCfg := cfg
	newCfg.Harnesses = next
	// Agents turned on now: the ones named, and any that were off before.
	for _, n := range r.HarnessNames() {
		if !cfg.HarnessEnabled(n) && newCfg.HarnessEnabled(n) {
			named[n] = true
		}
	}
	fmt.Println("Continuum now covers " + agentsSummary(newCfg, r) + ".")
	for _, line := range applyAgentChoice(p, newCfg, r, named) {
		fmt.Println(line)
	}
	if held := heldResumes(p, newCfg, r); held != "" {
		fmt.Println(held)
	}
	if !anyAgentCovered(newCfg, r) {
		fmt.Println("No agent is covered: Continuum resumes nothing until you turn one on (`continuum agents all` undoes this).")
	}
	return nil
}

// resolveAgents turns what was typed (claude, agy, cursor-agent, "Claude
// Code") into agent names from the rules.
func resolveAgents(r *rules.Rules, args []string) ([]string, error) {
	var out, unknown []string
	seen := map[string]bool{}
	for _, a := range args {
		for _, part := range strings.Split(a, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, ok := resolveAgent(r, part)
			if !ok {
				unknown = append(unknown, part)
				continue
			}
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("no agent called %s; `continuum agents` lists them (names or commands: claude, codex, agy, gemini, ...)", strings.Join(quoteAll(unknown), ", "))
	}
	return out, nil
}

// resolveAgent finds one agent by its name, its command, another command it
// is installed under, or its display name, in that order (Cursor's `agent`
// command before the "Agent" that names every other program).
func resolveAgent(r *rules.Rules, s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == core.AllAgents {
		return "", false
	}
	if _, ok := r.Harnesses[s]; ok {
		return s, true
	}
	names := r.HarnessNames()
	for _, n := range names {
		if h := r.Harness(n); h.Binary != "" && strings.ToLower(h.Binary) == s {
			return n, true
		}
	}
	for _, n := range names {
		for _, a := range r.Harness(n).CommandAliases {
			if strings.ToLower(a.Command) == s {
				return n, true
			}
		}
	}
	for _, n := range names {
		if strings.ToLower(r.Harness(n).DisplayName) == s {
			return n, true
		}
	}
	return "", false
}

func quoteAll(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = fmt.Sprintf("%q", s)
	}
	return out
}

// normalizeAgents keeps only what differs from the default ("*", else on),
// so config.json says no more than it needs to. nil means every agent.
func normalizeAgents(m map[string]bool) map[string]bool {
	def := true
	if v, ok := m[core.AllAgents]; ok {
		def = v
	}
	out := map[string]bool{}
	for k, v := range m {
		if k != core.AllAgents && v != def {
			out[k] = v
		}
	}
	if !def {
		out[core.AllAgents] = false
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// chosenAgents is the setting that covers only these agents.
func chosenAgents(names []string) map[string]bool {
	m := map[string]bool{core.AllAgents: false}
	for _, n := range names {
		m[n] = true
	}
	return normalizeAgents(m)
}

// agentsSummary says in words which agents are covered.
func agentsSummary(cfg core.Config, r *rules.Rules) string {
	var on, off []string
	for _, n := range r.HarnessNames() {
		if _, set := cfg.Harnesses[n]; !set {
			continue
		}
		if cfg.HarnessEnabled(n) {
			on = append(on, agentLabel(r, n))
		} else {
			off = append(off, agentLabel(r, n))
		}
	}
	if cfg.AgentsChosen() {
		if len(on) == 0 {
			return "no agent at all"
		}
		return "only " + joinAnd(on)
	}
	if len(off) == 0 {
		return "every agent"
	}
	return "every agent except " + joinAnd(off)
}

func agentLabel(r *rules.Rules, name string) string {
	if name == "generic" {
		return "other agents in tmux panes"
	}
	if h := r.Harness(name); h != nil && h.DisplayName != "" {
		return h.DisplayName
	}
	return name
}

func joinAnd(list []string) string {
	switch len(list) {
	case 0:
		return ""
	case 1:
		return list[0]
	}
	return strings.Join(list[:len(list)-1], ", ") + " and " + list[len(list)-1]
}

func anyAgentCovered(cfg core.Config, r *rules.Rules) bool {
	for _, n := range r.HarnessNames() {
		if cfg.HarnessEnabled(n) {
			return true
		}
	}
	return false
}

// agentInstalled: the agent's command is on this computer (or, for an agent
// with hooks, its settings folder is, unless its hooks need the CLI itself).
func agentInstalled(cfg core.Config, r *rules.Rules, name string) bool {
	h := r.Harness(name)
	if h == nil || name == "generic" {
		return false
	}
	if _, err := deliver.Installed(cfg, h); err == nil {
		return true
	}
	for _, a := range h.CommandAliases {
		if aliasResolves(a) {
			return true
		}
	}
	return false
}

// hookTargetPresent: install adds hooks for this agent here (its command is
// installed, or its settings folder exists for an agent that doesn't need
// the CLI for its hooks).
func hookTargetPresent(cfg core.Config, r *rules.Rules, t hooks.Target) bool {
	h := r.Harness(t.Harness)
	_, binErr := deliver.Installed(cfg, h)
	_, dirErr := os.Stat(filepath.Dir(t.Path))
	return binErr == nil || (dirErr == nil && !h.HookRequiresCLI)
}

// printAgents lists the agents installed here and which are covered.
func printAgents(w io.Writer, cfg core.Config, r *rules.Rules) {
	mode := "every agent, including ones you install later (the default)"
	switch {
	case cfg.AgentsChosen():
		mode = "only the agents you turned on; agents you install later stay off"
	case len(cfg.Harnesses) > 0:
		mode = "every agent except the ones you turned off"
	}
	fmt.Fprintf(w, "Covered: %s.\n\n", mode)
	hookPath := map[string]string{}
	for _, t := range hooks.Targets(cfg) {
		if st, _ := hooks.Status(t, ""); st != hooks.StateMissing {
			hookPath[t.Harness] = t.Path
		}
	}
	var notHere []string
	fmt.Fprintln(w, "Installed here:")
	shown := 0
	for _, n := range r.HarnessNames() {
		if n == "generic" {
			continue
		}
		h := r.Harness(n)
		if !agentInstalled(cfg, r, n) {
			if _, set := cfg.Harnesses[n]; set {
				// Not installed, but turned on or off by name: say so.
				notHere = append(notHere, fmt.Sprintf("%s (%s)", h.DisplayName, onOff(cfg.HarnessEnabled(n))))
			}
			continue
		}
		shown++
		mark, note := "✓", ""
		if !cfg.HarnessEnabled(n) {
			mark, note = "✗", "off"
		} else if path := hookPath[n]; path != "" {
			note = "hooks in " + tildePath(path)
		}
		if !cfg.HarnessEnabled(n) && hookPath[n] != "" {
			note += "; its hooks are still in " + tildePath(hookPath[n]) + " (`continuum update` removes them)"
		}
		fmt.Fprintf(w, "  %s %-28s %s\n", mark, fmt.Sprintf("%s (%s)", h.DisplayName, h.Binary), note)
	}
	if shown == 0 {
		fmt.Fprintln(w, "  (none of the supported agents is installed here)")
	}
	g := r.Harness("generic")
	if g != nil && len(g.ProcessNames) > 0 {
		mark := "✓"
		if !cfg.HarnessEnabled("generic") {
			mark = "✗"
		}
		fmt.Fprintf(w, "  %s %-28s %s\n", mark, "Other agents (generic)", "in tmux panes: "+strings.Join(g.ProcessNames, ", "))
	}
	if len(notHere) > 0 {
		fmt.Fprintln(w, "\nNot installed here: "+strings.Join(notHere, ", "))
	}
	fmt.Fprintf(w, "\n%d agents are supported (`continuum rules --agents` lists them). An agent that is off\n", len(r.HarnessNames())-1)
	fmt.Fprintln(w, "is left alone: no hooks or skill in its folder, no shell hook, no resumes.")
	fmt.Fprintln(w, "Change with `continuum agents only|on|off AGENT...` or `continuum agents all`.")
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// applyAgentChoice brings Continuum's footprint in line with the agents
// covered: it takes Continuum's hooks and skill out of the folders of agents
// that are off, and, once Continuum is installed, adds them for the agents
// just turned on. It returns what it did, one line each.
func applyAgentChoice(p core.Paths, cfg core.Config, r *rules.Rules, turnedOn map[string]bool) []string {
	var out []string
	say := func(who, msg string) { out = append(out, fmt.Sprintf("%-10s %s", who+":", msg)) }
	syncAgentsOff(p)
	rec, installed := daemon.LoadInstall(p)
	recChanged := false
	for _, t := range hooks.Targets(cfg) {
		if !cfg.HarnessEnabled(t.Harness) {
			if st, _ := hooks.Status(t, ""); st != hooks.StateMissing {
				if changed, err := hooks.Uninstall(t, false); err != nil {
					say(t.Harness, "couldn't remove its hooks: "+err.Error())
				} else if changed {
					say(t.Harness, "removed Continuum's hooks from "+tildePath(t.Path))
				}
			}
			if installed && containsString(rec.Hooks, t.Harness) {
				rec.Hooks = withoutString(rec.Hooks, t.Harness)
				recChanged = true
			}
			continue
		}
		if !installed || !turnedOn[t.Harness] {
			continue
		}
		if !hookTargetPresent(cfg, r, t) {
			continue // not installed here; `continuum update` adds them once it is
		}
		before, _ := hooks.Status(t, rec.Bin)
		changed, err := hooks.Install(t, rec.Bin, false)
		if err != nil {
			say(t.Harness, "couldn't add its hooks: "+err.Error())
			continue
		}
		if changed {
			verb := "added Continuum's hooks to "
			if before != hooks.StateMissing {
				verb = "updated Continuum's hooks in "
			}
			say(t.Harness, verb+tildePath(t.Path))
		}
		if !containsString(rec.Hooks, t.Harness) {
			rec.Hooks = append(rec.Hooks, t.Harness)
			recChanged = true
		}
		if only := splitList(rec.Only); len(only) > 0 && !containsString(only, t.Harness) {
			// Installed with --only: keep the newly covered agent's hooks
			// across `continuum update` too.
			rec.Only = strings.Join(append(only, t.Harness), ",")
			recChanged = true
		}
	}
	// The skill: out of the folders of agents that are off; into those of
	// agents just turned on, when it is installed at all.
	for _, c := range skillCandidates(cfg) {
		if cfg.HarnessEnabled(c.harness) || !ourSkill(c.dir) {
			continue
		}
		if err := os.Remove(skillFile(c.dir)); err != nil && !os.IsNotExist(err) {
			say("skill", "couldn't remove "+tildePath(c.dir)+": "+err.Error())
			continue
		}
		_ = os.Remove(c.dir)
		_ = os.Remove(filepath.Dir(c.dir))
		say("skill", "removed "+tildePath(c.dir))
	}
	if installed && !rec.NoSkill {
		for _, line := range installSkills(cfg, r, rec.Bin, false) {
			if !strings.Contains(line, "up to date") && !strings.Contains(line, "left alone") {
				out = append(out, line)
			}
		}
	}
	if recChanged {
		if err := saveInstall(p, rec); err != nil {
			say("install", "couldn't note the change in "+tildePath(daemon.InstallPath(p))+": "+err.Error())
		}
	}
	if installed && rec.Shell {
		var wrapped []string
		for _, a := range shellHookAgents() {
			wrapped = append(wrapped, a.Command)
		}
		if len(wrapped) == 0 {
			say("shell", "new terminals wrap no agent")
		} else {
			say("shell", "new terminals wrap "+strings.Join(wrapped, ", "))
		}
		say("shell", "terminals already open run an agent that is off directly, without Continuum")
	}
	return out
}

// heldResumes says how many waiting resumes belong to agents that are off:
// they are held, not dropped, until the agent is turned back on.
func heldResumes(p core.Paths, cfg core.Config, r *rules.Rules) string {
	jobs, err := store.LoadJobs(p.Jobs)
	if err != nil {
		return ""
	}
	count := map[string]int{}
	for _, j := range jobs {
		if j.State == core.StatePending && !cfg.HarnessEnabled(j.Harness) {
			count[agentLabel(r, j.Harness)]++
		}
	}
	if len(count) == 0 {
		return ""
	}
	var parts []string
	for name, n := range count {
		parts = append(parts, fmt.Sprintf("%d for %s", n, name))
	}
	sort.Strings(parts)
	return "Waiting resumes on hold until you turn their agent back on: " + strings.Join(parts, ", ") + " (`continuum cancel ID` drops one)."
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func withoutString(list []string, v string) []string {
	var out []string
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// syncAgentsOff keeps one empty file per agent that is turned off in
// AgentsOff, which the shell hook checks before it starts Continuum. Best
// effort: without it, `continuum run` still leaves the agent alone.
func syncAgentsOff(p core.Paths) {
	cfg, _ := core.LoadConfig(p.Config)
	r, _ := rules.Cached(p.Rules)
	if r == nil {
		return
	}
	dir := p.AgentsOff()
	for _, name := range r.HarnessNames() {
		path := filepath.Join(dir, name)
		_, err := os.Stat(path)
		switch on := cfg.HarnessEnabled(name); {
		case !on && err != nil:
			if os.MkdirAll(dir, 0o700) == nil {
				_ = os.WriteFile(path, nil, 0o600)
			}
		case on && err == nil:
			_ = os.Remove(path)
		}
	}
}

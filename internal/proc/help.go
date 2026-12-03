package proc

import (
	"os"
	"strings"
	"time"

	"github.com/continuum-dev/continuum/internal/ansi"
)

// CurrentHelp reads fresh help, since a launcher can outlive the CLI behind
// it. Callers must verify a subcommand in the top-level help before passing it.
func CurrentHelp(bin string, sub ...string) string {
	argv := append([]string{bin}, sub...)
	argv = append(argv, "--help")
	out, err := run(20*time.Second, "", append(os.Environ(), "MUSE_NO_AUTO_UPDATE=1"), argv...)
	if err != nil {
		return ""
	}
	return ansi.Strip(out)
}

// HelpLists matches a command row or option declaration. Agent CLIs can
// interpret an unknown command as a prompt, so a mention in prose is insufficient.
func HelpLists(help, name string) bool {
	commands := false
	rowIndent := -1
	for line := range strings.SplitSeq(help, "\n") {
		row := strings.TrimSpace(line)
		if row == "" {
			continue
		}
		if line == strings.TrimLeft(line, " \t") {
			switch strings.ToLower(row) {
			case "commands:", "available commands:", "subcommands:":
				commands = true
				rowIndent = -1
			default:
				commands = false
			}
			continue
		}
		fields := strings.Fields(row)
		if commands {
			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			if rowIndent == -1 {
				rowIndent = indent
			}
			if indent == rowIndent && fields[0] == name {
				return true
			}
		} else if strings.HasPrefix(name, "-") {
			for _, f := range fields {
				if !strings.HasPrefix(f, "-") {
					break
				}
				option, _, _ := strings.Cut(strings.TrimRight(f, ","), "=")
				if option == name {
					return true
				}
			}
		}
	}
	return false
}

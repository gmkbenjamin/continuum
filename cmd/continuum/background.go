package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/continuum-dev/continuum/internal/core"
)

const backgroundUsage = `usage: continuum background [on|off|default]

Whether Continuum continues a closed session while its agent isn't open anywhere.
  continuum background          show the current setting
  continuum background off      wait until the agent is open: its CLI in a terminal, or its desktop app (the default)
  continuum background on       continue it in the background with the agent's own command, nothing open
  continuum background default  back to the built-in default (off)`

const (
	backgroundOffText = "a closed session continues only while its agent is open (its CLI in a terminal, or its desktop app); otherwise the resume waits until you open it."
	backgroundOnText  = "a closed session continues in the background with the agent's own command, even with nothing open."
)

// cmdBackground shows or sets background_resumes in config.json, keeping
// every other setting in the file as it is.
func cmdBackground(args []string) error {
	p := core.GetPaths()
	if len(args) == 0 {
		cfg, _ := core.LoadConfig(p.Config)
		if cfg.BackgroundResumesAllowed() {
			fmt.Println("Background resumes: on (your setting). " + capitalize(backgroundOnText))
		} else {
			src := "built-in default"
			if cfg.BackgroundResumes != nil {
				src = "your setting"
			}
			fmt.Printf("Background resumes: off (%s). %s\n", src, capitalize(backgroundOffText))
		}
		fmt.Println("Change with `continuum background on|off|default`.")
		return nil
	}
	if len(args) != 1 {
		return errors.New(backgroundUsage)
	}
	switch strings.ToLower(args[0]) {
	case "on", "true", "yes", "1":
		if err := setConfigKey(p, "background_resumes", true); err != nil {
			return err
		}
		fmt.Println("Background resumes: on. " + capitalize(backgroundOnText) + " Resumes being held go ahead within a minute.")
		return nil
	case "off", "false", "no", "0":
		if err := setConfigKey(p, "background_resumes", false); err != nil {
			return err
		}
		fmt.Println("Background resumes: off. " + capitalize(backgroundOffText))
		return nil
	case "default", "reset":
		if err := setConfigKey(p, "background_resumes", nil); err != nil {
			return err
		}
		fmt.Println("Background resumes: off (built-in default). " + capitalize(backgroundOffText))
		return nil
	default:
		return errors.New(backgroundUsage)
	}
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

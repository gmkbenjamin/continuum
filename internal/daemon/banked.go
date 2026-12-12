package daemon

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
)

// A banked reset is a limit reset the provider granted the account, to spend
// whenever its owner chooses (Claude: /limit-reset or Settings > Usage;
// Codex: reset credits in the usage summary; Antigravity: "Use banked reset
// & retry"). Spending one lifts the limit days before its reset, which
// Continuum then notices (lifted.go). Here it only tells the user that one
// is there when a weekly limit is hit: it never spends one itself.

// weeklyLimitMin: a limit that resets later than a 5-hour window can is the
// weekly one.
const weeklyLimitMin = 5*time.Hour + 30*time.Minute

func isWeeklyLimit(j *core.Job) bool {
	return j.Kind == core.KindUsageLimit && j.ResetKnown && j.ResetAt.Sub(j.LimitAt) > weeklyLimitMin
}

// noteBankedReset records what the agent or provider says about a banked
// reset the account holds, and tells the user if this is a weekly limit.
func (d *Daemon) noteBankedReset(j *core.Job, hint string) {
	if hint == "" || j == nil || j.Kind != core.KindUsageLimit {
		return
	}
	if j.BankedHint == "" {
		j.BankedHint = hint
		d.dirty = true
	}
	d.offerBankedReset(j)
}

// offerBankedReset tells the user, once per limit of an account, that a
// banked reset could lift the weekly limit this session is waiting on.
func (d *Daemon) offerBankedReset(j *core.Job) {
	now := d.Now()
	if j == nil || j.BankedHint == "" || !j.BankedPromptedAt.IsZero() || j.State != core.StatePending ||
		!j.LiftedAt.IsZero() || !isWeeklyLimit(j) || !j.ResetAt.After(now) {
		return
	}
	j.BankedPromptedAt = now
	d.dirty = true
	for _, o := range d.Jobs {
		if o != j && !o.BankedPromptedAt.IsZero() && o.Kind == core.KindUsageLimit &&
			sameAccountOf(o.Harness, o.TranscriptPath, j.Harness, j.TranscriptPath) && sameReset(o.ResetAt, j.ResetAt) {
			return // the user was already told for this limit of the account
		}
	}
	h := d.Rules.Harness(j.Harness)
	how := "use it to continue now"
	if h != nil && h.BankedResetHow != "" {
		how = h.BankedResetHow + " to continue now"
	}
	d.history("banked_available", j, map[string]any{"reason": j.BankedHint, "reset_at": j.ResetAt.Format(time.RFC3339)})
	d.logf("💡 %s · weekly limit, and a banked reset is available (%s): %s", d.describe(j), j.BankedHint, how)
	d.notify(j, "Banked reset available", fmt.Sprintf("%s hit its weekly limit, which resets %s. A banked reset is available (%s): %s. Continuum resumes its waiting sessions once the limit is back.",
		d.name(j.Harness), j.ResetAt.In(d.Local).Format("Mon 3:04 PM"), j.BankedHint, how))
}

// sameReset: two reports name the same reset (they can differ by the
// rounding of a clock time).
func sameReset(a, b time.Time) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	diff := a.Sub(b)
	return diff > -2*time.Minute && diff < 2*time.Minute
}

// codexBankedHint puts Codex's reset credits in words ("" when none can be
// spent): how many, and when the first one expires.
func codexBankedHint(c *codexResetCredits, now time.Time, loc *time.Location) string {
	if c == nil || c.AvailableCount <= 0 {
		return ""
	}
	n := c.AvailableCount
	var expiries []int64
	if c.Credits != nil {
		usable := int64(0)
		for _, credit := range *c.Credits {
			if credit.Status != "" && credit.Status != "available" {
				continue
			}
			if credit.ExpiresAt != nil {
				if !time.Unix(*credit.ExpiresAt, 0).After(now) {
					continue // expired, whatever the count says
				}
				expiries = append(expiries, *credit.ExpiresAt)
			}
			usable++
		}
		// The backend may cap the list, so it can be shorter than the count.
		// A full list is the better count: it leaves out the credits that
		// expired or were spent.
		if int64(len(*c.Credits)) >= n {
			if n = usable; n == 0 {
				return ""
			}
		}
	}
	hint := fmt.Sprintf("%d banked resets", n)
	if n == 1 {
		hint = "1 banked reset"
	}
	if len(expiries) > 0 {
		sort.Slice(expiries, func(a, b int) bool { return expiries[a] < expiries[b] })
		word := "expires "
		if n > 1 {
			word = "first expires "
		}
		hint += ", " + word + strings.TrimSpace(time.Unix(expiries[0], 0).In(loc).Format("Mon _2 Jan"))
	}
	return hint
}

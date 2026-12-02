// Package resettime turns the human wording agents use for limit resets
// ("resets 10am (Australia/Sydney)", "try again at 5:53 PM",
// "try again in 2 hours 13 minutes", "resets Nov 14, 3pm") into a time.
package resettime

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	unitPat     = `(?:weeks?|wks?|wk|w|days?|d|hours?|hrs?|hr|h|minutes?|mins?|min|m|seconds?|secs?|sec|s)`
	anchorRe    = regexp.MustCompile(`(?i)(?:\bresets?|\breset\s+(?:at|on|in)|try\s+again|retry\s+(?:in|at|after)|available\s+(?:again\s+)?(?:at|on|in)|will\s+reset|until|wait\s+until)\b|(?i)\bwait\s+(?:about\s+|approximately\s+|~\s*)?\d+`)
	relRe       = regexp.MustCompile(`(?i)\b(?:in|after|wait)\s+(?:(?:about|approximately|approx\.?)\s+|~\s*)?(\d+(?:\.\d+)?\s*` + unitPat + `(?:[\s,]*(?:and\s+)?\d+(?:\.\d+)?\s*` + unitPat + `)*)\b`)
	relHMSRe    = regexp.MustCompile(`(?i)\b(?:in|wait)\s+(\d{1,2}):([0-5]\d):([0-5]\d)\b`)
	relPart     = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(` + unitPat + `)`)
	tzRe        = regexp.MustCompile(`\(\s*([A-Za-z]+(?:/[A-Za-z0-9_+\-]+)+|[A-Z]{2,4})\s*\)|\b(UTC|GMT|PST|PDT|EST|EDT|CST|CDT|MST|MDT|PT|ET|CT|MT|BST|CET|CEST|IST|JST|AEST|AEDT|AWST|NZST|NZDT|SGT|HKT)\b`)
	isoRe       = regexp.MustCompile(`(?i)\b(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2})(?:\.\d+)?)?\s*(Z|[+-]\d{2}:?\d{2})?)?`)
	months      = `(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)`
	mdRe        = regexp.MustCompile(`(?i)\b` + months + `\.?\s+(\d{1,2})(?:st|nd|rd|th)?\b(?:,?\s+(\d{4})\b)?`)
	dmRe        = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?\s+` + months + `\.?(?:,?\s+(\d{4})\b)?`)
	numericMDRe = regexp.MustCompile(`\b(0?[1-9]|1[0-2])-(0?[1-9]|[12]\d|3[01])\s+(?:[01]?\d|2[0-3]):[0-5]\d\b`)
	ampmRe      = regexp.MustCompile(`(?i)\b(\d{1,2})(?:[:.](\d{2}))?\s*([ap])\.?\s?m\b\.?`)
	hhmmRe      = regexp.MustCompile(`\b([01]?\d|2[0-3]):([0-5]\d)(?::([0-5]\d))?\b`)
	dowRe       = regexp.MustCompile(`(?i)\b(tomorrow|today|mon(?:day)?|tue(?:s(?:day)?)?|wed(?:nesday)?|thu(?:r(?:s(?:day)?)?)?|fri(?:day)?|sat(?:urday)?|sun(?:day)?)\b`)
	epochRe     = regexp.MustCompile(`(?i)resets?_?at["'\s:=]+(\d{10})(?:\d{3})?\b`)
)

// Parse finds the reset moment described in text. ref is when the message was
// shown (use the transcript timestamp for old messages, not the current
// time); local is the zone used when the text names none.
func Parse(text string, ref time.Time, local *time.Location) (time.Time, bool) {
	if local == nil {
		local = time.Local
	}
	text = strings.ReplaceAll(text, " ", " ")
	text = strings.ReplaceAll(text, " ", " ")
	if matches := epochRe.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		if n, err := strconv.ParseInt(matches[len(matches)-1][1], 10, 64); err == nil {
			return time.Unix(n, 0), true
		}
	}

	locs := anchorRe.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return time.Time{}, false
	}
	// Try the last anchor first: it is the newest message on screen.
	for i := len(locs) - 1; i >= 0; i-- {
		start := locs[i][0]
		end := len(text)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		if end-start > 160 {
			end = start + 160
		}
		seg := text[start:end]
		if nl := strings.IndexAny(seg, "\n"); nl > 0 && nl < len(seg)-1 {
			// Allow the time to sit on the next line, but no further.
			if nl2 := strings.IndexAny(seg[nl+1:], "\n"); nl2 >= 0 {
				seg = seg[:nl+1+nl2]
			}
		}
		if t, ok := parseSegment(seg, ref, local); ok {
			return t, true
		}
	}
	return time.Time{}, false
}

func firstAbsoluteIndex(seg string) int {
	best := len(seg) + 1
	for _, re := range []*regexp.Regexp{isoRe, numericMDRe, ampmRe} {
		if loc := re.FindStringIndex(seg); loc != nil && loc[0] < best {
			best = loc[0]
		}
	}
	if loc := dowRe.FindStringIndex(seg); loc != nil && loc[0] < best && !strings.EqualFold(seg[loc[0]:loc[1]], "today") {
		best = loc[0]
	}
	if loc := findMDIndex(seg); loc != nil && loc[0] < best {
		best = loc[0]
	}
	if loc := dmRe.FindStringIndex(seg); loc != nil && loc[0] < best {
		best = loc[0]
	}
	if loc := findHHMMIndex(seg); loc != nil && loc[0] < best {
		best = loc[0]
	}
	return best
}

func findMDIndex(seg string) []int {
	for _, loc := range mdRe.FindAllStringSubmatchIndex(seg, -1) {
		// Avoid English modal verb "may 1)" / "may 2:" in numbered lists, without
		// rejecting valid parenthesized/colon dates like "(Nov 14)" or "Nov 14: 6pm".
		if strings.EqualFold(seg[loc[2]:loc[3]], "may") &&
			(loc[0] == 0 || (seg[loc[0]-1] != '(' && seg[loc[0]-1] != '[')) &&
			loc[1] < len(seg) && (seg[loc[1]] == ')' || seg[loc[1]] == ']' || seg[loc[1]] == ':') {
			continue
		}
		return loc
	}
	return nil
}

func findHHMMIndex(seg string) []int {
	for _, loc := range hhmmRe.FindAllStringSubmatchIndex(seg, -1) {
		// Avoid bracketed log timestamps like "[14:05:12]".
		if loc[0] > 0 && seg[loc[0]-1] == '[' {
			continue
		}
		return loc
	}
	return nil
}

func resolveZone(name string) (*time.Location, bool) {
	switch name {
	case "UTC", "GMT":
		return time.UTC, true
	case "PST":
		return time.FixedZone("PST", -8*3600), true
	case "PDT":
		return time.FixedZone("PDT", -7*3600), true
	case "MST":
		return time.FixedZone("MST", -7*3600), true
	case "MDT":
		return time.FixedZone("MDT", -6*3600), true
	case "CST":
		return time.FixedZone("CST", -6*3600), true
	case "CDT":
		return time.FixedZone("CDT", -5*3600), true
	case "EST":
		return time.FixedZone("EST", -5*3600), true
	case "EDT":
		return time.FixedZone("EDT", -4*3600), true
	case "BST":
		return time.FixedZone("BST", 1*3600), true
	case "CET":
		return time.FixedZone("CET", 1*3600), true
	case "CEST":
		return time.FixedZone("CEST", 2*3600), true
	case "IST":
		return time.FixedZone("IST", 5*3600+30*60), true
	case "SGT":
		return time.FixedZone("SGT", 8*3600), true
	case "HKT":
		return time.FixedZone("HKT", 8*3600), true
	case "AWST":
		return time.FixedZone("AWST", 8*3600), true
	case "JST":
		return time.FixedZone("JST", 9*3600), true
	case "AEST":
		return time.FixedZone("AEST", 10*3600), true
	case "AEDT":
		return time.FixedZone("AEDT", 11*3600), true
	case "NZST":
		return time.FixedZone("NZST", 12*3600), true
	case "NZDT":
		return time.FixedZone("NZDT", 13*3600), true
	case "PT":
		if l, err := time.LoadLocation("America/Los_Angeles"); err == nil {
			return l, true
		}
		return time.FixedZone("PST", -8*3600), true
	case "MT":
		if l, err := time.LoadLocation("America/Denver"); err == nil {
			return l, true
		}
		return time.FixedZone("MST", -7*3600), true
	case "CT":
		if l, err := time.LoadLocation("America/Chicago"); err == nil {
			return l, true
		}
		return time.FixedZone("CST", -6*3600), true
	case "ET":
		if l, err := time.LoadLocation("America/New_York"); err == nil {
			return l, true
		}
		return time.FixedZone("EST", -5*3600), true
	}
	if l, err := time.LoadLocation(name); err == nil {
		return l, true
	}
	return nil, false
}

func parseSegment(seg string, ref time.Time, local *time.Location) (time.Time, bool) {
	absPos := firstAbsoluteIndex(seg)
	if loc := relHMSRe.FindStringSubmatchIndex(seg); loc != nil && loc[0] <= absPos {
		hh, _ := strconv.Atoi(seg[loc[2]:loc[3]])
		mm, _ := strconv.Atoi(seg[loc[4]:loc[5]])
		ss, _ := strconv.Atoi(seg[loc[6]:loc[7]])
		total := time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute + time.Duration(ss)*time.Second
		return ref.Add(total), true
	}
	if loc := relRe.FindStringSubmatchIndex(seg); loc != nil && loc[0] <= absPos {
		var total time.Duration
		for _, p := range relPart.FindAllStringSubmatch(seg[loc[2]:loc[3]], -1) {
			v, _ := strconv.ParseFloat(p[1], 64)
			unit := strings.ToLower(p[2])
			switch {
			case strings.HasPrefix(unit, "w"):
				total += time.Duration(v * float64(7*24*time.Hour))
			case strings.HasPrefix(unit, "d"):
				total += time.Duration(v * float64(24*time.Hour))
			case strings.HasPrefix(unit, "h"):
				total += time.Duration(v * float64(time.Hour))
			case unit == "m" || strings.HasPrefix(unit, "min"):
				total += time.Duration(v * float64(time.Minute))
			default:
				total += time.Duration(v * float64(time.Second))
			}
		}
		if total > 0 {
			return ref.Add(total), true
		}
	}

	loc := local
	if m := tzRe.FindStringSubmatch(seg); m != nil {
		name := m[1]
		if name == "" {
			name = m[2]
		}
		if l, ok := resolveZone(name); ok {
			loc = l
		}
	}

	if m := isoRe.FindStringSubmatch(seg); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		hh, _ := strconv.Atoi(m[4])
		mm, _ := strconv.Atoi(m[5])
		ss, _ := strconv.Atoi(m[6])
		l := loc
		if z := m[7]; z != "" {
			if strings.EqualFold(z, "Z") {
				l = time.UTC
			} else if off, ok := parseOffset(z); ok {
				l = time.FixedZone(z, off)
			}
		}
		return time.Date(y, time.Month(mo), d, hh, mm, ss, 0, l), true
	}

	refIn := ref.In(loc)
	year, month, day := refIn.Date()
	haveDate := false
	explicitYear := false
	if idx := findMDIndex(seg); idx != nil {
		month = monthOf(seg[idx[2]:idx[3]])
		day, _ = strconv.Atoi(seg[idx[4]:idx[5]])
		if idx[6] >= 0 {
			year, _ = strconv.Atoi(seg[idx[6]:idx[7]])
			explicitYear = true
		}
		haveDate = true
	} else if m := dmRe.FindStringSubmatch(seg); m != nil {
		day, _ = strconv.Atoi(m[1])
		month = monthOf(m[2])
		if m[3] != "" {
			year, _ = strconv.Atoi(m[3])
			explicitYear = true
		}
		haveDate = true
	} else if m := numericMDRe.FindStringSubmatch(seg); m != nil {
		// Qwen Code surfaces token-plan reset times as MM-DD HH:MM:SS UTC.
		mo, _ := strconv.Atoi(m[1])
		month = time.Month(mo)
		day, _ = strconv.Atoi(m[2])
		if time.Date(year, month, day, 0, 0, 0, 0, loc).Month() != month {
			return time.Time{}, false
		}
		haveDate = true
	}
	dayShift := -1
	todayOnly := false
	if !haveDate {
		if m := dowRe.FindStringSubmatch(seg); m != nil {
			word := strings.ToLower(m[1])
			todayOnly = word == "today"
			dayShift = weekdayShift(word, refIn.Weekday())
		}
	}

	hour, minute, second := 0, 0, 0
	haveTime := false
	if m := ampmRe.FindStringSubmatch(seg); m != nil {
		hour, _ = strconv.Atoi(m[1])
		if m[2] != "" {
			minute, _ = strconv.Atoi(m[2])
		}
		if hour >= 1 && hour <= 12 && minute < 60 {
			pm := strings.EqualFold(m[3], "p")
			if hour == 12 {
				hour = 0
			}
			if pm {
				hour += 12
			}
			haveTime = true
		}
	} else if idx := findHHMMIndex(seg); idx != nil {
		hour, _ = strconv.Atoi(seg[idx[2]:idx[3]])
		minute, _ = strconv.Atoi(seg[idx[4]:idx[5]])
		if idx[6] >= 0 {
			second, _ = strconv.Atoi(seg[idx[6]:idx[7]])
		}
		haveTime = true
	}
	if !haveTime && (!haveDate && dayShift < 0 || todayOnly) {
		return time.Time{}, false
	}

	t := time.Date(year, month, day, hour, minute, second, 0, loc)
	switch {
	case haveDate:
		if !explicitYear && t.Before(ref.Add(-36*time.Hour)) {
			t = t.AddDate(1, 0, 0)
		}
	case todayOnly:
		// The message names this date even if its reset time has passed.
	case dayShift >= 0:
		t = t.AddDate(0, 0, dayShift)
		// "resets Mon 6pm" seen on Monday after 6pm means next Monday.
		if t.Before(ref.Add(-5 * time.Minute)) {
			t = t.AddDate(0, 0, 7)
		}
	default:
		// Time of day only: the next occurrence after the message appeared.
		if t.Before(ref.Add(-5 * time.Minute)) {
			t = t.AddDate(0, 0, 1)
		}
	}
	return t, true
}

func parseOffset(z string) (int, bool) {
	z = strings.ReplaceAll(z, ":", "")
	if len(z) != 5 {
		return 0, false
	}
	h, err1 := strconv.Atoi(z[1:3])
	m, err2 := strconv.Atoi(z[3:5])
	if err1 != nil || err2 != nil {
		return 0, false
	}
	off := h*3600 + m*60
	if z[0] == '-' {
		off = -off
	}
	return off, true
}

func monthOf(s string) time.Month {
	s = strings.ToLower(s)
	for i, p := range []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"} {
		if strings.HasPrefix(s, p) {
			return time.Month(i + 1)
		}
	}
	return time.January
}

func weekdayShift(word string, from time.Weekday) int {
	switch word {
	case "today":
		return 0
	case "tomorrow":
		return 1
	}
	for i, p := range []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"} {
		if strings.HasPrefix(word, p) {
			shift := (i - int(from) + 7) % 7
			return shift
		}
	}
	return -1
}

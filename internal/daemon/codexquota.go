package daemon

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/continuum-dev/continuum/internal/core"
	"github.com/continuum-dev/continuum/internal/deliver"
	"github.com/continuum-dev/continuum/internal/proc"
)

const codexQuotaInterval = time.Minute

type codexQuotaWindow struct {
	UsedPercent *float64 `json:"usedPercent"`
	ResetsAt    int64    `json:"resetsAt"`
}

func (w *codexQuotaWindow) full() bool {
	return w != nil && w.UsedPercent != nil && *w.UsedPercent >= 99.5
}

func (w *codexQuotaWindow) matches(reset time.Time) bool {
	return w != nil && w.ResetsAt > 0 && time.Unix(w.ResetsAt, 0).Truncate(time.Minute).Equal(reset.Truncate(time.Minute))
}

func (w *codexQuotaWindow) available(now time.Time, required bool) bool {
	if w == nil {
		return !required
	}
	return w.UsedPercent != nil && *w.UsedPercent >= 0 && !w.full() &&
		(w.ResetsAt == 0 && *w.UsedPercent == 0 || time.Unix(w.ResetsAt, 0).After(now))
}

type codexQuotaBucket struct {
	LimitID             string            `json:"limitId"`
	Primary             *codexQuotaWindow `json:"primary"`
	Secondary           *codexQuotaWindow `json:"secondary"`
	Reached             string            `json:"rateLimitReachedType"`
	SpendControlReached bool              `json:"spendControlReached"`
}

type codexQuotaSnapshot struct {
	AccountID string                      `json:"accountId"`
	Allowed   *bool                       `json:"ordinaryUsageAllowed"`
	Legacy    codexQuotaBucket            `json:"rateLimits"`
	Buckets   map[string]codexQuotaBucket `json:"rateLimitsByLimitId"`
	// ResetCredits: banked resets the account holds (null on older Codex).
	ResetCredits *codexResetCredits `json:"rateLimitResetCredits"`
}

// codexResetCredits is Codex's summary of the account's banked resets.
// Credits is nil when only the count is known; the backend may cap the list.
type codexResetCredits struct {
	AvailableCount int64               `json:"availableCount"`
	Credits        *[]codexResetCredit `json:"credits"`
}

type codexResetCredit struct {
	Status    string `json:"status"`
	ExpiresAt *int64 `json:"expiresAt"`
}

type codexQuotaPoll struct {
	read   func(bin, home string) (codexQuotaSnapshot, error)
	last   time.Time
	home   string
	done   <-chan struct{}
	result *codexQuotaResult
}

type codexQuotaResult struct {
	snapshot codexQuotaSnapshot
	err      error
}

// Poll only while a local Codex session is waiting for a known future reset.
// An account request must not delay deliveries or other scheduler work.
func (d *Daemon) checkCodexQuota(now time.Time) {
	p := &d.codexQuotaPoll
	if p.read == nil {
		return
	}
	home := d.Config.CodexDir()
	enabled := d.Config.IsEnabled() && d.Config.HarnessEnabled("codex") && !d.Config.DryRun
	if p.done != nil {
		select {
		case <-p.done:
			result := p.result
			p.done = nil
			p.result = nil
			if result.err != nil {
				d.debugf("Codex quota check: %v", result.err)
			} else if enabled && p.home == home && now.Sub(p.last) < codexQuotaInterval {
				d.observeCodexQuota(result.snapshot, home, p.last, now)
			}
		default:
			return
		}
	}
	if !enabled || d.Rules == nil || p.home == home && now.Sub(p.last) < codexQuotaInterval {
		return
	}
	for _, j := range d.Jobs {
		if !codexQuotaWaits(j, home, now) {
			continue
		}
		p.last, p.home = now, home
		bin, err := deliver.Binary(d.Config, d.Rules.Harness("codex"))
		if err != nil {
			d.debugf("Codex quota check: %v", err)
			return
		}
		done := make(chan struct{})
		result := new(codexQuotaResult)
		p.done, p.result = done, result
		read := p.read
		go func() {
			result.snapshot, result.err = read(bin, home)
			close(done)
		}()
		return
	}
}

func codexQuotaWaits(j *core.Job, home string, now time.Time) bool {
	return j.Harness == "codex" && j.State == core.StatePending && j.Kind == core.KindUsageLimit &&
		j.ResetKnown && j.ResetAt.After(now) && j.DueAt.After(now) && j.LiftedAt.IsZero() &&
		!j.ManualResumeOnly && j.TranscriptPath != "" && accountRoot(j.TranscriptPath) == filepath.Join(home, "sessions")
}

func (d *Daemon) observeCodexQuota(snapshot codexQuotaSnapshot, home string, requested, now time.Time) {
	if snapshot.AccountID == "" || snapshot.Allowed == nil {
		return
	}
	account := sha256.Sum256([]byte(snapshot.AccountID))
	accountHash := hex.EncodeToString(account[:])
	if len(snapshot.Buckets) == 0 && snapshot.Legacy.LimitID != "" {
		snapshot.Buckets = map[string]codexQuotaBucket{snapshot.Legacy.LimitID: snapshot.Legacy}
	}
	for _, j := range d.Jobs {
		if !codexQuotaWaits(j, home, now) || j.LimitAt.After(requested) {
			continue
		}
		binding := j.CodexQuota
		if binding == nil || !binding.ResetAt.Equal(j.ResetAt) {
			if binding := snapshot.matchBlocked(j, accountHash); binding != nil {
				j.CodexQuota = binding
				d.dirty = true
				// This account is the one blocked: a banked reset it holds
				// would lift this limit.
				d.noteBankedReset(j, codexBankedHint(snapshot.ResetCredits, now, d.Local))
			}
			continue
		}
		if binding.AccountHash == accountHash {
			// A reset granted while the session waits is offered too.
			d.noteBankedReset(j, codexBankedHint(snapshot.ResetCredits, now, d.Local))
		}
		bucket, ok := snapshot.Buckets[binding.LimitID]
		if ok && binding.AccountHash == accountHash && *snapshot.Allowed && bucket.Reached == "" && !bucket.SpendControlReached &&
			bucket.Primary.available(now, binding.Primary) && bucket.Secondary.available(now, binding.Secondary) {
			d.lift(j, requested, "Codex reports included usage is available again", false)
		}
	}
}

// Match the original reset to a unique bucket. Older Continuum builds could
// attach the quota-less premium alias to a metered stall.
func (s codexQuotaSnapshot) matchBlocked(j *core.Job, accountHash string) *core.CodexQuotaBinding {
	id := j.LimitID
	if id == "premium" {
		bucket := s.Buckets[id]
		if bucket.Primary == nil && bucket.Secondary == nil && bucket.Reached == "" && !bucket.SpendControlReached {
			id = ""
		}
	}
	var match *core.CodexQuotaBinding
	for key, bucket := range s.Buckets {
		if key == "" || id != "" && key != id || bucket.SpendControlReached || bucket.Reached != "" && bucket.Reached != "rate_limit_reached" {
			continue
		}
		denied := bucket.Reached == "rate_limit_reached" || id == key && !*s.Allowed
		primaryBlocked := bucket.Primary.matches(j.ResetAt) && (bucket.Primary.full() || denied)
		secondaryBlocked := bucket.Secondary.matches(j.ResetAt) && (bucket.Secondary.full() || denied)
		if !primaryBlocked && !secondaryBlocked {
			continue
		}
		if match != nil {
			return nil
		}
		match = &core.CodexQuotaBinding{
			AccountHash: accountHash, LimitID: key, ResetAt: j.ResetAt,
			Primary: bucket.Primary != nil, Secondary: bucket.Secondary != nil,
		}
	}
	return match
}

// Use Codex's stdio transport so CLI-only installs and all release platforms
// can query the signed-in account without a shared socket or a model request.
func readCodexQuota(bin, home string) (codexQuotaSnapshot, error) {
	var snapshot codexQuotaSnapshot
	if !proc.HelpLists(proc.CurrentHelp(bin), "app-server") {
		return snapshot, errors.New("Codex does not list the app-server command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd, err := proc.CommandContext(ctx, bin, "app-server", "--listen", "stdio://")
	if err != nil {
		return snapshot, err
	}
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return snapshot, err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return snapshot, err
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return snapshot, err
	}
	// npm and other launchers can have children that inherit both pipes.
	// Close our ends on timeout even if killing the launcher leaves one open.
	stopClosing := context.AfterFunc(ctx, func() {
		_ = stdin.Close()
		_ = stdout.Close()
	})
	defer func() {
		_ = stdin.Close() // EOF lets Codex and its launcher exit normally.
		_ = cmd.Wait()
		stopClosing()
	}()
	return queryCodexQuota(stdin, stdout)
}

func queryCodexQuota(stdin io.Writer, stdout io.Reader) (codexQuotaSnapshot, error) {
	var snapshot codexQuotaSnapshot
	writer := json.NewEncoder(stdin)
	reader := bufio.NewScanner(stdout)
	reader.Buffer(make([]byte, 4096), 2<<20)
	if err := writer.Encode(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{
		"clientInfo": map[string]string{"name": "continuum", "version": core.Version},
	}}); err != nil {
		return snapshot, err
	}
	var initialized json.RawMessage
	if err := readCodexQuotaReply(reader, 1, &initialized); err != nil {
		return snapshot, err
	}
	if err := writer.Encode(map[string]string{"method": "initialized"}); err != nil {
		return snapshot, err
	}
	if err := writer.Encode(map[string]any{"id": 2, "method": "account/rateLimits/read"}); err != nil {
		return snapshot, err
	}
	err := readCodexQuotaReply(reader, 2, &snapshot)
	return snapshot, err
}

func readCodexQuotaReply(reader *bufio.Scanner, id int, out any) error {
	want := strconv.Itoa(id)
	for reader.Scan() {
		var reply struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(reader.Bytes(), &reply); err != nil {
			return err
		}
		if string(reply.ID) != want {
			continue
		}
		if len(reply.Result) == 0 || string(reply.Result) == "null" {
			return errors.New("Codex app-server did not return account data")
		}
		return json.Unmarshal(reply.Result, out)
	}
	if err := reader.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

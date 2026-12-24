package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// How long a CLI's account report (plan, models, usage) is reused before
// the CLI is asked again. A report with nothing in it is retried sooner:
// the CLI may have been mid-update or slow to start.
const (
	accountTTL      = 5 * time.Minute
	accountEmptyTTL = 30 * time.Second
)

// accountEntry is one cached report and the binary it came from.
type accountEntry struct {
	ModelDir string          `json:"model_dir,omitempty"`
	Account  harness.Account `json:"account"`
	Bin      string          `json:"bin"`
	Mtime    string          `json:"mtime"`
	// Vendor is whether the vendor usage lookup was on for this report.
	// Switching it makes the report stale.
	Vendor bool `json:"vendor,omitempty"`
	// Format is accountFormat when the report was taken; a report in an
	// older format lacks fields a newer AFK reads, and is asked again.
	Format int `json:"format,omitempty"`
}

// accountFormat is the format of a kept report: 2 since reports carry
// the limits on some models alone (Account.ModelWindows), 3 since they
// carry the limits a vendor names over a whole plan (Window.Label) and
// Claude Code's own usage reading.
// Version 4 includes all visible Codex model pages.
const accountFormat = 4

// accountsPath is where account reports are kept between runs:
// AFK_ACCOUNTS_FILE, else ~/.local/state/afk/accounts.json. It holds
// plan names, model names and usage figures; never a login, also when
// the figures came from a vendor usage lookup.
func (c *Core) accountsPath() string {
	if p := c.getenv("AFK_ACCOUNTS_FILE"); p != "" {
		return p
	}
	return filepath.Join(statedir.Dir(c.Home, c.getenv), "accounts.json")
}

// account is how the pool probe asks an installed CLI what this account
// has. Each CLI is asked through its own module in internal/harness; the
// answer is reused for a few minutes, in this process and across runs,
// and dropped when the CLI's binary changes. vendor names the CLIs whose
// saved login may be used to ask the vendor for usage
// (harness.<name>.vendor_usage); for every other CLI no login is read.
// With auto off (discovery.auto), an answer isn't dropped for its age:
// it is kept until ForgetAccounts, or until the binary changes.
func (c *Core) account(vendor map[string]bool, auto bool) func(ctx context.Context, h string) (harness.Account, bool) {
	if c.Accounts != nil {
		return c.Accounts
	}
	if !c.Live {
		return nil
	}
	return func(ctx context.Context, h string) (harness.Account, bool) {
		a, ok := harness.Lookup(h)
		if !ok {
			return harness.Account{}, false
		}
		bin := harness.Locate(c.Harness, a)
		if bin == "" {
			return harness.Account{}, false
		}
		mt := ""
		if fi, err := os.Stat(bin); err == nil {
			mt = strconv.FormatInt(fi.ModTime().UnixNano(), 10)
		}
		dir := ""
		if h == "opencode" {
			dir = c.Cwd
		}
		now := c.now().Unix()
		fresh := func(e accountEntry) bool {
			ttl := accountTTL
			if !e.Account.ModelsKnown && len(e.Account.Windows) == 0 && e.Account.Plan == "" {
				ttl = accountEmptyTTL
			}
			if e.ModelDir != dir || e.Format < accountFormat || e.Bin != bin || e.Mtime != mt || e.Vendor != vendor[h] || e.Account.At <= 0 || now < e.Account.At {
				return false
			}
			return !auto || now-e.Account.At < int64(ttl/time.Second)
		}
		c.acctMu.Lock()
		c.loadAccounts()
		hit, found := c.acctMemo[h]
		c.acctMu.Unlock()
		if found && fresh(hit) {
			return hit.Account, true
		}
		// A CLI that once answered its usage command as a prompt is never
		// given that command again on the same install.
		off := found && hit.Bin == bin && hit.Mtime == mt && hit.Account.UsageCommandSpent
		acct, ok := harness.AskWith(ctx, c.Harness, h, harness.AskOptions{ModelDir: dir, VendorUsage: vendor[h], NoUsageCommand: off})
		if !ok || ctx.Err() != nil {
			return acct, ok
		}
		acct.At = now
		c.acctMu.Lock()
		c.acctMemo[h] = accountEntry{ModelDir: dir, Account: acct, Bin: bin, Mtime: mt, Vendor: vendor[h], Format: accountFormat}
		if b, err := json.Marshal(c.acctMemo); err == nil {
			p := c.accountsPath()
			if os.MkdirAll(filepath.Dir(p), 0o700) == nil {
				_ = statefile.WriteJSON(p, b)
			}
		}
		c.acctMu.Unlock()
		return acct, true
	}
}

// loadAccounts reads the kept reports once. The caller holds acctMu.
func (c *Core) loadAccounts() {
	if c.acctMemo != nil {
		return
	}
	c.acctMemo = map[string]accountEntry{}
	if b, err := os.ReadFile(c.accountsPath()); err == nil {
		_ = json.Unmarshal(b, &c.acctMemo)
	}
	if c.acctMemo == nil {
		// A file holding null decodes to a nil map.
		c.acctMemo = map[string]accountEntry{}
	}
}

// ForgetAccounts marks every kept report stale and drops the kept
// sign-in answers, so each CLI is asked again the next time its account
// is needed (afk harness scan). The reports themselves stay: one that says a CLI's usage command spent a
// turn must keep that command off.
func (c *Core) ForgetAccounts() error {
	// The sign-in answers go too: a scan asks for those again as well.
	if err := ForgetSignIns(c.Home, c.Getenv); err != nil {
		return err
	}
	c.signMu.Lock()
	c.signGeneration++
	c.signMemo = nil
	c.signMu.Unlock()
	c.acctMu.Lock()
	defer c.acctMu.Unlock()
	c.loadAccounts()
	for h, e := range c.acctMemo {
		e.Account.At = 0
		c.acctMemo[h] = e
	}
	b, err := json.Marshal(c.acctMemo)
	if err != nil {
		return err
	}
	p := c.accountsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return statefile.WriteJSON(p, b)
}

// AccountOf is what an installed CLI says about this account (plan,
// models, usage), through the same cache and the same switches the pool
// probe uses: its vendor usage lookup only when the person turned it on.
// The Usage tab asks it for the CLIs the router doesn't probe, so each of
// them still gets a plan card. ok is false when the CLI isn't installed
// or AFK can't ask it here.
func (c *Core) AccountOf(ctx context.Context, s config.Settings, name string) (harness.Account, bool) {
	ask := c.account(s.VendorUsage, s.AutoDiscover)
	if ask == nil {
		return harness.Account{}, false
	}
	return ask(ctx, name)
}

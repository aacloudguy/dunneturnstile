package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
)

const (
	defaultListen = "127.0.0.1:7790"

	memoryWarn = "warn"
	memoryWait = "wait"
)

// Config is <data>/config.json. It is written at the first start, with values that suit the
// computer. Missing fields get those same values. Restart the service after a change.
type Config struct {
	Listen          string            `json:"listen"`
	AllowFrom       []string          `json:"allow_from"`      // addresses or ranges beyond the local network that may connect, such as a VPN's
	Token           string            `json:"token,omitempty"` // from before 0.2, no longer used: every device has its own token now
	OwnerToken      string            `json:"owner_token,omitempty"`
	AllowOpenLAN    bool              `json:"allow_open_lan,omitempty"`
	Names           []string          `json:"names"`              // other names this computer is reached by
	Hosts           map[string]string `json:"hosts"`              // address -> name to show for it
	Cores           int               `json:"cores"`              // cores that claims may share
	RAMBudgetGB     float64           `json:"ram_budget_gb"`      // RAM that claims may share
	MinFreeGB       float64           `json:"min_free_gb"`        // RAM that must stay really free
	WhenMemoryShort string            `json:"when_memory_short"`  // warn | wait
	GPUs            gpuList           `json:"gpus"`               // "auto", or the cards that claims may have
	LocalFirst      bool              `json:"local_first"`        // this computer's own jobs go ahead of everyone else's
	LocalStops      bool              `json:"local_stops_remote"` // and stop running remote jobs if they need the room
	OwnerCheck      bool              `json:"owner_check"`        // hold GPU claims while the owner plays
	OwnerPrograms   []string          `json:"owner_programs"`     // programs that count as the owner's own GPU use
}

func defaultConfig() Config {
	total, _ := memory()
	cfg := Config{
		Listen: defaultListen, AllowFrom: []string{}, Names: []string{}, Hosts: map[string]string{},
		Cores: runtime.NumCPU(), RAMBudgetGB: max(math.Round(total/2), 1), MinFreeGB: max(math.Round(total/8)/2, 0.5),
		WhenMemoryShort: memoryWait, GPUs: gpuList{Auto: true}, OwnerCheck: true, OwnerPrograms: []string{},
	}
	if runtime.GOOS == "darwin" { // macOS keeps memory full on purpose, so waiting could take for ever
		cfg.WhenMemoryShort = memoryWarn
	}
	return cfg
}

func loadConfig(dir string) (Config, error) {
	cfg := defaultConfig()
	path := filepath.Join(dir, "config.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		b, _ = json.MarshalIndent(cfg, "", "  ")
		return cfg, writeFile(path, append(b, '\n'))
	}
	if err != nil {
		return cfg, err
	}
	d := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(b, []byte("\ufeff")))) // Notepad may add a mark
	d.DisallowUnknownFields()
	if err := d.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if err := cfg.check(); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) check() error {
	if c.Cores < 1 || c.RAMBudgetGB <= 0 || c.MinFreeGB < 0 {
		return errors.New("cores and ram_budget_gb must be above 0, min_free_gb 0 or more")
	}
	if c.WhenMemoryShort != memoryWarn && c.WhenMemoryShort != memoryWait {
		return errors.New(`when_memory_short must be "warn" or "wait"`)
	}
	if err := c.GPUs.check(); err != nil {
		return err
	}
	if c.LocalStops && !c.LocalFirst {
		return errors.New("local_stops_remote needs local_first to be true as well")
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if _, err := c.allowed(); err != nil {
		return err
	}
	return nil
}

// allowed are the ranges of allow_from.
func (c Config) allowed() (out []netip.Prefix, err error) {
	for _, v := range c.AllowFrom {
		p, err := netip.ParsePrefix(v)
		if a, err2 := netip.ParseAddr(v); err != nil && err2 == nil {
			p, err = netip.PrefixFrom(a, a.BitLen()), nil
		}
		if err != nil || p.Bits() == 0 {
			return nil, fmt.Errorf("allow_from: %q is not an address such as 100.64.0.7 or a range such as 100.64.0.0/10. A range can't be everything", v)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// unused names the settings from before 0.2 that are still in the file and no longer do anything.
func (c Config) unused() (out []string) {
	if c.Token != "" || c.OwnerToken != "" {
		out = append(out, `"token" and "owner_token" in config.json are no longer used: each device now has its own token, which it gets with a code. You can delete them.`)
	}
	if c.AllowOpenLAN {
		out = append(out, `"allow_open_lan" in config.json is no longer used: other devices always need a code first. You can delete it.`)
	}
	return
}

// isLoopback reports whether a host name or address means this computer only.
func isLoopback(host string) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

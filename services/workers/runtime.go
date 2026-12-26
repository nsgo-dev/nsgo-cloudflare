package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// MaxCPULimit is the most CPU time a script of a paid plan can have for a request. One without a limit of its own has 30 seconds.
const MaxCPULimit = 5 * time.Minute

// ErrSettingKept is a placement or a CPU limit that was to be cleared and that Cloudflare's answer still has.
var ErrSettingKept = errors.New("Cloudflare kept the setting that was to be cleared")

// RuntimeChange is what SetRuntime changes of what a script runs with. What is nil stays.
type RuntimeChange struct {
	// CompatibilityDate is the runtime the code was written for, as "2006-01-02", today's at the latest.
	CompatibilityDate *string
	// CompatibilityFlags turn features of the runtime on or off, such as "nodejs_compat". They take the place of those there are.
	CompatibilityFlags *[]string
	// Placement is as in Settings: "smart", a cloud region, a host with its port, a hostname, or empty to run where the visitor is.
	Placement *string
	// CPULimit is the CPU time of a request, in whole milliseconds, and zero for what the plan gives. Only a paid plan can have one.
	CPULimit *time.Duration
}

// SetRuntime changes what the script runs with, and deploys it so, as AddBindings does. Its bindings and secrets stay.
func (c *Client) SetRuntime(ctx context.Context, accountID, script string, to RuntimeChange) error {
	change := map[string]any{}
	if to.CompatibilityDate != nil {
		change["compatibility_date"] = *to.CompatibilityDate
	}
	if to.CompatibilityFlags != nil {
		change["compatibility_flags"] = append([]string{}, *to.CompatibilityFlags...)
	}
	if to.Placement != nil {
		change["placement"] = placing(*to.Placement)
	}
	if to.CPULimit != nil {
		now, err := c.current(ctx, accountID, script)
		if err != nil {
			return err
		}
		// The limit of subrequests is in the same object.
		limits := map[string]any{}
		if raw := now["limits"]; len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &limits); err != nil {
				return fmt.Errorf("reading the script's limits: %w", err)
			}
		}
		delete(limits, "cpu_ms")
		if *to.CPULimit > 0 {
			limits["cpu_ms"] = to.CPULimit.Milliseconds()
		}
		change["limits"] = limits
	}
	kept, err := c.bound(ctx, accountID, script)
	if err != nil {
		return err
	}
	now, err := c.revise(ctx, accountID, script, change, kept)
	if err != nil {
		return err
	}
	if to.Placement != nil && *to.Placement == "" && now.Placement != "" || to.CPULimit != nil && *to.CPULimit == 0 && now.CPULimit != 0 {
		return ErrSettingKept
	}
	return nil
}

// placing is a placement as the API takes it.
func placing(at string) map[string]string {
	_, port, colon := strings.Cut(at, ":")
	switch {
	case at == "":
		return map[string]string{}
	case at == "smart":
		return map[string]string{"mode": at}
	case !colon:
		return map[string]string{"hostname": at}
	}
	if _, err := strconv.ParseUint(port, 10, 16); err == nil {
		return map[string]string{"host": at}
	}
	return map[string]string{"region": at}
}

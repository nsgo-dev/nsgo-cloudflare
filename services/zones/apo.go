package zones

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

// APO is the value of the setting PlatformOptimization, which has Cloudflare keep whole pages of a WordPress site.
type APO struct {
	Enabled bool
	// ByDevice keeps a page of its own for phones, tablets and computers. Changing it empties the cache.
	ByDevice bool
	// Hostnames are those it works for, which the plugin in WordPress adds to.
	Hostnames []string
	// Proxied, WordPress and Plugin are what Cloudflare found: that requests come through it, that WordPress answers them, and that Cloudflare's plugin is there, without which pages go stale.
	Proxied, WordPress, Plugin bool
}

// apo is PlatformOptimization's value. Cloudflare takes it only whole.
type apo struct {
	Enabled   bool     `json:"enabled"`
	ByDevice  bool     `json:"cache_by_device_type"`
	Hostnames []string `json:"hostnames"`
	Proxied   bool     `json:"cf"`
	WordPress bool     `json:"wordpress"`
	Plugin    bool     `json:"wp_plugin"`
}

// APO reads the value of the setting PlatformOptimization, which is all off where Cloudflare has none.
func (s Setting) APO() (APO, error) {
	if s.Value == "" {
		return APO{}, nil
	}
	var v apo
	if err := json.Unmarshal([]byte(s.Value), &v); err != nil {
		return APO{}, fmt.Errorf("reading %s: %w", s.ID, err)
	}
	return APO(v), nil
}

// UpdateAPO applies change to the setting PlatformOptimization as it is now, and keeps what else its value holds.
func (c *Client) UpdateAPO(ctx context.Context, zoneID string, change func(*APO)) (Setting, error) {
	now, err := c.Setting(ctx, zoneID, PlatformOptimization)
	if err != nil {
		return Setting{}, err
	}
	to, err := now.APO()
	if err != nil {
		return Setting{}, err
	}
	change(&to)
	if to.Hostnames == nil {
		to.Hostnames = []string{}
	}
	value := map[string]any{}
	if now.Value != "" {
		if err := json.Unmarshal([]byte(now.Value), &value); err != nil {
			return Setting{}, err
		}
	}
	value["enabled"], value["cache_by_device_type"], value["hostnames"] = to.Enabled, to.ByDevice, to.Hostnames
	value["cf"], value["wordpress"], value["wp_plugin"] = to.Proxied, to.WordPress, to.Plugin
	data, err := json.Marshal(value)
	if err != nil {
		return Setting{}, err
	}
	return c.Set(ctx, zoneID, PlatformOptimization, string(data))
}

// apo is the section of the switch over PlatformOptimization, and of what holds while it is on.
func (s *settings) apo(cx *core.Scope) core.Node {
	task := kit.NewTask(cx)
	now := func() APO {
		v, _ := s.setting(PlatformOptimization)
		a, _ := v.APO()
		return a
	}
	toggle := func(title, id string, detail func() string, on func() bool, set func(a *APO, on bool)) core.Node {
		return ui.FormRow{Title: title, DetailFunc: detail, TestID: id + "-row", Control: ui.Switch{Label: title, TestID: id, Checked: on,
			Disabled: func() bool { return s.locked(PlatformOptimization) || task.Busy() }, OnChange: func(on bool) {
				var saved Setting
				task.Run(func(ctx context.Context) (err error) {
					saved, err = s.client.UpdateAPO(ctx, s.zoneID, func(a *APO) { set(a, on) })
					return err
				}, func() { s.settle(saved) })
			}}}
	}
	return ui.FormSection{Title: "WordPress", Children: []core.Node{
		toggle("Automatic Platform Optimization", PlatformOptimization, func() string {
			if why := s.reason(PlatformOptimization); why != "" {
				return why
			}
			a := now()
			if v, _ := s.setting(PlatformOptimization); v.Value != "" && !a.Plugin {
				return locales.ApoPlugin(cx)
			}
			if a.Enabled {
				return strings.Join(a.Hostnames, ", ")
			}
			return ""
		}, func() bool { return now().Enabled }, func(a *APO, on bool) { a.Enabled = on }),
		core.Show{When: func() bool { return now().Enabled }, Then: func(cx *core.Scope) core.Node {
			return toggle(locales.ApoByDevice(cx), "apo-by-device", nil, func() bool { return now().ByDevice }, func(a *APO, on bool) { a.ByDevice = on })
		}},
	}}
}

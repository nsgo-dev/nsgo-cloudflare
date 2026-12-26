package zones

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

// HSTS is what the setting SecurityHeader has a zone tell browsers with every answer over HTTPS. A browser keeps to it until MaxAge has passed, whatever becomes of the setting.
type HSTS struct {
	Enabled bool
	// MaxAge is how long a browser opens the site only over HTTPS, counted from the last answer it had. With 0 it forgets the site at once.
	MaxAge time.Duration
	// Subdomains has it apply to every host under the one that answers.
	Subdomains bool
	// Preload lets browsers carry the site in their own list, for which its owner applies to them.
	Preload bool
	// NoSniff sends "X-Content-Type-Options: nosniff", which Cloudflare keeps in the same setting.
	NoSniff bool
}

// header is SecurityHeader's value.
type header struct {
	Transport struct {
		Enabled    bool    `json:"enabled"`
		MaxAge     float64 `json:"max_age"`
		Subdomains bool    `json:"include_subdomains"`
		Preload    bool    `json:"preload"`
		NoSniff    bool    `json:"nosniff"`
	} `json:"strict_transport_security"`
}

// HSTS reads the value of the setting SecurityHeader.
func (s Setting) HSTS() (HSTS, error) {
	var h header
	if err := json.Unmarshal([]byte(s.Value), &h); err != nil {
		return HSTS{}, fmt.Errorf("reading %s: %w", s.ID, err)
	}
	t := h.Transport
	return HSTS{Enabled: t.Enabled, MaxAge: time.Duration(t.MaxAge) * time.Second, Subdomains: t.Subdomains, Preload: t.Preload, NoSniff: t.NoSniff}, nil
}

// SetHSTS changes the setting SecurityHeader. Turning it on cannot simply be taken back: see HSTS.
func (c *Client) SetHSTS(ctx context.Context, zoneID string, to HSTS) (Setting, error) {
	var h header
	t := &h.Transport
	t.Enabled, t.MaxAge, t.Subdomains, t.Preload, t.NoSniff = to.Enabled, to.MaxAge.Seconds(), to.Subdomains, to.Preload, to.NoSniff
	value, err := json.Marshal(h)
	if err != nil {
		return Setting{}, err
	}
	return c.Set(ctx, zoneID, SecurityHeader, string(value))
}

// maxAges are what the form offers, from Cloudflare's shortest, a month, to the year that browsers' lists ask for.
var maxAges = []time.Duration{0, 30 * day, 60 * day, 90 * day, 180 * day, 365 * day}

// hsts is the setting's value as last read, which is all off while there is none.
func (s *settings) hsts() HSTS {
	v, _ := s.setting(SecurityHeader)
	h, _ := v.HSTS()
	return h
}

// hstsRow says what holds, and opens the form that changes it.
func (s *settings) hstsRow(cx *core.Scope, open *core.Signal[bool]) core.Node {
	detail := func() string {
		if why := s.reason(SecurityHeader); why != "" {
			return why
		}
		if v, _ := s.setting(SecurityHeader); v.Value == "" {
			// What could not be read is not off.
			return "—"
		}
		if h := s.hsts(); h.Enabled {
			return locales.HstsOn(cx, kit.Length(cx, h.MaxAge))
		}
		return locales.SslOff(cx)
	}
	return ui.FormRow{Title: "HSTS", DetailFunc: detail, TestID: SecurityHeader + "-row",
		Control: ui.Button{Text: locales.Change(cx), Label: locales.ChangeHsts(cx), Variant: ui.ButtonSecondary, Disabled: func() bool { return s.locked(SecurityHeader) }, OnPress: func() { open.Set(true) }, TestID: SecurityHeader}}
}

func (s *settings) hstsForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	on, subdomains, preload, noSniff, sure := core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, false)
	age := core.NewSignal(cx, time.Duration(0))
	was := core.NewSignal(cx, HSTS{})
	var saved Setting
	cx.Effect(func() {
		if !open.Get() {
			return
		}
		h := core.Untracked(cx, s.hsts)
		was.Set(h)
		on.Set(h.Enabled)
		subdomains.Set(h.Subdomains)
		preload.Set(h.Preload)
		noSniff.Set(h.NoSniff)
		sure.Set(false)
		age.Set(h.MaxAge)
		if !h.Enabled && h.MaxAge == 0 {
			// A month is the shortest time to find out what does not work without HTTPS.
			age.Set(30 * day)
		}
	})
	chosen := func() HSTS {
		h := was.Get()
		h.Enabled, h.NoSniff = on.Get(), noSniff.Get()
		if h.Enabled {
			h.MaxAge, h.Subdomains, h.Preload = age.Get(), subdomains.Get(), preload.Get()
		}
		return h
	}
	// binds reports whether browsers would be held to more than they are, which the user has to agree to.
	binds := func() bool {
		h, old := chosen(), was.Get()
		return h.Enabled && h.MaxAge > 0 && (!old.Enabled || h.MaxAge > old.MaxAge || h.Subdomains && !old.Subdomains || h.Preload && !old.Preload)
	}
	ages := func() []ui.Option[time.Duration] {
		list := maxAges
		if v := age.Get(); !slices.Contains(list, v) {
			list = append(slices.Clone(list), v)
		}
		options := make([]ui.Option[time.Duration], len(list))
		for i, d := range list {
			options[i] = ui.Option[time.Duration]{Value: d, Label: kit.Length(cx, d), TestID: "max-age-" + strconv.Itoa(int(d/day))}
			if d == 0 {
				options[i].Label = locales.MaxAgeNone(cx)
			}
		}
		return options
	}
	toggle := func(title, detail, id string, value *core.Signal[bool]) core.Node {
		return ui.FormRow{Title: title, Detail: detail, Control: ui.Switch{Label: title, Checked: value.Get, OnChange: value.Set, TestID: id}}
	}
	return kit.Form{Open: open, Title: "HSTS", TestID: "hsts-form",
		Valid: func() bool { return !binds() || sure.Get() },
		Submit: func() func(ctx context.Context) error {
			to := core.Untracked(cx, chosen)
			return func(ctx context.Context) (err error) {
				saved, err = s.client.SetHSTS(ctx, s.zoneID, to)
				return err
			}
		},
		Done:   func() { s.settle(saved) },
		Reload: s.resource.Refetch,
		Fields: []core.Node{
			ui.FormSection{Children: []core.Node{
				toggle(locales.HstsHeader(cx), "", "hsts-on", on),
				core.Show{When: on.Get, Then: func(cx *core.Scope) core.Node {
					return core.Group{
						ui.FormRow{Title: locales.MaxAge(cx), Control: ui.Select[time.Duration]{Label: locales.MaxAge(cx), OptionsFunc: ages, Value: age.Get, OnChange: age.Set, Style: core.Style{Width: core.Pt(170)}, TestID: "hsts-age"}},
						toggle(locales.IncludeSubdomains(cx), locales.IncludeSubdomainsDetail(cx), "hsts-subdomains", subdomains),
						toggle(locales.Preload(cx), locales.PreloadDetail(cx), "hsts-preload", preload),
					}
				}},
				toggle(locales.NoSniff(cx), "", "hsts-nosniff", noSniff),
			}},
			core.Show{When: binds, Then: func(cx *core.Scope) core.Node {
				return core.Group{warning(lucide.TriangleAlert, "hsts-warning", func() string { return locales.HstsWarning(cx) }),
					ui.Checkbox{Text: locales.Understood(cx), Checked: sure.Get, OnChange: sure.Set, TestID: "hsts-sure"}}
			}},
			core.Show{When: func() bool { return !on.Get() && was.Get().Enabled }, Then: func(cx *core.Scope) core.Node {
				return warning(lucide.TriangleAlert, "hsts-later", func() string { return locales.HstsLater(cx) })
			}},
		}}
}

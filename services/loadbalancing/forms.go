package loadbalancing

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/loadbalancing/locales"
)

// What the dialogs start something new with. A pool that Cloudflare is not told the regions of is checked from every data center, which only the Enterprise plan has.
var (
	newBalancer = Balancer{Enabled: true, Proxied: true, Steering: SteerOff, Affinity: AffinityNone}
	newPool     = Pool{Enabled: true, Least: 1, Steering: SteerRandom, Regions: []string{"ENAM", "WEU"}}
	newMonitor  = Monitor{Type: CheckHTTPS, Interval: 60, Timeout: 5, Retries: 2, HTTP: HTTPCheck{Method: "GET", Path: "/", Codes: "2xx"}}
)

var full = core.Style{Width: core.Pct(100)}

// number reads a field, and clears ok when it is no whole number from least to most.
func number(field *core.Signal[string], least, most int, ok *bool) int {
	n, whole := input.Number(field.Get())
	*ok = *ok && whole && n >= least && n <= most
	return n
}

func numberField(label string, value *core.Signal[string], id string) core.Node {
	return core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(120), MinWidth: core.Pt(0)}, Children: []core.Node{kit.TextField(label, value, ui.Input{KeyboardType: core.KeyboardNumber, TestID: id})}}
}

func beside(fields ...core.Node) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12, AlignItems: core.AlignEnd}, Children: fields}
}

func toggle(label string, value *core.Signal[bool], id string) core.Node {
	return core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween}, core.Text{Content: label, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, ui.Switch{Label: label, Checked: value.Get, OnChange: value.Set, TestID: id})
}

func choice(label string, value *core.Signal[string], options []ui.Option[string], id string) core.Node {
	return kit.Field{Label: label, Control: ui.Select[string]{Options: options, Value: value.Get, OnChange: value.Set, Label: label, Style: full, TestID: id}}
}

// nameField is a text the keyboard is not to mend.
func nameField(label, rule, hint, id string, value *core.Signal[string], bad func() bool) core.Node {
	return kit.Field{Label: label, Rule: rule, Invalid: func() bool { return strings.TrimSpace(value.Get()) != "" && bad() },
		Control: ui.Input{Label: label, Value: value.Get, OnChange: value.Set, Placeholder: hint, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: id}}
}

// steerings are the ways of all to choose from, and now, which may be one that takes more than a choice.
func steerings(cx *core.Scope, now string, all ...string) []ui.Option[string] {
	if !slices.Contains(all, now) {
		all = append(all, now)
	}
	options := make([]ui.Option[string], len(all))
	for i, s := range all {
		options[i] = ui.Option[string]{Value: s, Label: steerText(cx, s)}
	}
	return options
}

func goodName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(c rune) bool {
		return c != '-' && c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z')
	})
}

// balancerForm is the dialog that adds a load balancer or changes one.
type balancerForm struct {
	p                            *page
	open                         *core.Signal[bool]
	editing                      *core.Signal[Balancer]
	name, note                   *core.Signal[string]
	proxied                      *core.Signal[bool]
	pools                        *core.Signal[[]string]
	fallback, steering, affinity *core.Signal[string]
}

func newBalancerForm(p *page) *balancerForm {
	text := func() *core.Signal[string] { return core.NewSignal(p.cx, "") }
	return &balancerForm{p: p, open: core.NewSignal(p.cx, false), editing: core.NewSignalFunc(p.cx, Balancer{}, nil), name: text(), note: text(), proxied: core.NewSignal(p.cx, true), pools: core.NewSignalFunc[[]string](p.cx, nil, nil), fallback: text(), steering: text(), affinity: text()}
}

// ask opens the dialog on b, a new load balancer when it has no ID.
func (f *balancerForm) ask(b Balancer) {
	f.editing.Set(b)
	for field, text := range map[*core.Signal[string]]string{f.name: b.Name, f.note: b.Description, f.fallback: b.Fallback, f.steering: b.Steering, f.affinity: b.Affinity} {
		field.Set(text)
	}
	f.proxied.Set(b.Proxied)
	f.pools.Set(b.Pools)
	f.open.Set(true)
}

// read is the load balancer the dialog holds, with the rest as in old.
func (f *balancerForm) read(old Balancer) (b Balancer, ok bool) {
	b = old
	if old.ID == "" {
		b.Name = input.Host(f.name.Get())
	}
	b.Description, b.Proxied, b.Pools, b.Steering, b.Affinity = strings.TrimSpace(f.note.Get()), f.proxied.Get(), f.pools.Get(), f.steering.Get(), f.affinity.Get()
	if !b.Proxied {
		// Without the requests there is no visitor to tell from another.
		b.Affinity = AffinityNone
	}
	b.Fallback = f.fallback.Get()
	if b.Fallback == "" && len(b.Pools) > 0 {
		b.Fallback = b.Pools[len(b.Pools)-1]
	}
	return b, len(b.Pools) > 0 && (old.ID != "" || f.goodHost(b.Name))
}

// goodHost reports whether name is a hostname of the zone, or a wildcard for them.
func (f *balancerForm) goodHost(name string) bool {
	host, zone := strings.TrimPrefix(name, "*."), input.Host(f.p.ZoneName)
	return input.IsDomain(host) && (zone == "" || host == zone || strings.HasSuffix(host, "."+zone))
}

func (f *balancerForm) render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		p, old := f.p, f.editing.Get()
		fresh := old.ID == ""
		title, list := locales.EditBalancer(cx), []core.Node{}
		if fresh {
			title = locales.AddBalancer(cx)
			list = append(list, nameField(locales.Hostname(cx), locales.HostnameRule(cx), "www."+cmp.Or(p.ZoneName, "example.com"), "balancer-name", f.name, func() bool { return !f.goodHost(input.Host(f.name.Get())) }))
		}
		affinities := []ui.Option[string]{}
		for _, a := range []string{AffinityNone, AffinityCookie, AffinityAddress, AffinityHeader} {
			// Which headers tell the visitors apart is not asked here.
			if a != AffinityHeader || old.Affinity == AffinityHeader {
				affinities = append(affinities, ui.Option[string]{Value: a, Label: affinityText(cx, a)})
			}
		}
		fallbacks := func() []ui.Option[string] {
			all, _ := p.pools.Get()
			options := []ui.Option[string]{}
			if old.Fallback == "" {
				options = append(options, ui.Option[string]{Value: "", Label: locales.FallbackLast(cx)})
			}
			for _, o := range all {
				options = append(options, ui.Option[string]{Value: o.ID, Label: o.Name})
			}
			return options
		}
		list = append(list,
			f.poolsField(cx),
			kit.Field{Label: locales.Fallback(cx), Control: ui.Select[string]{OptionsFunc: fallbacks, Value: f.fallback.Get, OnChange: f.fallback.Set, Label: locales.Fallback(cx), Style: full, TestID: "balancer-fallback"}},
			choice(locales.Steering(cx), f.steering, steerings(cx, old.Steering, SteerOff, SteerRandom, SteerFastest, SteerRequests, SteerConnections), "balancer-steering"),
			toggle(locales.Proxied(cx), f.proxied, "balancer-proxied"),
			core.Show{When: f.proxied.Get, Then: func(cx *core.Scope) core.Node {
				return choice(locales.Affinity(cx), f.affinity, affinities, "balancer-affinity")
			}},
			kit.TextField(locales.Note(cx), f.note, ui.Input{TestID: "balancer-note"}),
		)
		var saved Balancer
		return kit.Form{Open: f.open, Title: title, TestID: "balancer-form", Reload: p.balancers.Refetch, Fields: list,
			Valid: func() bool { b, ok := f.read(old); return ok && (fresh || !alike(b, old)) },
			Unsaved: func() bool {
				b, _ := f.read(old)
				return !alike(b, old) && f.open.Get() && (!fresh || b.Name != "" || len(b.Pools) > 0)
			},
			Submit: func() func(ctx context.Context) error {
				next, changed := core.Untracked(cx, func() Balancer { b, _ := f.read(old); return b }), errors.New(locales.Changed(p.cx))
				return func(ctx context.Context) (err error) {
					if fresh {
						saved, err = p.client.CreateBalancer(ctx, p.ZoneID, next)
						return err
					}
					saved, err = p.client.UpdateBalancer(ctx, p.ZoneID, old.ID, func(now *Balancer) error {
						if !alike(now, old) {
							return changed
						}
						*now = next
						return nil
					})
					return err
				}
			},
			Done: func() {
				kit.Notify(p.cx, locales.Saved(p.cx))
				settle(p.cx, p.balancers, saved, func(b Balancer) bool { return b.ID == saved.ID })
				if fresh {
					p.nav.Push(place{balancer: saved.ID})
				}
			}}
	})
}

// poolsField are the pools of a load balancer in their order, with a way to add another.
func (f *balancerForm) poolsField(cx *core.Scope) core.Node {
	options := func() []ui.Option[string] {
		var list []ui.Option[string]
		all, _ := f.p.pools.Get()
		for _, o := range all {
			if !slices.Contains(f.pools.Get(), o.ID) {
				list = append(list, ui.Option[string]{Value: o.ID, Label: o.Name})
			}
		}
		return list
	}
	return kit.Field{Label: locales.Pools(cx), Control: core.VStack(core.Style{Gap: 8},
		core.Show{When: func() bool { return len(f.pools.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(4, 0)}, Children: []core.Node{
				core.Each(f.pools.Get, func(id string) string { return id }, f.poolRow)}}
		}},
		core.Show{When: func() bool { return len(options()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.Select[string]{OptionsFunc: options, Value: func() string { return "" }, Placeholder: locales.AttachPool(cx), Label: locales.AttachPool(cx), Style: full, TestID: "attach",
				OnChange: func(id string) { f.pools.Set(append(slices.Clone(f.pools.GetUntracked()), id)) }}
		}})}
}

func (f *balancerForm) poolRow(cx *core.Scope, item func() string, index func() int) core.Node {
	name := func() string { return f.p.poolName(item()) }
	move := func(by int) func() {
		return func() {
			list, i := slices.Clone(f.pools.GetUntracked()), core.Untracked(cx, index)
			if j := i + by; j >= 0 && j < len(list) {
				list[i], list[j] = list[j], list[i]
				f.pools.Set(list)
			}
		}
	}
	return core.HStack(core.Style{Gap: 4, Padding: core.Edges{Left: 10, Right: 6}, MinHeight: core.Pt(40)},
		core.Text{ContentFunc: func() string { return strconv.Itoa(index() + 1) }, Style: ui.TypeBody.Merge(core.Style{Color: ui.ColorFaint, MinWidth: core.Pt(18)})},
		core.Text{ContentFunc: name, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "attached"},
		ui.IconButton{Icon: lucide.ArrowUp, LabelFunc: func() string { return locales.MoveUp(cx, name()) }, Disabled: func() bool { return index() == 0 }, OnPress: move(-1), TestID: "attached-up"},
		ui.IconButton{Icon: lucide.ArrowDown, LabelFunc: func() string { return locales.MoveDown(cx, name()) }, Disabled: func() bool { return index() >= len(f.pools.Get())-1 }, OnPress: move(1), TestID: "attached-down"},
		ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.Remove(cx, name()) }, TestID: "attached-remove", OnPress: func() {
			i := core.Untracked(cx, index)
			f.pools.Set(slices.Delete(slices.Clone(f.pools.GetUntracked()), i, i+1))
		}},
	)
}

// serverFields are what a server is asked for.
type serverFields struct{ name, address, port, weight, host *core.Signal[string] }

func newServerFields(cx *core.Scope) serverFields {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	return serverFields{text(), text(), text(), text(), text()}
}

func (f serverFields) set(o Origin) {
	port := ""
	if o.Port > 0 {
		port = strconv.Itoa(o.Port)
	}
	for field, text := range map[*core.Signal[string]]string{f.name: o.Name, f.address: o.Address, f.port: port, f.weight: strconv.FormatFloat(o.Weight, 'f', -1, 64), f.host: o.Host} {
		field.Set(text)
	}
}

// read is the server the fields hold, whose address none of others has.
func (f serverFields) read(old Origin, others []Origin) (o Origin, ok bool) {
	o, ok = old, true
	o.Address = f.at()
	o.Name, o.Host = cmp.Or(strings.TrimSpace(f.name.Get()), o.Address), strings.TrimSpace(input.ASCII(input.Narrow(f.host.Get())))
	o.Port = 0
	if strings.TrimSpace(f.port.Get()) != "" {
		o.Port = number(f.port, 1, 65535, &ok)
	}
	weight, err := strconv.ParseFloat(strings.TrimSpace(input.Narrow(f.weight.Get())), 64)
	o.Weight = weight
	return o, ok && err == nil && weight >= 0 && weight <= 1 && goodAddress(o.Address) && !slices.ContainsFunc(others, func(other Origin) bool { return strings.EqualFold(other.Address, o.Address) })
}

func (f serverFields) at() string {
	return strings.TrimSpace(input.ASCII(input.Narrow(f.address.Get())))
}

// goodAddress takes a name or an IP address: one colon is a port's, which has a field of its own.
func goodAddress(a string) bool {
	return a != "" && !strings.ContainsAny(a, "/ []") && strings.Count(a, ":") != 1
}

func (f serverFields) nodes(cx *core.Scope, others []Origin) []core.Node {
	return []core.Node{
		nameField(locales.Address(cx), locales.AddressRule(cx), "192.0.2.10", "server-address", f.address, func() bool {
			return !goodAddress(f.at()) || slices.ContainsFunc(others, func(o Origin) bool { return strings.EqualFold(o.Address, f.at()) })
		}),
		kit.TextField(locales.ServerName(cx), f.name, ui.Input{NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "server-name"}),
		kit.TextField(locales.HostHeader(cx), f.host, ui.Input{NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "server-host"}),
		beside(core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(120), MinWidth: core.Pt(0)}, Children: []core.Node{kit.TextField(locales.Port(cx), f.port, ui.Input{Placeholder: locales.PortUsual(cx), KeyboardType: core.KeyboardNumber, TestID: "server-port"})}},
			core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(120), MinWidth: core.Pt(0)}, Children: []core.Node{kit.TextField(locales.Weight(cx), f.weight, ui.Input{KeyboardType: core.KeyboardDecimal, TestID: "server-weight"})}}),
	}
}

// poolForm is the dialog that adds a pool with its first server, or changes one but for its servers, which its page has.
type poolForm struct {
	p                                    *page
	open                                 *core.Signal[bool]
	editing                              *core.Signal[Pool]
	name, note, monitor, least, steering *core.Signal[string]
	regions                              *core.Signal[[]string]
	server                               serverFields
}

func newPoolForm(p *page) *poolForm {
	text := func() *core.Signal[string] { return core.NewSignal(p.cx, "") }
	return &poolForm{p: p, open: core.NewSignal(p.cx, false), editing: core.NewSignalFunc(p.cx, Pool{}, nil), name: text(), note: text(), monitor: text(), least: text(), steering: text(), regions: core.NewSignalFunc[[]string](p.cx, nil, nil), server: newServerFields(p.cx)}
}

// ask opens the dialog on o, a new pool when it has no ID.
func (f *poolForm) ask(o Pool) {
	f.editing.Set(o)
	for field, text := range map[*core.Signal[string]]string{f.name: o.Name, f.note: o.Description, f.monitor: o.Monitor, f.least: strconv.Itoa(o.Least), f.steering: o.Steering} {
		field.Set(text)
	}
	f.regions.Set(o.Regions)
	f.server.set(Origin{Weight: 1})
	f.open.Set(true)
}

func (f *poolForm) read(old Pool) (o Pool, ok bool) {
	o, ok = old, true
	o.Name, o.Description, o.Monitor, o.Steering, o.Regions = strings.TrimSpace(f.name.Get()), strings.TrimSpace(f.note.Get()), f.monitor.Get(), f.steering.Get(), f.regions.Get()
	o.Least = number(f.least, 0, 1000, &ok)
	if old.ID == "" {
		first, good := f.server.read(Origin{Enabled: true}, nil)
		o.Origins, ok = []Origin{first}, ok && good
	}
	return o, ok && goodName(o.Name)
}

// sameSet reports whether a and b have the same in them, whose order means nothing.
func sameSet(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(v string) bool { return !slices.Contains(b, v) })
}

// same reports whether o and as are set alike.
func (o Pool) same(as Pool) bool {
	regions := sameSet(o.Regions, as.Regions)
	o.Regions, as.Regions = nil, nil
	return regions && alike(o, as)
}

func (f *poolForm) render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		p, old := f.p, f.editing.Get()
		fresh := old.ID == ""
		title := locales.EditPool(cx)
		list := []core.Node{nameField(locales.Name(cx), locales.NameRule(cx), "", "pool-name", f.name, func() bool { return !goodName(strings.TrimSpace(f.name.Get())) })}
		if fresh {
			title = locales.AddPool(cx)
			list = append(list, f.server.nodes(cx, nil)...)
		}
		if old.Group == "" {
			monitors := func() []ui.Option[string] {
				options := []ui.Option[string]{{Value: "", Label: locales.NoMonitor(cx)}}
				all, _ := p.monitors.Get()
				for _, m := range all {
					options = append(options, ui.Option[string]{Value: m.ID, Label: m.name()})
				}
				return options
			}
			list = append(list, kit.Field{Label: locales.Monitor(cx), Control: ui.Select[string]{OptionsFunc: monitors, Value: f.monitor.Get, OnChange: f.monitor.Set, Label: locales.Monitor(cx), Style: full, TestID: "pool-monitor"}})
		}
		list = append(list,
			kit.TextField(locales.Least(cx), f.least, ui.Input{KeyboardType: core.KeyboardNumber, TestID: "pool-least"}),
			choice(locales.Steering(cx), f.steering, steerings(cx, old.Steering, SteerRandom, SteerHash, SteerRequests, SteerConnections), "pool-steering"),
			kit.TextField(locales.Note(cx), f.note, ui.Input{TestID: "pool-note"}),
			core.Show{When: func() bool { return old.Group != "" || f.monitor.Get() != "" }, Then: f.places},
		)
		var saved Pool
		return kit.Form{Open: f.open, Title: title, TestID: "pool-form", Reload: p.pools.Refetch, Fields: list,
			Valid: func() bool { o, ok := f.read(old); return ok && (fresh || !o.same(old)) },
			Unsaved: func() bool {
				o, _ := f.read(old)
				if fresh {
					return o.Name != "" || f.server.at() != ""
				}
				return !o.same(old)
			},
			Submit: func() func(ctx context.Context) error {
				next, changed := core.Untracked(cx, func() Pool { o, _ := f.read(old); return o }), errors.New(locales.Changed(p.cx))
				return func(ctx context.Context) (err error) {
					if fresh {
						saved, err = p.client.CreatePool(ctx, p.AccountID, next)
						return err
					}
					saved, err = p.client.UpdatePool(ctx, p.AccountID, old.ID, func(now *Pool) error {
						if !now.same(old) {
							return changed
						}
						*now = next
						return nil
					})
					return err
				}
			},
			Done: func() {
				kit.Notify(p.cx, locales.Saved(p.cx))
				p.savedPool(saved)
				if fresh {
					p.nav.Push(place{pool: saved.ID})
				}
			}}
	})
}

// places are the regions to check from.
func (f *poolForm) places(cx *core.Scope) core.Node {
	boxes := make([]core.Node, len(CheckRegions))
	for i, id := range CheckRegions {
		boxes[i] = ui.Checkbox{Text: regionText(cx, id), Checked: func() bool { return slices.Contains(f.regions.Get(), id) }, TestID: "region-" + id, Style: core.Style{FlexBasis: core.Pt(150), FlexGrow: 1}, OnChange: func(on bool) {
			list := slices.DeleteFunc(slices.Clone(f.regions.GetUntracked()), func(r string) bool { return r == id })
			if on {
				list = append(list, id)
			}
			f.regions.Set(list)
		}}
	}
	return kit.Field{Label: locales.Regions(cx), Control: core.View{Role: core.RoleGroup, Label: locales.Regions(cx), Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8}, Children: boxes}}
}

// originForm is the dialog that adds a server to a pool or changes one.
type originForm struct {
	p       *page
	open    *core.Signal[bool]
	pool    *core.Signal[Pool]
	editing *core.Signal[Origin]
	fields  serverFields
}

func newOriginForm(p *page) *originForm {
	return &originForm{p: p, open: core.NewSignal(p.cx, false), pool: core.NewSignalFunc(p.cx, Pool{}, nil), editing: core.NewSignalFunc(p.cx, Origin{}, nil), fields: newServerFields(p.cx)}
}

// ask opens the dialog on the server o of the pool in, a new one when it has no address.
func (f *originForm) ask(in Pool, o Origin) {
	f.pool.Set(in)
	f.editing.Set(o)
	f.fields.set(o)
	f.open.Set(true)
}

func (f *originForm) render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		p, in, old := f.p, f.pool.Get(), f.editing.Get()
		fresh := old.Address == ""
		others := slices.DeleteFunc(slices.Clone(in.Origins), func(o Origin) bool { return o.Address == old.Address })
		// save has change edit the servers of the pool, unless this one is no longer what the dialog was opened on.
		save := func(ctx context.Context, changed error, change func(list []Origin, at int) []Origin) (Pool, error) {
			return p.client.UpdatePool(ctx, p.AccountID, in.ID, func(now *Pool) error {
				at := now.at(old.Address)
				if !fresh && (at < 0 || now.Origins[at] != old) {
					return changed
				}
				now.Origins = change(now.Origins, at)
				return nil
			})
		}
		title := locales.EditServer(cx)
		if fresh {
			title = locales.AddServer(cx)
		}
		var saved Pool
		form := kit.Form{Open: f.open, Title: title, TestID: "server-form", Reload: p.pools.Refetch, Fields: f.fields.nodes(cx, others),
			Valid:   func() bool { o, ok := f.fields.read(old, others); return ok && o != old },
			Unsaved: func() bool { o, _ := f.fields.read(old, others); return o != old && (!fresh || o.Address != "") },
			Submit: func() func(ctx context.Context) error {
				next, changed := core.Untracked(cx, func() Origin { o, _ := f.fields.read(old, others); return o }), errors.New(locales.Changed(p.cx))
				return func(ctx context.Context) (err error) {
					saved, err = save(ctx, changed, func(list []Origin, at int) []Origin {
						if fresh {
							return append(list, next)
						}
						list[at] = next
						return list
					})
					return err
				}
			},
			Done: func() {
				kit.Notify(p.cx, locales.Saved(p.cx))
				p.savedPool(saved)
			}}
		if !fresh && len(others) > 0 {
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "server-delete", OnPress: func() {
				f.open.Set(false)
				changed := errors.New(locales.Changed(p.cx))
				p.confirm.Ask(locales.DeleteTitle(p.cx, old.name()), locales.OffServerText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) (err error) {
					saved, err = save(ctx, changed, func(list []Origin, at int) []Origin { return slices.Delete(list, at, at+1) })
					return err
				}, func() {
					kit.Notify(p.cx, locales.Deleted(p.cx))
					p.savedPool(saved)
				})
			}}
		}
		return form
	})
}

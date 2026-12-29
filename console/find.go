package console

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// findShortcut opens the finder.
const findShortcut = "mod+k"

// finder is the dialog that opens anything of an account by its name: a service, a website, a page of one, and what the services have. It asks a service for its list once for each account, the first time it opens there, and not at all when the service's own view has read the list already.
type finder struct {
	view     View
	cx       *core.Scope
	account  func() session.Account
	accounts func() []session.Account
	// lead goes to a place of an account.
	lead  func(account string, place Place)
	open  *core.Signal[bool]
	query *core.Signal[string]
	lists *core.Signal[map[listed]list]
	marks *marker
}

// listed is whose list one is.
type listed struct{ account, service string }

// list is what a service has, or why that is not known.
type list struct {
	items   []kit.Item
	loading bool
	err     error
}

func newFinder(cx *core.Scope, v View, accounts func() []session.Account, account func() session.Account, lead func(string, Place), marks *marker) *finder {
	f := &finder{view: v, cx: cx, account: account, accounts: accounts, lead: lead, open: core.NewSignal(cx, false), query: core.NewSignal(cx, ""), lists: core.NewSignalFunc(cx, map[listed]list{}, nil), marks: marks}
	cx.OnKeyWith(findShortcut, core.KeyOptions{When: core.KeyAlways, YieldsToMenu: true, Title: func() string { return locales.Find(cx) }}, f.show)
	cx.Effect(func() {
		if f.open.Get() {
			f.load(f.account().ID, func(l list, known bool) bool { return !known })
		}
	})
	return f
}

func (f *finder) show() {
	f.query.Set("")
	f.open.Set(true)
}

// hear keeps what the view of service read of account.
func (f *finder) hear(account, service string, items []kit.Item) {
	f.put(listed{account, service}, list{items: items})
}

func (f *finder) put(of listed, l list) {
	lists := map[listed]list{}
	for k, v := range f.lists.GetUntracked() {
		lists[k] = v
	}
	lists[of] = l
	f.lists.Set(lists)
}

// load asks for the lists of account that wanted holds for.
func (f *finder) load(account string, wanted func(l list, known bool) bool) {
	var ctx context.Context
	f.cx.Run(func() { ctx = f.cx.Context() })
	cur := f.lists.GetUntracked()
	var toLoad []Service
	for _, s := range core.Untracked(f.cx, f.view.ServicesFunc) {
		of := listed{account, s.ID}
		l, known := cur[of]
		if s.items == nil || !wanted(l, known) {
			continue
		}
		toLoad = append(toLoad, s)
	}
	if len(toLoad) == 0 {
		return
	}
	lists := make(map[listed]list, len(cur)+len(toLoad))
	for k, v := range cur {
		lists[k] = v
	}
	for _, s := range toLoad {
		lists[listed{account, s.ID}] = list{loading: true}
	}
	f.lists.Set(lists)
	for _, s := range toLoad {
		of := listed{account, s.ID}
		go func() {
			items, err := s.items(ctx, f.view.Session, account)
			f.cx.Post(func() {
				// The view may have told meanwhile.
				if f.lists.GetUntracked()[of].loading {
					f.put(of, list{items: items, err: err})
				}
			})
		}()
	}
}

// id is what the dialog has a place by.
func (p Place) id() string { return p.Service + "\n" + p.Item + "\n" + p.Page }

func placeOf(id string) Place {
	parts := strings.SplitN(id, "\n", 3)
	return Place{Service: parts[0], Item: parts[1], Page: parts[2]}
}

// most is how many of a kind the dialog shows for a query: whoever does not find it among those types more.
const most = 40

// found is what the dialog offers for what is typed: the services alone while that is nothing.
func (f *finder) found() []base.CommandItem {
	query := strings.TrimSpace(f.query.Get())
	if account, place, ok := ParseDashboardURL(query); ok {
		return f.address(account, place)
	}
	allServices := f.view.ServicesFunc()
	services := make([]base.CommandItem, 0, len(allServices))
	var marks []base.CommandItem
	// A website has so many pages that they would keep what the other services have out of sight.
	var rest, last [][]base.CommandItem
	account := f.account().ID
	servicesGroup := locales.Services(f.cx)
	var allLists map[listed]list
	var websitePagesGroup string
	var unloadedMarks []Mark
	var marksLoaded bool
	var terms []string
	var termASCII []bool
	if query != "" {
		allLists = f.lists.Get()
		websitePagesGroup = locales.WebsitePages(f.cx)
		terms = strings.Fields(strings.ToLower(query))
		termASCII = make([]bool, len(terms))
		for i, t := range terms {
			termASCII[i] = isASCII(t)
		}
	}
	for i, s := range allServices {
		name := s.Title(f.cx)
		var icon *core.SVG
		if s.Icon != nil {
			icon = s.Icon()
		}
		services = append(services, base.CommandItem{ID: Place{Service: s.ID}.id(), Label: name, Icon: icon, Group: servicesGroup, Shortcut: ServiceShortcut(i)})
		if query == "" {
			continue
		}
		listedItems := allLists[listed{account, s.ID}].items
		if listedItems == nil {
			// Its list may not be read before its view is, but what the user had open there can be found.
			if !marksLoaded {
				all := f.marks.marks()
				unloadedMarks = slices.Concat(all.Pinned, all.others())
				marksLoaded = true
			}
			if len(unloadedMarks) > 0 {
				for _, m := range known([]Service{s}, unloadedMarks) {
					marks = append(marks, base.CommandItem{ID: m.id(), Label: title(f.cx, s, m.Mark), Icon: icon, Group: name, Keywords: []string{m.Item, name}})
				}
			}
			continue
		}
		if len(listedItems) == 0 {
			continue
		}
		// Score and keep at most `most` matching items per service before constructing CommandItem structs.
		nameHas := make([]bool, len(terms))
		for ti, t := range terms {
			nameHas[ti] = containsLower(name, t, termASCII[ti])
		}
		maxItemScore := 3 * len(terms)
		itemBuckets := make([][]int, maxItemScore+1)
		// cutoff is the worst score that can still enter the top `most` results.
		cutoff := maxItemScore
		for idx, item := range listedItems {
			score := 0
			matched := true
			for ti, t := range terms {
				ascii := termASCII[ti]
				switch {
				case equalLower(item.Name, t, ascii):
				case hasPrefixLower(item.Name, t, ascii):
					score++
				case containsLower(item.Name, t, ascii):
					score += 2
				case nameHas[ti] || containsLower(item.ID, t, ascii):
					score += 3
				default:
					matched = false
				}
				if !matched || score > cutoff {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
			if len(itemBuckets[score]) < most {
				itemBuckets[score] = append(itemBuckets[score], idx)
				if score <= cutoff {
					total := 0
					for sc := 0; sc <= cutoff; sc++ {
						total += len(itemBuckets[sc])
						if total >= most {
							cutoff = sc - 1
							break
						}
					}
				}
			}
			if cutoff < 0 {
				break
			}
		}
		var items []base.CommandItem
		for sc := 0; sc <= maxItemScore && len(items) < most; sc++ {
			for _, idx := range itemBuckets[sc] {
				if len(items) >= most {
					break
				}
				item := listedItems[idx]
				items = append(items, base.CommandItem{ID: Place{Service: s.ID, Item: item.ID}.id(), Label: item.Name, Icon: icon, Group: name, Keywords: []string{item.ID, name}})
			}
		}
		if len(items) > 0 {
			rest = append(rest, items)
		}
		if len(s.pages) > 0 {
			type pageMeta struct {
				id           string
				title        string
				icon         func() *core.SVG
				missingTerms []int
			}
			meta := make([]pageMeta, len(s.pages))
			inAnyPage := make([]bool, len(terms))
			for ti, t := range terms {
				if t == "·" {
					inAnyPage[ti] = true
				}
			}
			for k, p := range s.pages {
				pt := p.Title(f.cx)
				meta[k] = pageMeta{id: p.ID, title: pt, icon: p.Icon}
				for ti, t := range terms {
					if t == "·" || containsLower(pt, t, termASCII[ti]) {
						inAnyPage[ti] = true
					} else {
						meta[k].missingTerms = append(meta[k].missingTerms, ti)
					}
				}
			}
			var mustInItem []int
			for ti, ok := range inAnyPage {
				if !ok {
					mustInItem = append(mustInItem, ti)
				}
			}
			// Page labels always contain " · ", so no whitespace-free term can equal the whole label; scores are in [len(terms), 2*len(terms)].
			minPageScore := len(terms)
			maxPageScore := 2 * len(terms)
			type pageMatch struct {
				itemIdx int
				pageIdx int
			}
			pageBuckets := make([][]pageMatch, maxPageScore+1)
			pageCutoff := maxPageScore
			for idx, item := range listedItems {
				ok := true
				for _, ti := range mustInItem {
					if !containsLower(item.Name, terms[ti], termASCII[ti]) {
						ok = false
						break
					}
				}
				if !ok {
					continue
				}
				// Every page of this item shares the same prefix match count against item.Name.
				score := maxPageScore
				for ti, t := range terms {
					if hasPrefixLower(item.Name, t, termASCII[ti]) {
						score--
					}
				}
				if score > pageCutoff {
					continue
				}
				for k := range meta {
					pm := &meta[k]
					pageOK := true
					for _, ti := range pm.missingTerms {
						if !containsLower(item.Name, terms[ti], termASCII[ti]) {
							pageOK = false
							break
						}
					}
					if !pageOK {
						continue
					}
					if len(pageBuckets[score]) < most {
						pageBuckets[score] = append(pageBuckets[score], pageMatch{idx, k})
						total := 0
						for sc := minPageScore; sc <= pageCutoff; sc++ {
							total += len(pageBuckets[sc])
							if total >= most {
								pageCutoff = sc - 1
								break
							}
						}
					}
					if score > pageCutoff {
						break
					}
				}
				if pageCutoff < minPageScore {
					break
				}
			}
			var pages []base.CommandItem
			for sc := minPageScore; sc <= maxPageScore && len(pages) < most; sc++ {
				for _, pm := range pageBuckets[sc] {
					if len(pages) >= most {
						break
					}
					item := listedItems[pm.itemIdx]
					p := &meta[pm.pageIdx]
					var pIcon *core.SVG
					if p.icon != nil {
						pIcon = p.icon()
					}
					pages = append(pages, base.CommandItem{ID: s.ID + "\n" + item.ID + "\n" + p.id, Label: item.Name + " · " + p.title, Icon: pIcon, Group: websitePagesGroup})
				}
			}
			if len(pages) > 0 {
				last = append(last, pages)
			}
		}
	}
	if query == "" {
		all := f.marks.marks()
		pinned, lately := known(allServices, all.Pinned), known(allServices, all.others())
		called := titles(f.cx, slices.Concat(pinned, lately))
		marks = make([]base.CommandItem, 0, len(pinned)+len(lately))
		for _, m := range pinned {
			marks = append(marks, mark(m, called(m), locales.Pinned(f.cx)))
		}
		for _, m := range lately {
			marks = append(marks, mark(m, called(m), locales.Recent(f.cx)))
		}
		return append(marks, services...)
	}
	all := base.FilterCommands(services, query)
	for _, part := range rest {
		all = append(all, part...)
	}
	if len(marks) > 0 {
		part := base.FilterCommands(marks, query)
		all = append(all, part[:min(len(part), most)]...)
	}
	for _, part := range last {
		all = append(all, part...)
	}
	return all
}

func mark(m marked, name, group string) base.CommandItem {
	item := base.CommandItem{ID: m.id(), Label: name, Group: group}
	if m.service.Icon != nil {
		item.Icon = m.service.Icon()
	}
	return item
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// equalLower reports whether strings.ToLower(s) == lowerSub without allocating for ASCII inputs.
func equalLower(s, lowerSub string, subASCII bool) bool {
	if subASCII {
		if len(s) == len(lowerSub) && matchFoldTailASCII(s, lowerSub) {
			return true
		}
		if isASCII(s) {
			return false
		}
	}
	return strings.ToLower(s) == lowerSub
}

// hasPrefixLower reports whether strings.HasPrefix(strings.ToLower(s), lowerSub) without allocating for ASCII inputs.
func hasPrefixLower(s, lowerSub string, subASCII bool) bool {
	if subASCII {
		if len(s) >= len(lowerSub) && matchFoldTailASCII(s[:len(lowerSub)], lowerSub) {
			return true
		}
		if isASCII(s) {
			return false
		}
	}
	return strings.HasPrefix(strings.ToLower(s), lowerSub)
}

// containsLower reports whether strings.ToLower(s) contains already-lowercased sub without allocating for ASCII inputs.
func containsLower(s, lowerSub string, subASCII bool) bool {
	n := len(lowerSub)
	if n == 0 {
		return true
	}
	if subASCII {
		if n <= len(s) && containsFoldASCII(s, lowerSub) {
			return true
		}
		if isASCII(s) {
			return false
		}
	}
	return strings.Contains(strings.ToLower(s), lowerSub)
}

func containsFoldASCII(s, lowerSub string) bool {
	n := len(lowerSub)
	limit := len(s) - n
	anchorPos := -1
	for i := n - 1; i >= 0; i-- {
		if lowerSub[i] < 'a' || lowerSub[i] > 'z' {
			anchorPos = i
			break
		}
	}
	if anchorPos >= 0 {
		c := lowerSub[anchorPos]
		if n == 1 {
			return strings.IndexByte(s, c) >= 0
		}
		for i := 0; i <= limit; {
			off := strings.IndexByte(s[i+anchorPos:limit+anchorPos+1], c)
			if off < 0 {
				return false
			}
			i += off
			if matchFoldTailASCII(s[i:i+n], lowerSub) {
				return true
			}
			i++
		}
		return false
	}
	c0 := lowerSub[0]
	for i := 0; i <= limit; i++ {
		if (s[i] | 0x20) != c0 {
			continue
		}
		if matchFoldTailASCII(s[i+1:i+n], lowerSub[1:]) {
			return true
		}
	}
	return false
}

func matchFoldTailASCII(s, lowerSub string) bool {
	for i := 0; i < len(lowerSub); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != lowerSub[i] {
			return false
		}
	}
	return true
}

// address is what the dialog offers for a pasted address of Cloudflare's dashboard.
func (f *finder) address(account string, place Place) []base.CommandItem {
	item := base.CommandItem{ID: "address", Icon: lucide.Link(), Disabled: true}
	for _, s := range f.view.ServicesFunc() {
		if s.ID != place.Service {
			continue
		}
		name := s.Title(f.cx)
		if place.Item != "" {
			name = place.Item
		}
		// A row is read out by its label alone.
		item.Label, item.Disabled = locales.OpenAddress(f.cx, name), false
	}
	if item.Disabled {
		return nil
	}
	if account != "" {
		item.Disabled = true
		for _, a := range f.accounts() {
			item.Disabled = item.Disabled && a.ID != account
		}
		if item.Disabled {
			item.Label = locales.OtherAccount(f.cx)
		}
	}
	return []base.CommandItem{item}
}

func (f *finder) choose(id string) {
	f.open.Set(false)
	account, place := f.account().ID, Place{}
	if id == "address" {
		of, to, ok := ParseDashboardURL(f.query.GetUntracked())
		if !ok {
			return
		}
		if place = to; of != "" {
			account = of
		}
	} else {
		place = placeOf(id)
	}
	f.lead(account, place)
}

// Render implements core.Node.
func (f *finder) Render(cx *core.Scope) core.Node {
	kit.Covers(cx, f.open.Get)
	return ui.CommandDialog{Open: f.open.Get, OnOpenChange: func(open bool, _ base.Reason) { f.open.Set(open) }, TestID: "finder",
		Command: ui.Command{Items: f.found, NoFilter: true, OnQueryChange: f.query.Set, Label: locales.Find(cx), Placeholder: locales.FindPlaceholder(cx), SearchLabel: locales.Find(cx), Footer: core.Func(f.footer), TestID: "finder-command",
			OnSelect: func(id string) { core.Untracked(cx, func() bool { f.choose(id); return true }) }}}
}

// denied reports whether Cloudflare refused the list, which asking again does not change.
func (l list) denied() bool {
	kind := session.KindOf(l.err)
	return l.err != nil && (kind == session.KindForbidden || kind == session.KindSignedOut)
}

func (l list) failed() bool { return l.err != nil && !l.denied() }

// footer says which lists are still on their way, which Cloudflare refused, and which could not be read.
func (f *finder) footer(cx *core.Scope) core.Node {
	names := func(which func(list) bool) string {
		var names []string
		for _, s := range f.view.ServicesFunc() {
			if which(f.lists.Get()[listed{f.account().ID, s.ID}]) {
				names = append(names, s.Title(cx))
			}
		}
		return i18n.FormatList(cx.Env().Language(), names, i18n.Conjunction, i18n.ShortWidth)
	}
	loading := func() string { return names(func(l list) bool { return l.loading }) }
	denied, failed := func() string { return names(list.denied) }, func() string { return names(list.failed) }
	line := func(text func() string, id string, children ...core.Node) core.Node {
		return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, Padding: core.Symmetric(8, 18), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink},
			append([]core.Node{core.Text{ContentFunc: text, TestID: id, MaxLines: 2, LiveRegion: core.LiveRegionPolite, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}}, children...)...)
	}
	return core.VStack(core.Style{FlexShrink: core.NoShrink},
		core.Show{When: func() bool { return loading() != "" }, Then: func(cx *core.Scope) core.Node {
			return line(func() string { return locales.FindLoading(cx, loading()) }, "finder-loading")
		}},
		core.Show{When: func() bool { return denied() != "" }, Then: func(cx *core.Scope) core.Node {
			return line(func() string { return locales.FindRefused(cx, denied()) }, "finder-refused")
		}},
		core.Show{When: func() bool { return failed() != "" }, Then: func(cx *core.Scope) core.Node {
			return line(func() string { return locales.FindFailed(cx, failed()) }, "finder-failed", ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonGhost, TestID: "finder-retry", OnPress: func() {
				f.load(core.Untracked(cx, f.account).ID, func(l list, _ bool) bool { return l.failed() })
			}})
		}})
}

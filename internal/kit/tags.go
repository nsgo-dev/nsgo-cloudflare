package kit

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// Tags are what a ui.TagInput of a form holds, along with the text typed there and not entered yet: a form that saved without it would leave out what it shows, such as the addresses a token is limited to.
type Tags struct {
	entered *core.Signal[[]string]
	typed   *core.Signal[string]
	clean   func(tags, before []string) []string
}

// NewTags holds list. clean makes of the tags, typed or pasted, what the form keeps; before are those it had.
func NewTags(cx *core.Scope, list []string, clean func(tags, before []string) []string) *Tags {
	return &Tags{entered: core.NewSignalFunc(cx, list, nil), typed: core.NewSignal(cx, ""), clean: clean}
}

// Set replaces everything, as when a dialog opens for something else.
func (t *Tags) Set(list []string) {
	t.entered.Set(list)
	t.typed.Set("")
}

// Get are the tags with the one being typed, which are what to save.
func (t *Tags) Get() []string {
	list, typed := t.entered.Get(), t.typed.Get()
	if typed == "" {
		return list
	}
	return t.clean(append(slices.Clone(list), typed), list)
}

// Entered are the tags without the one being typed, which nobody should be told is wrong yet.
func (t *Tags) Entered() []string { return t.entered.Get() }

// Input is in, holding the tags. Its Placeholder, an example or what no tags mean, goes once there are some.
func (t *Tags) Input(in ui.TagInput) ui.TagInput {
	if example := in.Placeholder; example != "" {
		in.Placeholder, in.PlaceholderFunc = "", func() string {
			if len(t.entered.Get()) > 0 {
				return ""
			}
			return example
		}
	}
	in.Tags, in.OnDraftChange = t.entered.Get, t.typed.Set
	in.OnChange = func(tags []string) { t.entered.Set(t.clean(tags, t.entered.GetUntracked())) }
	return in
}

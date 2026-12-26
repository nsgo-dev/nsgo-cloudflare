package aigateway

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// keyring is the provider keys of a gateway, and the dialog that adds or replaces one.
type keyring struct {
	cx     *core.Scope
	client *Client
	// id is the gateway's, and protected whether its requests need a token.
	id        string
	protected func() bool
	keys      *core.Resource[[]Key]
	confirm   *kit.Confirm
	open      *core.Signal[bool]
	// old is the key the dialog replaces, zero when it adds one.
	old *core.Signal[Key]
	// value is the key as typed, which goes with the dialog.
	provider, alias, value *core.Signal[string]
}

// newKeyring loads once wanted is set.
func newKeyring(cx *core.Scope, client *Client, id string, protected func() bool, confirm *kit.Confirm, wanted func() bool) *keyring {
	k := &keyring{cx: cx, client: client, id: id, protected: protected, confirm: confirm, open: core.NewSignal(cx, false), old: core.NewSignal(cx, Key{}), provider: core.NewSignal(cx, ""), alias: core.NewSignal(cx, ""), value: core.NewSignal(cx, "")}
	k.keys = core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, wanted() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Key, error) {
		return client.Keys(ctx, id)
	})
	cx.Effect(func() {
		if !k.open.Get() {
			k.value.Set("")
		}
	})
	return k
}

func (k *keyring) add() {
	k.old.Set(Key{})
	k.provider.Set("")
	k.alias.Set(DefaultAlias)
	k.open.Set(true)
}

func (k *keyring) replace(old Key) {
	k.old.Set(old)
	k.open.Set(true)
}

// keyName tells a key from the others.
func keyName(cx *core.Scope, k Key) string {
	return locales.KeyName(cx, ProviderName(k.Provider), k.Alias)
}

func (k *keyring) remove(old Key) {
	text := locales.DeleteKeyText(k.cx)
	if old.Role != "" {
		text = locales.DeleteRoleText(k.cx)
	}
	k.confirm.Ask(locales.DeleteKeyOf(k.cx, keyName(k.cx, old)), text, kit.DeleteLabel(k.cx), func(ctx context.Context) error { return k.client.DeleteKey(ctx, k.id, old.ID) }, func() {
		kit.Notify(k.cx, locales.KeyDeleted(k.cx))
		k.keys.Refetch()
	})
}

func (k *keyring) view(cx *core.Scope) core.Node {
	return kit.Async[[]Key]{Resource: k.keys, IsEmpty: func(l []Key) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.KeyRound, Title: locales.NoKeys(cx), TestID: "no-keys"}, Then: func(cx *core.Scope, get func() []Key) core.Node {
		// A key keeps its row when the list loads again, and with it the menu that may be open there.
		same := func(one Key) Key { return Key{ID: one.ID, Provider: one.Provider, Alias: one.Alias, Role: one.Role} }
		return kit.Scroll(ui.FormSection{Children: []core.Node{core.Each(get, same, func(cx *core.Scope, item func() Key, _ func() int) core.Node { return k.row(cx, item) })}, TestID: "keys"})
	}}
}

func (k *keyring) row(cx *core.Scope, item func() Key) core.Node {
	one := core.Untracked(cx, item)
	detail := func() string {
		now := item()
		parts := []string{now.Alias, now.Preview, now.Role}
		if !now.LastUsed.IsZero() {
			parts = append(parts, locales.LastUsed(cx, kit.Date(cx, now.LastUsed, "yMMMd")))
		}
		return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
	}
	open, label := core.NewSignal(cx, false), locales.MoreFor(cx, keyName(cx, one))
	items := []core.Node{ui.MenuItem{Text: locales.DeleteKey(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-key", OnSelect: func() { k.remove(one) }}}
	if one.Role == "" && OneKey(one.Provider) {
		items = append([]core.Node{ui.MenuItem{Text: locales.ReplaceKey(cx), Icon: lucide.RotateCw, TestID: "replace-key", OnSelect: func() { k.replace(one) }}}, items...)
	}
	return ui.FormRow{Title: ProviderName(one.Provider), DetailFunc: detail, TestID: "key-" + one.Provider + "-" + one.Alias,
		Control: ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: label, TestID: "key-menu-" + one.Provider + "-" + one.Alias,
			Trigger: ui.Button{Icon: lucide.Ellipsis, Label: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd, Children: items}}
}

func (k *keyring) valid() bool {
	value := strings.TrimSpace(k.value.Get())
	return value != "" && len(value) <= secretsstore.MaxValue && (k.old.Get().ID != "" || k.provider.Get() != "" && ValidAlias(k.alias.Get()))
}

// form is the dialog.
func (k *keyring) form() core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := k.old.Get()
		title, action, done := locales.AddProviderKey(cx), locales.AddKey(cx), locales.KeyAdded(cx)
		value := kit.TextField(locales.Key(cx), k.value, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, AutoFocus: old.ID != "", TestID: "key-value"})
		fields := []core.Node{value}
		if old.ID != "" {
			title, action, done = locales.ReplaceKeyOf(cx, keyName(cx, old)), locales.Replace(cx), locales.KeyReplaced(cx)
		} else {
			var options []ui.Option[string]
			for _, p := range sortedProviders(nil, nil) {
				if OneKey(p.Slug) {
					options = append(options, ui.Option[string]{Value: p.Slug, Label: p.Name})
				}
			}
			invalid := func() bool { a := k.alias.Get(); return a != "" && !ValidAlias(a) }
			alias := kit.TextField(locales.Alias(cx), k.alias, ui.Input{Invalid: invalid, TestID: "key-alias"})
			alias.Rule = locales.AliasRule(cx)
			muted := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
			fields = []core.Node{
				kit.Field{Label: locales.Provider(cx), Control: ui.Select[string]{Label: locales.Provider(cx), Placeholder: locales.ChooseProvider(cx), Value: k.provider.Get, OnChange: k.provider.Set, Options: options, Searchable: true, SearchPlaceholder: locales.Provider(cx), Style: full, TestID: "key-provider"}},
				core.VStack(core.Style{Gap: 6}, alias, core.Text{Content: locales.AliasNote(cx, AliasHeader, DefaultAlias), Style: muted}),
				value,
				core.Show{When: func() bool { return !k.protected() }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.OpenWithKey(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "key-open"}
				}},
			}
		}
		return kit.Form{Open: k.open, Title: title, Action: action, TestID: "key-form", Fields: fields, Valid: k.valid, Submit: func() func(ctx context.Context) error { return k.submit(old) }, Reload: k.keys.Refetch, Done: func() {
			kit.Notify(k.cx, done)
			k.keys.Refetch()
		}}
	})
}

func (k *keyring) submit(old Key) func(ctx context.Context) error {
	value := strings.TrimSpace(k.value.GetUntracked())
	if old.ID != "" {
		return func(ctx context.Context) error { return k.client.ReplaceKey(ctx, k.id, old.ID, value) }
	}
	provider, alias := k.provider.GetUntracked(), k.alias.GetUntracked()
	none, locked := errors.New(locales.NoStore(k.cx)), errors.New(locales.KeyLocked(k.cx))
	// The secret's name is known only once there is one.
	const at = "\x00"
	taken, left := locales.SecretTaken(k.cx, at), locales.SecretLeft(k.cx, at)
	return func(ctx context.Context) error {
		_, err := k.client.AddKey(ctx, k.id, provider, alias, value)
		secret, stays := errors.AsType[*SecretError](err)
		switch {
		case errors.Is(err, ErrNoStore):
			return none
		case stays && secretsstore.NameTaken(err):
			return errors.New(strings.ReplaceAll(taken, at, secret.Name))
		case stays:
			return errors.New(kit.Sentences(session.Message(secret.Err), strings.ReplaceAll(left, at, secret.Name)))
		case forbidden(err):
			return locked
		}
		return err
	}
}

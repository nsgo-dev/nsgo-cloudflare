package live

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/services/account"
	"github.com/nsgo-dev/nsgo-cloudflare/services/audit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/members"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() {
	reads["tokens"], reads["audit"], reads["members"], reads["account"] = readTokens, readAudit, readMembers, readAccount
}

func readTokens(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := tokens.NewClient(s)
	report[string](t, "own token", nil)(c.Own(ctx, account))
	for name, owner := range map[string]tokens.Owner{"user": tokens.User, "account": {AccountID: account}} {
		for _, k := range first(report(t, name+" tokens", many[tokens.Token])(c.List(ctx, owner))) {
			report[tokens.Token](t, name+" token", nil)(c.Get(ctx, owner, k.ID))
		}
		report(t, name+" permissions", many[tokens.Group])(c.Groups(ctx, owner))
	}
	report(t, "places", many[tokens.Place])(c.Zones(ctx, account))
}

func readAudit(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := audit.NewClient(s)
	now := time.Now()
	f := audit.Filter{Since: now.AddDate(0, 0, -30), Before: now}
	page := report(t, "entries", func(p audit.Page) int { return len(p.Entries) })(c.List(ctx, account, f, audit.Cursor{}))
	if page.Legacy {
		t.Log("the older audit log answers")
	}
	if !page.Legacy {
		report(t, "products", many[audit.Product])(c.Products(ctx, account))
		f := f
		f.Result = audit.Failed
		failed := report(t, "failed entries", func(p audit.Page) int { return len(p.Entries) })(c.List(ctx, account, f, audit.Cursor{}))
		for _, e := range failed.Entries {
			if !e.Failed {
				t.Error("an entry that did not fail is among the failed ones")
				break
			}
		}
	}
	for _, e := range first(page.Entries) {
		before, err := c.Before(ctx, account, e)
		if errors.Is(err, audit.ErrNoBefore) {
			continue
		}
		report[audit.Entry](t, "entry before", nil)(before, err)
	}
	if page.More {
		more := report(t, "more entries", func(p audit.Page) int { return len(p.Entries) })(c.List(ctx, account, f, page.Next))
		if len(more.Entries) > 0 && more.Entries[0].ID == page.Entries[0].ID {
			t.Error("the second page of entries is the first again")
		}
	}
}

func readMembers(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := members.NewClient(s)
	report[string](t, "me", nil)(c.Me(ctx))
	for _, m := range first(report(t, "members", many[members.Member])(c.List(ctx, account))) {
		report[members.Member](t, "member", nil)(c.Get(ctx, account, m.ID))
	}
	report(t, "roles", many[members.Role])(c.Roles(ctx, account))
}

func readAccount(t *testing.T, ctx context.Context, s *session.Session, id string) {
	c := account.NewClient(s)
	report[account.Account](t, "account", nil)(c.Account(ctx, id))
	report[account.Profile](t, "profile", nil)(c.Profile(ctx))
	in, _, err := c.Memberships(ctx)
	report(t, "memberships", many[account.Membership])(in, err)
}

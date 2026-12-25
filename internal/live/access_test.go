package live

import (
	"context"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["access"] = readAccess }

func readAccess(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := access.NewClient(s)
	for _, a := range first(report(t, "applications", many[access.App])(c.Apps(ctx, account))) {
		report[access.App](t, "application", nil)(c.App(ctx, account, a.ID))
	}
	for _, p := range first(report(t, "policies", many[access.Policy])(c.Policies(ctx, account))) {
		report[access.Policy](t, "policy", nil)(c.Policy(ctx, account, p.ID))
	}
	for _, g := range first(report(t, "groups", many[access.Group])(c.Groups(ctx, account))) {
		report[access.Group](t, "group", nil)(c.Group(ctx, account, g.ID))
	}
	report(t, "service tokens", many[access.ServiceToken])(c.Tokens(ctx, account))
	report(t, "login methods", many[access.LoginMethod])(c.LoginMethods(ctx, account))
	report(t, "logins", many[access.Login])(c.Logins(ctx, account, access.LoginQuery{}))
}

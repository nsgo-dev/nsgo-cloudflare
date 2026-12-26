package live

import (
	"context"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["registrar"] = readRegistrar }

func readRegistrar(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := registrar.NewClient(s)
	for _, d := range first(report(t, "registered domains", many[registrar.Domain])(c.List(ctx, account))) {
		report[registrar.Domain](t, "registered domain", nil)(c.Get(ctx, account, d.Name))
		report(t, "domain contacts", many[registrar.Contact])(c.Contacts(ctx, account, d.Name))
	}
	report(t, "domain search", many[registrar.Offer])(c.Search(ctx, account, "example"))
}

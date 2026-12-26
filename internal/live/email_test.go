package live

import (
	"context"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/services/email"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["email"] = readEmail }

func readEmail(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := email.NewClient(s)
	report(t, "addresses", many[email.Address])(c.Addresses(ctx, account))
	report(t, "email Workers", many[email.Script])(c.Scripts(ctx, account))
	list, err := zones.NewClient(s).List(ctx, account)
	for _, z := range first(report(t, "zones", many[zones.Zone])(list, err)) {
		report[email.Settings](t, "email settings", nil)(c.Settings(ctx, z.ID))
		report[email.Rules](t, "email rules", nil)(c.Rules(ctx, z.ID))
		report[email.DNS](t, "email DNS", nil)(c.DNS(ctx, z.ID, z.Name))
		report[email.Volume](t, "email volume", nil)(c.Volume(ctx, z.ID, email.Last7Days))
		report(t, "email messages", many[email.Message])(c.Messages(ctx, z.ID, email.MessageQuery{Since: time.Now().AddDate(0, 0, -7), Until: time.Now()}))
	}
}

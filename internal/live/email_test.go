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
	report[email.SuppressionPage](t, "suppressed addresses", nil)(c.Suppressions(ctx, account, "", ""))
	list, err := zones.NewClient(s).List(ctx, account)
	for _, z := range first(report(t, "zones", many[zones.Zone])(list, err)) {
		report[email.Settings](t, "email settings", nil)(c.Settings(ctx, z.ID))
		report[email.Rules](t, "email rules", nil)(c.Rules(ctx, z.ID))
		report[email.DNS](t, "email DNS", nil)(c.DNS(ctx, z.ID, z.Name))
		for _, d := range first(report(t, "sending domains", many[email.SendingDomain])(c.SendingDomains(ctx, z.ID))) {
			report[email.DNS](t, "sending records", nil)(c.SendingRecords(ctx, z.ID, z.Name, d.ID))
		}
		for _, r := range first(report(t, "email authentication", func(a email.Authentication) int { return len(a.SPF) + len(a.DMARC) })(c.Authentication(ctx, z.ID, z.Name)).SPF) {
			report[email.SPFCheck](t, "SPF check", nil)(c.CheckSPF(ctx, z.ID, r.ID))
		}
		report[email.DMARCReports](t, "DMARC reports", nil)(c.DMARCReports(ctx, z.ID))
		report[email.Volume](t, "email volume", nil)(c.Volume(ctx, z.ID, email.Last7Days))
		report(t, "email messages", many[email.Message])(c.Messages(ctx, z.ID, email.MessageQuery{Since: time.Now().AddDate(0, 0, -7), Until: time.Now()}))
	}
}

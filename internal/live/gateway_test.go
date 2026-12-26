package live

import (
	"context"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["gateway"] = readGateway }

func readGateway(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := gateway.NewClient(s)
	policies := report(t, "policies", many[gateway.Policy])(c.Policies(ctx, account))
	for _, p := range first(policies) {
		report[gateway.Policy](t, "policy", nil)(c.Policy(ctx, account, p.ID))
	}
	conditions := 0
	for _, p := range policies {
		if _, ok := gateway.ParseMatch(p.Traffic); ok {
			conditions++
		}
	}
	t.Logf("%-26s %d", "policies as conditions", conditions)
	for _, l := range first(report(t, "locations", many[gateway.Location])(c.Locations(ctx, account))) {
		report[gateway.Location](t, "location", nil)(c.Location(ctx, account, l.ID))
	}
	for _, l := range first(report(t, "lists", many[gateway.List])(c.Lists(ctx, account))) {
		report(t, "entries", many[gateway.Item])(c.Items(ctx, account, l.ID))
	}
	report(t, "categories", many[gateway.Category])(c.Categories(ctx, account))
	report(t, "applications", func(a gateway.Apps) int { return len(a.Apps) })(c.Apps(ctx, account))
	report(t, "queries", func(q gateway.Queries) int { return int(q.All.Total) })(c.Queries(ctx, account, gateway.Last7Days))
	report(t, "domains", many[gateway.Asked])(c.TopDomains(ctx, account, gateway.Last7Days, gateway.AnyOutcome))
	report(t, "deciding policies", many[gateway.Applied])(c.TopPolicies(ctx, account, gateway.Last7Days, gateway.NotBlocked))
}

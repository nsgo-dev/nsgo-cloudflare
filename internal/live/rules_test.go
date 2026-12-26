package live

import (
	"context"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/rules"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["rules"] = readRules }

func readRules(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := rules.NewClient(s)
	list, err := zones.NewClient(s).List(ctx, account)
	for _, z := range first(report(t, "zones", many[zones.Zone])(list, err)) {
		for _, p := range rules.Phases {
			report(t, string(p), func(s rules.Ruleset) int { return len(s.Rules) })(c.Rules(ctx, z.ID, p))
		}
		report(t, "error pages", many[rules.ErrorPage])(c.ErrorPages(ctx, z.ID))
		report(t, "managed transforms", many[rules.ManagedTransform])(c.ManagedTransforms(ctx, z.ID))
		report[rules.Normalization](t, "normalization", nil)(c.Normalization(ctx, z.ID))
		report(t, "page rules", many[rules.PageRule])(c.PageRules(ctx, z.ID))
		for _, one := range first(report(t, "snippets", many[rules.Snippet])(c.Snippets(ctx, z.ID))) {
			report[rules.SnippetCode](t, "snippet", nil)(c.SnippetCode(ctx, z.ID, one.Name))
		}
	}
}

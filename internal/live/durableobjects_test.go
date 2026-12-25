package live

import (
	"context"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["durableobjects"] = readObjects }

func readObjects(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := durableobjects.NewClient(s)
	list, err := c.Namespaces(ctx, account)
	report(t, "namespaces", many[durableobjects.Namespace])(list, err)
	if err == nil && len(list) == 0 {
		// Analytics answer for a namespace that is not there, which still checks the queries' fields.
		none := durableobjects.Namespace{ID: strings.Repeat("0", 32), SQLite: true}
		for _, sqlite := range []bool{true, false} {
			none.SQLite = sqlite
			report[durableobjects.Storage](t, "storage of none", nil)(c.Storage(ctx, account, none, durableobjects.Last30Days))
		}
		report[durableobjects.Traffic](t, "traffic of none", nil)(c.Traffic(ctx, account, none.ID, durableobjects.Target{}, durableobjects.Last24Hours))
		report[durableobjects.Traffic](t, "traffic of none", nil)(c.Traffic(ctx, account, none.ID, durableobjects.Target{ID: strings.Repeat("0", 64)}, durableobjects.Last30Days))
		report[durableobjects.Series](t, "duration of none", nil)(c.Duration(ctx, account, none.ID, durableobjects.Target{Name: "x"}, durableobjects.Last24Hours))
		report[durableobjects.Series](t, "duration of none", nil)(c.Duration(ctx, account, none.ID, durableobjects.Target{}, durableobjects.Last30Days))
	}
	for _, n := range first(list) {
		page := report(t, "objects", func(p durableobjects.Page) int { return len(p.Objects) })(c.Objects(ctx, account, n.ID, "", 10))
		if page.Cursor != "" {
			more := report(t, "more objects", func(p durableobjects.Page) int { return len(p.Objects) })(c.Objects(ctx, account, n.ID, page.Cursor, 10))
			if len(more.Objects) > 0 && more.Objects[0].ID == page.Objects[0].ID {
				t.Error("the second page of objects is the first again")
			}
		}
		targets := []durableobjects.Target{{}}
		for _, o := range page.Objects[:min(1, len(page.Objects))] {
			targets = append(targets, durableobjects.Target{ID: o.ID})
		}
		for _, p := range []durableobjects.Period{durableobjects.Last24Hours, durableobjects.Last7Days, durableobjects.Last30Days} {
			for _, target := range targets {
				report[durableobjects.Traffic](t, "traffic", nil)(c.Traffic(ctx, account, n.ID, target, p))
				report[durableobjects.Series](t, "duration", nil)(c.Duration(ctx, account, n.ID, target, p))
			}
			report[durableobjects.Storage](t, "storage", nil)(c.Storage(ctx, account, n, p))
		}
	}
}

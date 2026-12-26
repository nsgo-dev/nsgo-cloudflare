package live

import (
	"context"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/services/notifications"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["notifications"] = readNotifications }

func readNotifications(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := notifications.NewClient(s)
	known := map[string]map[string]bool{}
	for _, a := range report(t, "alert types", many[notifications.AlertType])(c.Types(ctx, account)) {
		known[a.ID] = map[string]bool{}
		for _, f := range a.Filters {
			known[a.ID][f.Key] = true
		}
	}
	for _, p := range report(t, "notifications", many[notifications.Policy])(c.Policies(ctx, account)) {
		for key := range p.Filters {
			if filters, ok := known[p.Type]; ok && !filters[key] {
				t.Logf("a notification of type %s has the filter %s, which the type does not name", p.Type, key)
			}
		}
		if len(p.Others) > 0 {
			t.Logf("a notification is also sent by %v", p.Others)
		}
	}
	report(t, "webhooks", many[notifications.Webhook])(c.Webhooks(ctx, account))
	report(t, "PagerDuty services", many[notifications.Service])(c.PagerDuty(ctx, account))
	report(t, "ways of sending", func(m map[string]bool) int { return len(m) })(c.Eligible(ctx, account))
	now := time.Now()
	list, more, err := c.History(ctx, account, now.AddDate(0, 0, -90), now, 1)
	report(t, "history", many[notifications.Record])(list, err)
	if more {
		next, _, err := c.History(ctx, account, now.AddDate(0, 0, -90), now, 2)
		report(t, "more history", many[notifications.Record])(next, err)
		if len(next) > 0 && next[0].ID == list[0].ID {
			t.Error("the second page of the history is the first again")
		}
	}
	for _, key := range []string{notifications.FilterZones, notifications.FilterTunnels, notifications.FilterTokens, notifications.FilterProjects} {
		report(t, "choices of "+key, many[notifications.Choice])(c.Choices(ctx, account, key))
	}
}

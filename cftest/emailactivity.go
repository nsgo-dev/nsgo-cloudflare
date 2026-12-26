package cftest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// emailActivity answers the queries of the mail that came to the first zone, which rules took. It ends now, as real mail does.
func emailActivity(s *Server, rules []map[string]any) {
	rule := func(i int) string {
		id := rules[i]["id"].(string)
		return id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
	}
	kinds := []struct {
		from, to, subject, status, action, rule, reason string
		spf, dkim, dmarc                                string
		spam                                            int
	}{
		{"lena@studio-north.example", "hello@example.com", "Question about the oak desk", "forwarded", "forward", rule(0), "", "pass", "pass", "pass", 0},
		{"orders@parcel.example", "support@example.com", "Delivery 48213 is on its way", "forwarded", "forward", rule(1), "", "pass", "pass", "pass", 0},
		{"ci@builds.example", "deploys@example.com", "Build 1187 passed", "handled", "worker", rule(3), "", "pass", "pass", "none", 0},
		{"tomas@example.org", "support@example.com", "Re: Refund for order 20931", "forwarded", "forward", rule(1), "", "pass", "none", "none", 0},
		{"digest@deals.example", "news@example.com", "This week's offers", "dropped", "drop", rule(4), "", "pass", "pass", "pass", 1},
		{"ceo@example.com", "hello@example.com", "Urgent transfer", "rejected", "", "", "550 5.7.1 Sender does not pass DMARC, whose policy is reject", "fail", "none", "fail", 1},
		{"billing@supplier.example", "accounts@example.com", "Invoice 2026-118", "rejected", "", "", "550 5.1.1 Address does not exist", "pass", "pass", "pass", 0},
		{"noreply@tickets.example", "support@example.com", "Ticket 5520 was updated", "deliveryFailed", "forward", rule(1), "452 4.2.2 The recipient's mailbox is over its quota", "pass", "pass", "pass", 0},
		{"", "hello@example.com", "Undelivered Mail Returned to Sender", "forwarded", "forward", rule(0), "", "none", "none", "none", 0},
	}
	// share has the usual kinds come more often than the others.
	share := []int{0, 1, 2, 0, 3, 1, 4, 2, 0, 1, 5, 2, 3, 0, 1, 6, 4, 0, 2, 1, 7, 3, 0, 1, 2, 4, 8}
	var messages []map[string]any
	end := time.Now().UTC().Truncate(time.Second)
	for i, at := 0, end.Add(-3*time.Minute); at.After(end.AddDate(0, 0, -31)); i++ {
		k := kinds[share[(i*5+i/7)%len(share)]]
		messages = append(messages, map[string]any{"datetime": at, "from": k.from, "to": k.to, "subject": k.subject, "status": k.status, "action": k.action, "ruleMatched": k.rule, "errorDetail": k.reason,
			"spf": k.spf, "dkim": k.dkim, "dmarc": k.dmarc, "isSpam": k.spam, "messageId": fmt.Sprintf("<%08x.%d@mail.example>", 0x5b2c91e+i*7919, 100+i%800)})
		pause := 19 + i*i%53
		if h := at.Hour(); h < 7 || h > 20 {
			pause *= 3
		}
		at = at.Add(-time.Duration(pause) * time.Minute)
	}
	s.HandleGraphQL("emailRoutingAdaptive", func(r *Request) Response {
		var in struct {
			Query     string
			Variables struct{ Zone, Since, Until, Status string }
		}
		r.Decode(&in)
		dimension, layout := "", time.RFC3339
		switch {
		case strings.Contains(in.Query, "datetimeHour_geq"):
			dimension = "datetimeHour"
		case strings.Contains(in.Query, "date_geq"):
			dimension, layout = "date", time.DateOnly
		}
		// key is when m came as the filter compares it: as text, whose order is that of time.
		key := func(m map[string]any) string {
			at := m["datetime"].(time.Time)
			if dimension == "datetimeHour" {
				at = at.Truncate(time.Hour)
			}
			return at.Format(layout)
		}
		var found []map[string]any
		for _, m := range messages {
			if at := key(m); in.Variables.Zone == ZoneID && at >= in.Variables.Since && at <= in.Variables.Until && (in.Variables.Status == "" || m["status"] == in.Variables.Status) {
				found = append(found, m)
			}
		}
		zone := map[string]any{}
		if dimension == "" {
			limit := 50
			if _, after, ok := strings.Cut(in.Query, "(limit: "); ok {
				_, _ = fmt.Sscan(strings.TrimSuffix(strings.Fields(after)[0], ","), &limit)
			}
			zone["messages"] = append([]map[string]any{}, found[:min(len(found), limit)]...)
		} else {
			groups := []map[string]any{}
			for _, m := range found {
				i := slices.IndexFunc(groups, func(g map[string]any) bool {
					d := g["dimensions"].(map[string]any)
					return d["time"] == key(m) && d["status"] == m["status"]
				})
				if i < 0 {
					i = len(groups)
					groups = append(groups, map[string]any{"count": 0, "dimensions": map[string]any{"time": key(m), "status": m["status"]}})
				}
				groups[i]["count"] = groups[i]["count"].(int) + 1
			}
			zone["groups"] = groups
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{zone}}}, "errors": nil})
		return Raw("application/json", body)
	})
}

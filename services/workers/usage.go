package workers

import (
	"context"
	"time"
)

// FreeDailyRequests is how many requests a day the Workers Free plan takes, for all of an account's Workers and Pages Functions together. Workers Paid has no such limit.
const FreeDailyRequests = 100_000

// Usage is what an account's scripts were asked for lately.
type Usage struct {
	// Today is the requests since midnight in UTC, when the Free plan's day begins, to Workers and to Pages Functions.
	Today int
	// Scripts are the numbers of the last 24 hours by the script's name, without those that had none.
	Scripts map[string]Traffic
}

// Traffic is a script's requests, and how many of them failed.
type Traffic struct{ Requests, Errors int }

// usageQuery reads 10,000 scripts, the most rows Cloudflare gives to a query and many more than an account may have.
const usageQuery = `query ($account: string, $midnight: string, $from: string, $to: string) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      workers: workersInvocationsAdaptive(limit: 1, filter: {datetime_geq: $midnight, datetime_leq: $to}) {
        sum { requests }
      }
      pages: pagesFunctionsInvocationsAdaptiveGroups(limit: 1, filter: {datetime_geq: $midnight, datetime_leq: $to}) {
        sum { requests }
      }
      scripts: workersInvocationsAdaptive(limit: 10000, filter: {datetime_geq: $from, datetime_leq: $to}) {
        dimensions { scriptName }
        sum { requests errors }
      }
    }
  }
}`

// Usage returns what the account's scripts were asked for today and in the last 24 hours, which are those of Metrics. Cloudflare samples busy scripts, so the numbers are close rather than exact, and it may count what it does not bill.
func (c *Client) Usage(ctx context.Context, accountID string) (Usage, error) {
	to := time.Now().UTC()
	hours, _, _ := Last24Hours.times(to)
	type row struct {
		Dimensions struct{ ScriptName string }
		Sum        Traffic
	}
	var got struct {
		Viewer struct {
			Accounts []struct{ Workers, Pages, Scripts []row }
		}
	}
	err := c.session.GraphQL(ctx, usageQuery, map[string]any{"account": accountID, "midnight": to.Truncate(24 * time.Hour).Format(time.RFC3339), "from": hours[0].Format(time.RFC3339), "to": to.Format(time.RFC3339)}, &got)
	if err != nil {
		return Usage{}, err
	}
	if len(got.Viewer.Accounts) == 0 {
		return Usage{}, errNoAnalytics
	}
	account := got.Viewer.Accounts[0]
	u := Usage{Scripts: make(map[string]Traffic, len(account.Scripts))}
	for _, rows := range [][]row{account.Workers, account.Pages} {
		for _, r := range rows {
			u.Today += r.Sum.Requests
		}
	}
	for _, r := range account.Scripts {
		u.Scripts[r.Dimensions.ScriptName] = r.Sum
	}
	return u, nil
}

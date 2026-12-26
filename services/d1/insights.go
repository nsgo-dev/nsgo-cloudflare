package d1

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Order is what Insights puts the statements in order by, the highest first.
type Order uint8

const (
	// ByRowsRead and ByRowsWritten order by what Cloudflare bills.
	ByRowsRead Order = iota
	ByRowsWritten
	// ByTime orders by the time all runs took together, and ByRuns by how many there were.
	ByTime
	ByRuns
)

// orders is each Order as Cloudflare's analytics have it.
var orders = [...]string{ByRowsRead: "sum_rowsRead_DESC", ByRowsWritten: "sum_rowsWritten_DESC", ByTime: "sum_queryDurationMs_DESC", ByRuns: "count_DESC"}

// Insight is a statement with what all its runs in a period took together. Cloudflare estimates the numbers from a part of the runs.
type Insight struct {
	// SQL has question marks for the values of its parameters, which Cloudflare does not keep.
	SQL  string
	Runs int64
	// RowsRead and RowsWritten are what Cloudflare bills, counting indexes too. RowsReturned are the rows of the answers.
	RowsRead, RowsWritten, RowsReturned int64
	// Time is the time inside the database, without the network's.
	Time time.Duration
}

// Average is the time of one run.
func (i Insight) Average() time.Duration { return i.Time / time.Duration(max(i.Runs, 1)) }

// Efficiency is the part of the rows read that a statement returned, false for one that read or returned none. Far below 1 it went through rows an index would spare.
func (i Insight) Efficiency() (float64, bool) {
	if i.RowsRead <= 0 || i.RowsReturned <= 0 {
		return 0, false
	}
	return float64(i.RowsReturned) / float64(i.RowsRead), true
}

// InsightLimit is how many statements Insights returns at most.
const InsightLimit = 50

const insightsQuery = `query D1Insights($account: string, $database: string, $from: string, $to: string) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      groups: d1QueriesAdaptiveGroups(limit: %d, filter: {databaseId: $database, datetimeHour_geq: $from, datetimeHour_leq: $to}, orderBy: [%s]) {
        count
        sum { queryDurationMs rowsRead rowsWritten rowsReturned }
        dimensions { query }
      }
    }
  }
}`

// Insights returns the InsightLimit statements that are highest by order over the period, fewer where fewer ran.
func (c *Client) Insights(ctx context.Context, accountID, databaseID string, p Period, order Order) ([]Insight, error) {
	if int(order) >= len(orders) {
		return nil, errors.New("d1: no such order")
	}
	now := time.Now().UTC()
	times, _, _ := p.times(now)
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []struct {
					Count float64 `json:"count"`
					Sum   struct {
						Milliseconds float64 `json:"queryDurationMs"`
						RowsRead     float64 `json:"rowsRead"`
						RowsWritten  float64 `json:"rowsWritten"`
						RowsReturned float64 `json:"rowsReturned"`
					} `json:"sum"`
					Dimensions struct {
						Query string `json:"query"`
					} `json:"dimensions"`
				} `json:"groups"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	variables := map[string]any{"account": accountID, "database": databaseID, "from": times[0].Format(time.RFC3339), "to": now.Format(time.RFC3339)}
	if err := c.session.GraphQL(ctx, fmt.Sprintf(insightsQuery, InsightLimit, orders[order]), variables, &data); err != nil {
		return nil, err
	}
	if len(data.Viewer.Accounts) == 0 {
		return nil, errNoAnalytics
	}
	var list []Insight
	for _, g := range data.Viewer.Accounts[0].Groups {
		// What Cloudflare kept no statement of is nothing to look into.
		if g.Dimensions.Query == "" {
			continue
		}
		list = append(list, Insight{SQL: g.Dimensions.Query, Runs: int64(g.Count), RowsRead: int64(g.Sum.RowsRead), RowsWritten: int64(g.Sum.RowsWritten), RowsReturned: int64(g.Sum.RowsReturned), Time: ofMilliseconds(g.Sum.Milliseconds)})
	}
	return list, nil
}

func ofMilliseconds(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

// Recommendation is an index that Cloudflare suggests. An AI model wrote it from the statements of a day and the schema: Cloudflare checks only that it is a valid CREATE INDEX, and neither runs it nor tries it against the database.
type Recommendation struct {
	ID string
	// High reports that the statements it helps spend much of their time on rows they do not return.
	High bool
	// Summary and Reasoning say in English what to do and why.
	Summary, Reasoning string
	// SQL is the CREATE INDEX statement.
	SQL  string
	Made time.Time
	// Statements are the ones it should speed up, with what they took over the time Cloudflare looked at.
	Statements []Slow
}

// Slow is a statement an index should speed up.
type Slow struct {
	SQL                         string
	Runs, RowsRead, RowsWritten int64
	// P95 is the time that 95 of 100 runs stayed within.
	P95 time.Duration
}

// Recommendations returns the indexes Cloudflare suggests for the database, the ones that help most first. There are none where the account has them turned off, and Cloudflare drops one it did not find again for 7 days.
func (c *Client) Recommendations(ctx context.Context, accountID, databaseID string) ([]Recommendation, error) {
	type item struct {
		ID          string    `json:"id"`
		Generated   time.Time `json:"generated_at"`
		Priority    string    `json:"priority"`
		Summary     string    `json:"summary"`
		Reasoning   string    `json:"reasoning"`
		Suggestions []struct {
			SQL string `json:"sql"`
		} `json:"suggestions"`
		Impacted []struct {
			Query   string `json:"query"`
			Metrics struct {
				Runs        float64 `json:"execution_count"`
				RowsRead    float64 `json:"total_rows_read"`
				RowsWritten float64 `json:"total_rows_written"`
				P95         float64 `json:"p95_query_duration_ms"`
			} `json:"metrics"`
		} `json:"impacted_queries"`
	}
	var list []Recommendation
	for cursor := ""; ; {
		query := url.Values{"database_id": {databaseID}, "limit": {"100"}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		resp, err := c.session.Do(ctx, http.MethodGet, "accounts/"+url.PathEscape(accountID)+"/d1/insights/recommendations", query, "", nil)
		if err != nil {
			return nil, err
		}
		var page struct {
			Result struct {
				Recommendations struct {
					Items []item `json:"items"`
				} `json:"recommendations"`
			} `json:"result"`
			Info struct {
				Next string `json:"next_cursor"`
			} `json:"result_info"`
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		for _, i := range page.Result.Recommendations.Items {
			var statements []string
			for _, s := range i.Suggestions {
				if s.SQL != "" {
					statements = append(statements, s.SQL)
				}
			}
			if len(statements) == 0 {
				continue
			}
			r := Recommendation{ID: i.ID, High: i.Priority == "high", Summary: i.Summary, Reasoning: i.Reasoning, SQL: strings.Join(statements, "\n"), Made: i.Generated}
			for _, q := range i.Impacted {
				r.Statements = append(r.Statements, Slow{SQL: q.Query, Runs: int64(q.Metrics.Runs), RowsRead: int64(q.Metrics.RowsRead), RowsWritten: int64(q.Metrics.RowsWritten), P95: ofMilliseconds(q.Metrics.P95)})
			}
			list = append(list, r)
		}
		if page.Info.Next == "" || page.Info.Next == cursor || len(page.Result.Recommendations.Items) == 0 {
			return list, nil
		}
		cursor = page.Info.Next
	}
}

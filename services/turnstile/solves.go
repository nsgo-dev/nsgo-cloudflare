package turnstile

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Solves is what became of a widget's challenges in a period. Cloudflare counts a sample of busy widgets, so the numbers are close rather than exact.
type Solves struct {
	// Issued are the challenges shown to visitors, and Interactive and NonInteractive those solved with a click and without one.
	Issued, Interactive, NonInteractive int
	// Accepted are the tokens the server's check took, and Refused those it did not: used twice, too old or made up.
	Accepted, Refused int
}

// Rate is the part of the challenges that was solved, up to 1.
func (s Solves) Rate() float64 {
	if s.Issued == 0 {
		return 0
	}
	return min(float64(s.Interactive+s.NonInteractive)/float64(s.Issued), 1)
}

// SolvesDays is how far back Solves can ask on every plan.
const SolvesDays = 7

const solvesQuery = `query($account: string!, $sitekey: string!, $from: Time!, $to: Time!) {
	viewer {
		accounts(filter: {accountTag: $account}) {
			events: turnstileAdaptiveGroups(limit: 100, filter: {siteKey: $sitekey, datetime_geq: $from, datetime_lt: $to}) {
				count
				dimensions { eventType }
			}
		}
	}
}`

// Solves counts what became of the challenges of the widget sitekey in the last SolvesDays. The token needs to read the account's analytics.
func (c *Client) Solves(ctx context.Context, accountID, sitekey string) (Solves, error) {
	var data struct {
		Viewer struct {
			Accounts []struct {
				Events []struct {
					Count      int `json:"count"`
					Dimensions struct {
						Type string `json:"eventType"`
					} `json:"dimensions"`
				} `json:"events"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	now := time.Now().UTC()
	// Exactly SolvesDays would be more than the Free plan keeps by the time Cloudflare reads it.
	from := now.AddDate(0, 0, -SolvesDays).Add(time.Minute)
	if err := c.session.GraphQL(ctx, solvesQuery, map[string]any{"account": accountID, "sitekey": sitekey, "from": from.Format(time.RFC3339), "to": now.Format(time.RFC3339)}, &data); err != nil {
		return Solves{}, err
	}
	if len(data.Viewer.Accounts) == 0 {
		// Reading this as no visitors would be wrong.
		return Solves{}, errors.New("Cloudflare returned no analytics for this account")
	}
	var s Solves
	for _, e := range data.Viewer.Accounts[0].Events {
		switch name := e.Dimensions.Type; {
		case name == "challenge_issued":
			s.Issued += e.Count
		case name == "challenge_interactive_solved":
			s.Interactive += e.Count
		case name == "challenge_non_interactive_solved":
			s.NonInteractive += e.Count
		case strings.HasSuffix(name, "_siteverify_solved"):
			s.Accepted += e.Count
		case strings.HasPrefix(name, "challenge_siteverify_"):
			s.Refused += e.Count
		}
	}
	return s, nil
}

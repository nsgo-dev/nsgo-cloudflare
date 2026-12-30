package access

import (
	"cmp"
	"context"
	"net/http"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// PolicyTest is what a policy does with the people who signed in to the account's applications before.
type PolicyTest struct {
	// Status is "processing", "complete", or why it ended before that: "blocked" or "exceeded time".
	Status string
	// Percent is how much of Users has been gone through.
	Percent, Users             int
	Approved, Blocked, Errored int
	// People are the users one by one, once the test has ended.
	People []Tested
}

// Tested is a user of a PolicyTest.
type Tested struct {
	ID, Email, Name string
	// Result is "approved", "blocked" or "error".
	Result string
}

// testPoll is how long TestPolicy waits before it asks how far the test is.
const testPoll = time.Second

// testedPage is how many users a request for a test's asks for, the most there are.
const testedPage = 1000

// TestPolicy tries p, which need not be saved, on everyone who ever signed in. It returns when the test has ended, and calls progress, unless nil, with how far it is.
func (c *Client) TestPolicy(ctx context.Context, accountID string, p Policy, progress func(PolicyTest)) (PolicyTest, error) {
	p.Name = cmp.Or(p.Name, "Policy test")
	var started fields
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "policy-tests"), nil, map[string]any{"policies": []fields{p.body()}}, &started); err != nil {
		return PolicyTest{}, err
	}
	id := ""
	started.get("id", &id)
	for {
		var f fields
		if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "policy-tests", id), nil, nil, &f); err != nil {
			return PolicyTest{}, err
		}
		var t PolicyTest
		f.get("status", &t.Status)
		f.get("percent_users_processed", &t.Percent)
		f.get("total_users", &t.Users)
		f.get("users_approved", &t.Approved)
		f.get("users_blocked", &t.Blocked)
		f.get("users_errored", &t.Errored)
		if progress != nil {
			progress(t)
		}
		if t.Status != "processing" {
			var seen map[string]struct{}
			for pageNum := int64(1); ; pageNum++ {
				if err := ctx.Err(); err != nil {
					return PolicyTest{}, err
				}
				var page struct {
					sdk.Status
					Result []struct {
						ID     string `json:"id"`
						Email  string `json:"email"`
						Name   string `json:"name"`
						Status string `json:"status"`
					} `json:"result"`
					Info struct {
						TotalCount int   `json:"total_count"`
						TotalPages int64 `json:"total_pages"`
					} `json:"result_info"`
				}
				var resp *http.Response
				if _, err := c.tested.List(ctx, id, zero_trust.AccessApplicationPolicyTestUserListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(testedPage)), Page: sdk.Int(pageNum)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
					return PolicyTest{}, err
				}
				if err := session.Read(resp, &page); err != nil {
					return PolicyTest{}, err
				}
				if len(page.Result) == 0 {
					break
				}
				if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
					t.People = make([]Tested, 0, min(page.Info.TotalCount, 100000))
				}
				if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
					seen = make(map[string]struct{}, len(page.Result))
				}
				added := 0
				for i := range page.Result {
					r := &page.Result[i]
					if seen != nil {
						if _, dup := seen[r.ID]; dup {
							continue
						}
						seen[r.ID] = struct{}{}
					}
					t.People = append(t.People, Tested{ID: r.ID, Email: r.Email, Name: r.Name, Result: r.Status})
					added++
				}
				if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
					break
				}
			}
			t.People = byName(t.People, func(u Tested) string { return cmp.Or(u.Email, u.Name) })
			return t, nil
		}
		select {
		case <-ctx.Done():
			return PolicyTest{}, ctx.Err()
		case <-time.After(testPoll):
		}
	}
}

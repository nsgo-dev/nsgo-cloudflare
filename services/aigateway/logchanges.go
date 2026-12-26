package aigateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/ai_gateway"
	"github.com/cloudflare/cloudflare-go/v7/shared"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// ErrNoFilter is DeleteLogs' failure when Cloudflare does not find by a filter what the query does. Nothing is deleted then: it would be other logs than those asked for.
var ErrNoFilter = errors.New("Cloudflare does not find the same logs by a filter")

// deletedAtOnce is the most logs Cloudflare deletes with one request.
const deletedAtOnce = 10_000

// filter is one of the conditions a deletion goes by.
type filter struct {
	key, operator string
	value         any
}

// filters are what q asks for but its Search, as the conditions of a deletion.
func (q LogQuery) filters() []filter {
	var all []filter
	if q.Provider != "" {
		all = append(all, filter{"provider", "eq", q.Provider})
	}
	if q.Model != "" {
		all = append(all, filter{"model", "eq", q.Model})
	}
	if q.Success != nil {
		all = append(all, filter{"success", "eq", *q.Success})
	}
	if q.Cached != nil {
		all = append(all, filter{"cached", "eq", *q.Cached})
	}
	// Whole seconds, as the SDK writes the times of a listing: by a part of one more the filters could find logs that the listing does not.
	at := func(t time.Time) string { return t.UTC().Truncate(time.Second).Format("2006-01-02T15:04:05.000Z07:00") }
	if !q.Since.IsZero() {
		all = append(all, filter{"created_at", "gt", at(q.Since)})
	}
	if !q.Until.IsZero() {
		all = append(all, filter{"created_at", "lt", at(q.Until)})
	}
	return all
}

// count returns how many logs params find.
func (c *Client) count(ctx context.Context, id string, params ai_gateway.LogListParams) (int, error) {
	params.PerPage = cloudflare.F(int64(1))
	answer, err := c.logs.List(ctx, url.PathEscape(id), params)
	if err != nil {
		return 0, err
	}
	var raw struct {
		Info struct {
			Total *int `json:"total_count"`
		} `json:"result_info"`
	}
	_ = json.Unmarshal([]byte(answer.JSON.RawJSON()), &raw)
	if raw.Info.Total == nil {
		return 0, errors.New("Cloudflare does not say how many logs there are")
	}
	return *raw.Info.Total, nil
}

// DeleteLogs deletes the logs of the gateway called id that q finds, whatever its page, for good: all of them for the zero LogQuery. Cloudflare deletes by filters, which have no text to search for, so q.Search has to be empty. It deletes none of the logs that are in Workers Logs.
func (c *Client) DeleteLogs(ctx context.Context, id string, q LogQuery) error {
	if q.Search != "" {
		return errors.New("logs cannot be deleted by a search")
	}
	params := ai_gateway.LogDeleteParams{AccountID: cloudflare.F(c.accountID)}
	var same []ai_gateway.LogListParamsFilter
	var by []ai_gateway.LogDeleteParamsFilter
	for _, f := range q.filters() {
		list, remove := ai_gateway.LogListParamsFiltersValueUnion(nil), ai_gateway.LogDeleteParamsFiltersValueUnion(nil)
		switch v := f.value.(type) {
		case bool:
			list, remove = shared.UnionBool(v), shared.UnionBool(v)
		case string:
			list, remove = shared.UnionString(v), shared.UnionString(v)
		}
		same = append(same, ai_gateway.LogListParamsFilter{Key: cloudflare.F(ai_gateway.LogListParamsFiltersKey(f.key)), Operator: cloudflare.F(ai_gateway.LogListParamsFiltersOperator(f.operator)), Value: cloudflare.F([]ai_gateway.LogListParamsFiltersValueUnion{list})})
		by = append(by, ai_gateway.LogDeleteParamsFilter{Key: cloudflare.F(ai_gateway.LogDeleteParamsFiltersKey(f.key)), Operator: cloudflare.F(ai_gateway.LogDeleteParamsFiltersOperator(f.operator)), Value: cloudflare.F([]ai_gateway.LogDeleteParamsFiltersValueUnion{remove})})
	}
	found := 0
	if len(by) > 0 {
		// A filter that Cloudflare passed over would delete every log there is. The listing takes the same ones, and tells: it finds as many as the parameters that have shown these logs. It is asked first, since more may come in between.
		filtered, err := c.count(ctx, id, ai_gateway.LogListParams{AccountID: cloudflare.F(c.accountID), Filters: cloudflare.F(same)})
		if err != nil {
			return err
		}
		found = filtered
		params.Filters = cloudflare.F(by)
	}
	total, err := c.count(ctx, id, c.logParams(q))
	if err != nil {
		return err
	}
	if len(by) == 0 {
		found = total
	} else if found > total || found == 0 && total > 0 {
		return ErrNoFilter
	}
	for ; found > 0; found -= deletedAtOnce {
		params.Limit = cloudflare.F(int64(min(found, deletedAtOnce)))
		if _, err := c.logs.Delete(ctx, url.PathEscape(id), params, session.Once()); err != nil {
			return err
		}
	}
	return nil
}

// Rating is what someone thinks of an answer.
type Rating int

const (
	Unrated Rating = 0
	Good    Rating = 1
	Bad     Rating = -1
)

// Rate keeps with a log of the gateway called id what someone thinks of its answer. A log in Workers Logs takes none.
func (c *Client) Rate(ctx context.Context, id, logID string, r Rating) error {
	feedback := cloudflare.F(float64(r))
	if r == Unrated {
		feedback = cloudflare.Null[float64]()
	}
	_, err := c.logs.Edit(ctx, url.PathEscape(id), url.PathEscape(logID), ai_gateway.LogEditParams{AccountID: cloudflare.F(c.accountID), Feedback: feedback})
	return err
}

// Rating returns what Rate kept with l. No log says it of itself, but logs can be asked for by it.
func (c *Client) Rating(ctx context.Context, id string, l Log) (Rating, error) {
	for _, r := range []Rating{Good, Bad} {
		params := c.logParams(LogQuery{Since: l.Time.Add(-time.Second), Until: l.Time.Add(time.Second)})
		params.Feedback = cloudflare.F(ai_gateway.LogListParamsFeedback(r))
		answer, err := c.logs.List(ctx, url.PathEscape(id), params)
		if err != nil {
			return Unrated, err
		}
		if slices.ContainsFunc(answer.Result, func(o ai_gateway.LogListResponse) bool { return o.ID == l.ID }) {
			return r, nil
		}
	}
	return Unrated, nil
}

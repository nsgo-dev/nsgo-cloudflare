package email

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Period is the time Volume covers, up to now.
type Period uint8

const (
	// Last24Hours comes by the hour.
	Last24Hours Period = iota
	// Last7Days and Last30Days come by the day, in UTC. Cloudflare keeps 31 days.
	Last7Days
	Last30Days
)

// times are the starts of the period's hours or days, with the dimension that groups by them, the type of its variables and how it is written.
func (p Period) times(now time.Time) (times []time.Time, dimension, typ, layout string) {
	now = now.UTC()
	if p == Last24Hours {
		times = make([]time.Time, 24)
		for i := range times {
			times[i] = now.Truncate(time.Hour).Add(time.Duration(i-23) * time.Hour)
		}
		return times, "datetimeHour", "Time!", time.RFC3339
	}
	times = make([]time.Time, 7)
	if p == Last30Days {
		times = make([]time.Time, 30)
	}
	for i := range times {
		times[i] = time.Date(now.Year(), now.Month(), now.Day()+i+1-len(times), 0, 0, 0, 0, time.UTC)
	}
	return times, "date", "Date!", time.DateOnly
}

// Outcome is what became of a message, as far as this package knows Cloudflare's word for it.
type Outcome uint8

const (
	// OutcomeOther is a word this package does not know, which Status has as Cloudflare wrote it.
	OutcomeOther Outcome = iota
	OutcomeForwarded
	// OutcomeHandled is a message a Worker took.
	OutcomeHandled
	// OutcomeDelivered is one the zone sent, which counts here as well.
	OutcomeDelivered
	OutcomeDropped
	// OutcomeRejected is one that failed SPF, DKIM or DMARC, or that no rule took.
	OutcomeRejected
	OutcomeDeliveryFailed
	OutcomeError
)

// OutcomeOf reads the status of a message or of a count. Cloudflare's documentation names the outcomes without how its analytics spell most of them, so only the letters count.
func OutcomeOf(status string) Outcome {
	switch strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) {
			return r
		}
		return -1
	}, status)) {
	case "forwarded":
		return OutcomeForwarded
	case "handled":
		return OutcomeHandled
	case "delivered":
		return OutcomeDelivered
	case "dropped":
		return OutcomeDropped
	case "rejected":
		return OutcomeRejected
	case "deliveryfailed":
		return OutcomeDeliveryFailed
	case "error":
		return OutcomeError
	}
	return OutcomeOther
}

// Volume is how many messages came to a zone over a period, by what became of them.
type Volume struct {
	Period Period
	// Times are the starts of its hours or days, the oldest first and none left out.
	Times []time.Time
	// Counts has one for each status that occurred, the most frequent first.
	Counts []Count
}

// Count is how many messages had a status.
type Count struct {
	// Status is Cloudflare's word, which OutcomeOf reads.
	Status string
	// Values are the messages in each of the Volume's Times, and Total their sum.
	Values []float64
	Total  float64
}

// Sum adds up the counts of any of outcomes.
func (v Volume) Sum(outcomes ...Outcome) Count {
	sum := Count{Values: make([]float64, len(v.Times))}
	for _, c := range v.Counts {
		if !slices.Contains(outcomes, OutcomeOf(c.Status)) {
			continue
		}
		for i, n := range c.Values {
			sum.Values[i] += n
		}
		sum.Total += c.Total
	}
	return sum
}

const volumeQuery = `query EmailVolume($zone: string!, $since: %[1]s, $until: %[1]s) {
  viewer {
    zones(filter: {zoneTag: $zone}) {
      groups: emailRoutingAdaptiveGroups(limit: 10000, filter: {%[2]s_geq: $since, %[2]s_leq: $until}, orderBy: [%[2]s_ASC]) {
        count
        dimensions { time: %[2]s status }
      }
    }
  }
}`

// errNoAnalytics keeps an answer without the zone from reading as no mail.
var errNoAnalytics = errors.New("Cloudflare returned no analytics for this website")

// Volume returns how many messages the zone's Email Routing had over a period. Cloudflare samples busy zones, so the numbers are close rather than exact.
func (c *Client) Volume(ctx context.Context, zoneID string, p Period) (Volume, error) {
	now := time.Now()
	times, dimension, typ, layout := p.times(now)
	var out struct {
		Viewer struct {
			Zones []struct {
				Groups []struct {
					Count      float64 `json:"count"`
					Dimensions struct {
						Time   string `json:"time"`
						Status string `json:"status"`
					} `json:"dimensions"`
				} `json:"groups"`
			} `json:"zones"`
		} `json:"viewer"`
	}
	variables := map[string]any{"zone": zoneID, "since": times[0].Format(layout), "until": now.UTC().Format(layout)}
	if err := c.session.GraphQL(ctx, fmt.Sprintf(volumeQuery, typ, dimension), variables, &out); err != nil {
		return Volume{}, err
	}
	if len(out.Viewer.Zones) == 0 {
		return Volume{}, errNoAnalytics
	}
	v := Volume{Period: p, Times: times}
	index := map[int64]int{}
	for i, t := range times {
		index[t.Unix()] = i
	}
	for _, g := range out.Viewer.Zones[0].Groups {
		at, err := time.Parse(layout, g.Dimensions.Time)
		if err != nil {
			return Volume{}, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		i, ok := index[at.Unix()]
		if !ok {
			continue
		}
		n := slices.IndexFunc(v.Counts, func(c Count) bool { return c.Status == g.Dimensions.Status })
		if n < 0 {
			n = len(v.Counts)
			v.Counts = append(v.Counts, Count{Status: g.Dimensions.Status, Values: make([]float64, len(times))})
		}
		v.Counts[n].Values[i] += g.Count
		v.Counts[n].Total += g.Count
	}
	slices.SortFunc(v.Counts, func(a, b Count) int {
		return cmp.Or(cmp.Compare(b.Total, a.Total), strings.Compare(a.Status, b.Status))
	})
	return v, nil
}

// Message is one that came to a zone, and what became of it.
type Message struct {
	// ID is the message's own Message-ID, which its other recipients' share.
	ID   string
	Time time.Time
	// From and To are the sender and the address of the zone it came to.
	From, To, Subject string
	// Status is Cloudflare's word for the outcome, which OutcomeOf reads, and Action what the rule RuleID did with it. Reason is why it did not arrive.
	Status, Action, RuleID, Reason string
	// SPF, DKIM and DMARC are the results of its checks, such as "pass".
	SPF, DKIM, DMARC string
	Spam             bool
}

// Key tells a message apart from every other.
func (m Message) Key() string {
	return strings.Join([]string{m.Time.UTC().Format(time.RFC3339Nano), m.ID, m.From, m.To, m.Subject, m.Status, m.Action, m.RuleID}, "\x00")
}

// MessageQuery chooses messages: those from Since to Until, both included, with Status unless it is empty.
type MessageQuery struct {
	Since, Until time.Time
	Status       string
	// Limit is the most to return, MessageLimit when it is 0.
	Limit int
}

// MessageLimit is how many messages Messages returns when not told otherwise.
const MessageLimit = 50

// Older is q for the messages that follow list, all that q found so far. The answer starts with those of the last one's second again, for which it leaves room: skip the ones whose Key is there already.
func (q MessageQuery) Older(list []Message) MessageQuery {
	if len(list) == 0 {
		return q
	}
	q.Until, q.Limit = list[len(list)-1].Time, MessageLimit
	end := q.Until.Truncate(time.Second).Add(time.Second)
	for _, m := range list {
		if !m.Time.After(end) {
			q.Limit++
		}
	}
	return q
}

// Messages returns the newest messages q chooses. As many as its limit means that there may be more. Cloudflare keeps 31 days, and may give a sample of many.
func (c *Client) Messages(ctx context.Context, zoneID string, q MessageQuery) ([]Message, error) {
	var out struct {
		Viewer struct {
			Zones []struct {
				Messages []struct {
					Time    time.Time `json:"datetime"`
					From    string    `json:"from"`
					To      string    `json:"to"`
					Subject string    `json:"subject"`
					Status  string    `json:"status"`
					Action  string    `json:"action"`
					RuleID  string    `json:"ruleMatched"`
					ID      string    `json:"messageId"`
					Reason  string    `json:"errorDetail"`
					DKIM    string    `json:"dkim"`
					DMARC   string    `json:"dmarc"`
					SPF     string    `json:"spf"`
					Spam    int       `json:"isSpam"`
				} `json:"messages"`
			} `json:"zones"`
		} `json:"viewer"`
	}
	// The API takes whole seconds, so the last one counts to its end.
	until := q.Until.Add(time.Second - 1)
	variables := map[string]any{"zone": zoneID, "since": q.Since.UTC().Format(time.RFC3339), "until": until.UTC().Format(time.RFC3339)}
	declared, filter := "", ""
	if q.Status != "" {
		declared, filter = ", $status: string!", ", status: $status"
		variables["status"] = q.Status
	}
	query := "query EmailMessages($zone: string!, $since: Time!, $until: Time!" + declared + `) {
  viewer {
    zones(filter: {zoneTag: $zone}) {
      messages: emailRoutingAdaptive(limit: ` + strconv.Itoa(cmp.Or(q.Limit, MessageLimit)) + `, filter: {datetime_geq: $since, datetime_leq: $until` + filter + `}, orderBy: [datetime_DESC]) {
        datetime from to subject status action ruleMatched messageId errorDetail dkim dmarc spf isSpam
      }
    }
  }
}`
	if err := c.session.GraphQL(ctx, query, variables, &out); err != nil {
		return nil, err
	}
	if len(out.Viewer.Zones) == 0 {
		return nil, errNoAnalytics
	}
	list := []Message{}
	for _, m := range out.Viewer.Zones[0].Messages {
		list = append(list, Message{ID: m.ID, Time: m.Time, From: m.From, To: m.To, Subject: m.Subject, Status: m.Status, Action: m.Action, RuleID: m.RuleID, Reason: m.Reason, SPF: m.SPF, DKIM: m.DKIM, DMARC: m.DMARC, Spam: m.Spam != 0})
	}
	return list, nil
}

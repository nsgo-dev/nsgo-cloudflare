// Package securitycenter shows what Cloudflare's security scans found in an account, and puts away what the user does not act on: Client for a program's own use, View for an app's screen.
package securitycenter

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/security_center"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Severity is how much an insight puts at risk.
type Severity string

const (
	Critical Severity = "Critical"
	Moderate Severity = "Moderate"
	Low      Severity = "Low"
)

// Type is what kind of thing an insight is about.
type Type string

const (
	Compliance     Type = "compliance_violation"
	Email          Type = "email_security"
	Exposed        Type = "exposed_infrastructure"
	Insecure       Type = "insecure_configuration"
	Authentication Type = "weak_authentication"
	Suggestion     Type = "configuration_suggestion"
)

// Insight is something that a scan found. It stays until a later scan no longer finds it.
type Insight struct {
	ID string
	// Class is Cloudflare's name of the check that found it, such as "always_use_https_not_enabled".
	Class    string
	Type     Type
	Severity Severity
	// Subject is what it concerns, such as a hostname.
	Subject string
	// ZoneID is the website it belongs to, empty when it is the account's or Cloudflare does not say.
	ZoneID string
	// Since is when it was first found, and Checked when it last was.
	Since, Checked time.Time
	// Source is who found it: "cloudflare", or a partner such as "riskrecon".
	Source string
	// Method says how it was found, Advice what to do and Link where. Cloudflare may leave out any of them, and writes them in English.
	Method, Advice, Link string
	// Resolved is one that no longer holds, and Dismissed one that was archived, in the words of Cloudflare's dashboard.
	Resolved, Dismissed bool
	// More is whether Context has more on it.
	More bool
}

// acronyms are the words of a Class that are written in capitals.
var acronyms = strings.Fields("AAAA AI API BOLA CASB CNAME CSP DDOS DKIM DMARC DNS DNSSEC HSTS HTTP HTTPS IP MFA MX RDP SPF SSH SSL TLS TXT URL VPN WAF")

// Title is the insight's Class in words: Cloudflare gives no other name for it.
func (i Insight) Title() string {
	words := strings.FieldsFunc(i.Class, func(r rune) bool { return r == '_' || r == ' ' })
	for n, word := range words {
		switch upper := strings.ToUpper(word); {
		case slices.Contains(acronyms, upper):
			words[n] = upper
		case n == 0:
			words[n] = upper[:1] + word[1:]
		}
	}
	return cmp.Or(strings.Join(words, " "), i.ID)
}

// Client reads and archives the insights of accounts.
type Client struct {
	session  *session.Session
	insights *security_center.InsightService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, insights: security_center.NewInsightService(s.Options()...)}
}

// perPage is the most insights one request brings.
const perPage = 1000

// List returns the account's insights, those that were dismissed or the others, the most severe first and the newest of those before the older.
func (c *Client) List(ctx context.Context, accountID string, dismissed bool) ([]Insight, error) {
	list, seen := []Insight{}, map[string]bool{}
	for page := 1; ; page++ {
		// The SDK's method for this looks for the insights under a name the answer does not have, and finds none.
		var found struct {
			Count  int `json:"count"`
			Issues []struct {
				ID        string    `json:"id"`
				Class     string    `json:"issue_class"`
				Type      Type      `json:"issue_type"`
				Severity  Severity  `json:"severity"`
				Subject   string    `json:"subject"`
				Since     time.Time `json:"since"`
				Checked   time.Time `json:"timestamp"`
				Source    string    `json:"source"`
				Status    string    `json:"status"`
				Dismissed bool      `json:"dismissed"`
				Advice    string    `json:"resolve_text"`
				Link      string    `json:"resolve_link"`
				More      bool      `json:"has_extended_context"`
				Payload   struct {
					Method string `json:"detection_method"`
					ZoneID string `json:"zone_tag"`
				} `json:"payload"`
			} `json:"issues"`
		}
		query := url.Values{"dismissed": {strconv.FormatBool(dismissed)}, "page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}}
		if err := c.session.JSON(ctx, http.MethodGet, "accounts/"+url.PathEscape(accountID)+"/security-center/insights", query, nil, &found); err != nil {
			return nil, err
		}
		before := len(list)
		for _, i := range found.Issues {
			// One that was archived elsewhere meanwhile moves the others onto another page.
			if seen[i.ID] {
				continue
			}
			seen[i.ID] = true
			list = append(list, Insight{ID: i.ID, Class: i.Class, Type: i.Type, Severity: i.Severity, Subject: i.Subject, ZoneID: i.Payload.ZoneID, Since: i.Since, Checked: i.Checked, Source: i.Source, Method: i.Payload.Method,
				Advice: i.Advice, Link: i.Link, Resolved: i.Status == "resolved", Dismissed: i.Dismissed, More: i.More})
		}
		if len(list) == before || len(found.Issues) < perPage && len(list) >= found.Count {
			break
		}
	}
	slices.SortStableFunc(list, compare)
	return list, nil
}

// compare orders insights by severity, then the newest first.
func compare(a, b Insight) int {
	rank := func(s Severity) int { return slices.Index([]Severity{Low, Moderate, Critical}, s) }
	return cmp.Or(cmp.Compare(rank(b.Severity), rank(a.Severity)), b.Since.Compare(a.Since))
}

// SetDismissed archives the insight, or brings it back. It changes no setting of the account: what was found still holds.
func (c *Client) SetDismissed(ctx context.Context, accountID, id string, dismissed bool) error {
	_, err := c.insights.Dismiss(ctx, id, security_center.InsightDismissParams{AccountID: cloudflare.F(accountID), Dismiss: cloudflare.F(dismissed)})
	return err
}

// Context returns the rest of what Cloudflare knows about an insight with More, as indented JSON whose shape depends on its Class. It is empty when there is nothing.
func (c *Client) Context(ctx context.Context, accountID, id string) (string, error) {
	var raw json.RawMessage
	if err := c.session.JSON(ctx, http.MethodGet, "accounts/"+url.PathEscape(accountID)+"/security-center/insights/"+url.PathEscape(id)+"/context", nil, nil, &raw); err != nil {
		return "", err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return "", err
	}
	return b.String(), nil
}

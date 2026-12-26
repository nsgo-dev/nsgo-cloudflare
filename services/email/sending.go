package email

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfsending "github.com/cloudflare/cloudflare-go/v7/email_sending"
	"github.com/cloudflare/cloudflare-go/v7/shared"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// SendingDomain is a domain of a zone, its own or one under it, that Email Sending sends mail from.
type SendingDomain struct {
	ID, Name string
	Enabled  bool
	Created  time.Time
}

func sendingDomainOf(id, name string, enabled bool, created time.Time) SendingDomain {
	return SendingDomain{ID: id, Name: name, Enabled: enabled, Created: created}
}

// SendingDomains returns the zone's sending domains, the zone's own first.
func (c *Client) SendingDomains(ctx context.Context, zoneID string) ([]SendingDomain, error) {
	found, err := session.All(ctx, c.domains.ListAutoPaging(ctx, cfsending.SubdomainListParams{ZoneID: cloudflare.F(zoneID)}))
	if err != nil {
		return nil, err
	}
	list := make([]SendingDomain, 0, len(found))
	for _, d := range found {
		list = append(list, sendingDomainOf(d.Tag, d.Name, d.Enabled, d.Created))
	}
	// Those under a domain sort after it when names are read from their end.
	slices.SortFunc(list, func(a, b SendingDomain) int { return slices.Compare(labels(a.Name), labels(b.Name)) })
	return list, nil
}

// labels are a domain's parts from the last to the first.
func labels(name string) []string {
	parts := strings.Split(strings.ToLower(name), ".")
	slices.Reverse(parts)
	return parts
}

// AddSendingDomain sets the domain name up for sending, or turns sending on again for one that has it off. Cloudflare adds the DNS records it needs, and a DMARC record that has receivers reject what fails it where there is none.
func (c *Client) AddSendingDomain(ctx context.Context, zoneID, name string) (SendingDomain, error) {
	d, err := c.domains.New(ctx, cfsending.SubdomainNewParams{ZoneID: cloudflare.F(zoneID), Name: cloudflare.F(name)}, session.Once())
	if err != nil {
		return SendingDomain{}, err
	}
	return sendingDomainOf(d.Tag, d.Name, d.Enabled, d.Created), nil
}

// DeleteSendingDomain stops sending from the domain id and deletes the DNS records Cloudflare added for it, but for DMARC.
func (c *Client) DeleteSendingDomain(ctx context.Context, zoneID, id string) error {
	_, err := c.domains.Delete(ctx, id, cfsending.SubdomainDeleteParams{ZoneID: cloudflare.F(zoneID)})
	return session.Gone(err)
}

// SendingRecords returns the records the sending domain id needs, compared with those of its zone, whose domain is zoneName. Any DMARC record will do for the one it needs.
func (c *Client) SendingRecords(ctx context.Context, zoneID, zoneName, id string) (DNS, error) {
	needed, err := session.All(ctx, c.domains.DNS.GetAutoPaging(ctx, id, cfsending.SubdomainDNSGetParams{ZoneID: cloudflare.F(zoneID)}))
	if err != nil {
		return DNS{}, err
	}
	d, _, err := c.compared(ctx, zoneID, zoneName, needed)
	return d, err
}

// What Suppression.Reason says. Cloudflare may give others.
const (
	SuppressedManually  = "manual"
	SuppressedComplaint = "complaint"
	SuppressedHard      = "hard_bounce"
	SuppressedSoft      = "soft_bounce"
	SuppressedPolicy    = "policy"
)

// Suppression keeps Email Sending from sending to an address.
type Suppression struct {
	ID, Email string
	// Domain is the sending domain it is for, empty for all of the account.
	Domain string
	// Reason is one of the constants, or a word newer than this package.
	Reason, Note string
	Created      time.Time
	// Expires is zero for one that stays.
	Expires time.Time
	// ReadOnly is one that only Cloudflare removes.
	ReadOnly bool
}

// SuppressionPage is a part of an account's suppressions. Cursor asks for the next, and is empty at the end.
type SuppressionPage struct {
	List   []Suppression
	Cursor string
}

// Suppressions returns a page of the account's suppressions, from the start when cursor is empty. search is a whole address, or a name with its "@" to find it at every domain; empty finds all.
func (c *Client) Suppressions(ctx context.Context, accountID, search, cursor string) (SuppressionPage, error) {
	for {
		page, err := c.suppressions(ctx, accountID, search, cursor)
		// A search may answer pages with nothing on them before those that have something.
		if err != nil || len(page.List) > 0 || page.Cursor == "" || page.Cursor == cursor {
			return page, err
		}
		cursor = page.Cursor
	}
}

// suppressions asks for one page. The SDK's pager looks for the cursor where this list does not have it, and would stop after the first.
func (c *Client) suppressions(ctx context.Context, accountID, search, cursor string) (SuppressionPage, error) {
	query := url.Values{"per_page": {"100"}}
	if search != "" {
		query.Set("search", search)
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	resp, err := c.session.Do(ctx, http.MethodGet, suppressionsPath(accountID), query, "", nil)
	if err != nil {
		return SuppressionPage{}, err
	}
	var answer struct {
		Result []struct {
			ID       string     `json:"id"`
			Email    string     `json:"email"`
			Created  time.Time  `json:"created_at"`
			Expires  *time.Time `json:"expires_at"`
			ReadOnly bool       `json:"read_only"`
			Reason   string     `json:"reason"`
			Note     string     `json:"note"`
			Scope    struct {
				Value string `json:"value"`
			} `json:"scope"`
		} `json:"result"`
		Info struct {
			Next string `json:"next_cursor"`
		} `json:"result_info"`
	}
	if err := session.Read(resp, &answer); err != nil {
		return SuppressionPage{}, err
	}
	page := SuppressionPage{List: []Suppression{}, Cursor: answer.Info.Next}
	for _, s := range answer.Result {
		one := Suppression{ID: s.ID, Email: s.Email, Domain: s.Scope.Value, Reason: s.Reason, Note: s.Note, Created: s.Created, ReadOnly: s.ReadOnly}
		if s.Expires != nil {
			one.Expires = *s.Expires
		}
		page.List = append(page.List, one)
	}
	return page, nil
}

func suppressionsPath(accountID string) string {
	return "accounts/" + url.PathEscape(accountID) + "/email/sending/suppressions"
}

// DeleteSuppression lets Email Sending send to the address of the suppression id again, some moments later.
func (c *Client) DeleteSuppression(ctx context.Context, accountID, id string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, suppressionsPath(accountID)+"/"+url.PathEscape(id), nil, nil, nil))
}

// The codes of Send's refusals whose text says nothing to a reader.
const (
	CodeNotEntitled         = 10105
	CodeSendingDisabled     = 10203
	CodeSenderNotConfigured = 10204
	CodeSuppressed          = 10205
	CodeSendingNotReady     = 10206
	CodeAccountSuspended    = 10207
	// CodeOnlyVerified is a plan that sends to the account's verified destination addresses alone.
	CodeOnlyVerified = 10208
)

// MaxSubject is the longest subject Cloudflare takes.
const MaxSubject = 998

// Outgoing is a message to send as plain text.
type Outgoing struct {
	// From is an address of a sending domain.
	From, To, Subject, Text string
}

// Sent is what became of a message at once. An address in none of the lists was accepted without a word on it.
type Sent struct {
	// ID is the message's Message-ID.
	ID string
	// Delivered are the addresses whose servers took it, Queued those that get it later, Bounced those whose servers never will, and Suppressed those left out as suppressed.
	Delivered, Queued, Bounced, Suppressed []string
}

// Send sends a message, once: it is not tried again when the answer is lost, for it may have gone out.
func (c *Client) Send(ctx context.Context, accountID string, m Outgoing) (Sent, error) {
	r, err := c.sending.Send(ctx, cfsending.EmailSendingSendParams{AccountID: cloudflare.F(accountID), From: cloudflare.F[cfsending.EmailSendingSendParamsFromUnion](shared.UnionString(m.From)), To: cloudflare.F[cfsending.EmailSendingSendParamsToUnion](shared.UnionString(m.To)),
		Subject: cloudflare.F(m.Subject), Text: cloudflare.F(m.Text)}, session.Once())
	if err != nil {
		return Sent{}, err
	}
	return Sent{ID: r.MessageID, Delivered: r.Delivered, Queued: r.Queued, Bounced: r.PermanentBounces, Suppressed: r.SuppressedRecipients}, nil
}

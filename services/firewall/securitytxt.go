package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// SecurityTxt is what a zone answers at /.well-known/security.txt, which tells those who find a vulnerability how to report it. The lists are in the order of preference.
type SecurityTxt struct {
	// Enabled has Cloudflare answer with it. Requests go to the origin otherwise.
	Enabled bool
	// Contact are addresses such as "mailto:security@example.com", and at least one.
	Contact []string
	// Expires is when nobody should rely on the file any longer, which Cloudflare suggests to be within a year.
	Expires time.Time
	// Languages are those to report in, such as "en, ja".
	Languages string
	// Policy, Encryption, Acknowledgments, Canonical and Hiring are links to pages, keys and the file itself.
	Policy, Encryption, Acknowledgments, Canonical, Hiring []string
	// fields are the file as Cloudflare keeps it, with what SecurityTxt does not show.
	fields map[string]json.RawMessage
}

// Same reports whether t and o say the same.
func (t SecurityTxt) Same(o SecurityTxt) bool {
	if t.Enabled != o.Enabled || !t.Expires.Equal(o.Expires) || t.Languages != o.Languages {
		return false
	}
	for name, list := range t.lists() {
		if !slices.Equal(*list, *o.lists()[name]) {
			return false
		}
	}
	return true
}

func (t *SecurityTxt) lists() map[string]*[]string {
	return map[string]*[]string{"contact": &t.Contact, "policy": &t.Policy, "encryption": &t.Encryption, "acknowledgments": &t.Acknowledgments, "canonical": &t.Canonical, "hiring": &t.Hiring}
}

// ErrSecurityTxtChanged is a change of a security.txt that is no longer as it was read.
var ErrSecurityTxtChanged = errors.New("the security.txt was changed elsewhere")

func securityTxtPath(zoneID string) string {
	return "zones/" + url.PathEscape(zoneID) + "/security-center/securitytxt"
}

// SecurityTxt returns the zone's security.txt, or nil when it has none.
func (c *Client) SecurityTxt(ctx context.Context, zoneID string) (*SecurityTxt, error) {
	// Cloudflare does not document its answer for a zone without a file: a refusal, nothing and an empty object all say so.
	var raw json.RawMessage
	err := c.session.JSON(ctx, http.MethodGet, securityTxtPath(zoneID), nil, nil, &raw)
	if session.KindOf(err) == session.KindNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fields := object(raw)
	t := &SecurityTxt{fields: fields}
	_ = json.Unmarshal(fields["enabled"], &t.Enabled)
	_ = json.Unmarshal(fields["expires"], &t.Expires)
	_ = json.Unmarshal(fields["preferred_languages"], &t.Languages)
	for name, list := range t.lists() {
		_ = json.Unmarshal(fields[name], list)
	}
	// Every file has a contact.
	if len(t.Contact) == 0 {
		return nil, nil
	}
	return t, nil
}

// SetSecurityTxt puts next in the place of was, the file as SecurityTxt returned it, nil for none. What SecurityTxt does not show stays, and a file that was changed since is ErrSecurityTxtChanged.
func (c *Client) SetSecurityTxt(ctx context.Context, zoneID string, was *SecurityTxt, next SecurityTxt) error {
	now, err := c.SecurityTxt(ctx, zoneID)
	if err != nil {
		return err
	}
	if (now == nil) != (was == nil) || now != nil && !now.Same(*was) {
		return ErrSecurityTxtChanged
	}
	// Cloudflare replaces the whole file and clears what is not sent.
	fields := map[string]json.RawMessage{}
	if now != nil {
		fields = maps.Clone(now.fields)
	}
	fields["enabled"], fields["expires"] = encode(next.Enabled), encode(next.Expires.UTC().Format(time.RFC3339))
	put(fields, "preferred_languages", next.Languages)
	for name, list := range next.lists() {
		if len(*list) == 0 {
			delete(fields, name)
			continue
		}
		fields[name] = encode(*list)
	}
	return c.session.JSON(ctx, http.MethodPut, securityTxtPath(zoneID), nil, fields, nil)
}

// DeleteSecurityTxt removes the zone's security.txt. One that is gone already is no failure.
func (c *Client) DeleteSecurityTxt(ctx context.Context, zoneID string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, securityTxtPath(zoneID), nil, nil, nil))
}

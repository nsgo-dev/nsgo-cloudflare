package access

import (
	"context"
	"net/http"
)

// Organization is what an account's Access has once. Setting one up takes a plan, which is chosen in Cloudflare's dashboard.
type Organization struct {
	// Name is what the login page calls the organization.
	Name string
	// Domain is where people sign in, such as "acme.cloudflareaccess.com".
	Domain string
	// Session is how long a sign-in at the login page lasts before an application asks for another, from "15m" to "730h", empty for Cloudflare's default of a day.
	Session   string
	LoginPage LoginPage
	fields    fields
}

// LoginPage is how the page people sign in at looks.
type LoginPage struct {
	Header, Footer string
	// Logo is the address of a picture.
	Logo string
	// Background and Text are colours such as "#1f2937", empty for Cloudflare's.
	Background, Text string
}

// Callback is the address a login method's provider sends people back to, which has to be registered there. It is empty without a Domain.
func (o Organization) Callback() string {
	if o.Domain == "" {
		return ""
	}
	return "https://" + o.Domain + "/cdn-cgi/access/callback"
}

// Settings returns what Organization has no field for, such as when an unused seat is freed, by name. UpdateOrganization keeps them.
func (o Organization) Settings() []Setting {
	return o.fields.settings("name", "auth_domain", "session_duration", "login_design", "created_at", "updated_at")
}

func organizationOf(f fields) Organization {
	o := Organization{fields: f}
	f.get("name", &o.Name)
	f.get("auth_domain", &o.Domain)
	f.get("session_duration", &o.Session)
	var design fields
	f.get("login_design", &design)
	for name, v := range o.LoginPage.parts() {
		design.get(name, v)
	}
	return o
}

// parts are the fields of l by Cloudflare's names.
func (l *LoginPage) parts() map[string]*string {
	return map[string]*string{"header_text": &l.Header, "footer_text": &l.Footer, "logo_path": &l.Logo, "background_color": &l.Background, "text_color": &l.Text}
}

func (o Organization) body() fields {
	f := o.fields.writable("created_at", "updated_at", "trusted_accounts")
	f.setOrDrop("name", o.Name)
	f.setOrDrop("session_duration", o.Session)
	var old fields
	f.get("login_design", &old)
	design := old.writable()
	for name, v := range o.LoginPage.parts() {
		// What was never set stays so, and what was cleared is said to be empty.
		if _, was := old[name]; was || *v != "" {
			design.set(name, *v)
		}
	}
	if len(design) > 0 {
		f.set("login_design", design)
	}
	return f
}

// Organization returns the account's Zero Trust organization.
func (c *Client) Organization(ctx context.Context, accountID string) (Organization, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "organizations"), nil, nil, &f); err != nil {
		return Organization{}, err
	}
	return organizationOf(f), nil
}

// UpdateOrganization reads the account's organization again, has change edit all but its Domain and saves the result, so what was changed elsewhere in the meantime stays, as does every setting Organization does not hold. An error of change saves nothing.
func (c *Client) UpdateOrganization(ctx context.Context, accountID string, change func(*Organization) error) (Organization, error) {
	o, err := c.Organization(ctx, accountID)
	if err != nil {
		return Organization{}, err
	}
	if err := change(&o); err != nil {
		return Organization{}, err
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "organizations"), nil, o.body(), &f); err != nil {
		return Organization{}, err
	}
	return organizationOf(f), nil
}

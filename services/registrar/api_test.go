package registrar_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const registrations = "/accounts/{account}/registrar/registrations"

func TestClient(t *testing.T) {
	c := registrar.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	list, err := c.List(ctx, cftest.AccountID)
	if err != nil || len(list) != 6 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if !slices.IsSortedFunc(list, func(a, b registrar.Domain) int { return a.Expires.Compare(b.Expires) }) {
		t.Errorf("the list is not in the order the domains expire: %+v", list)
	}
	d, err := c.Get(ctx, cftest.AccountID, "example.com")
	if err != nil || d.Status != registrar.Active || !d.AutoRenew || !d.Locked || !d.Private || d.Registered.IsZero() || !d.Expires.After(time.Now()) {
		t.Fatalf("Get = %+v, %v", d, err)
	}
	if d, err = c.SetAutoRenew(ctx, cftest.AccountID, "example.com", false); err != nil || d.AutoRenew || d.Name != "example.com" {
		t.Fatalf("SetAutoRenew = %+v, %v", d, err)
	}
	if _, err := c.Get(ctx, cftest.AccountID, "missing.example"); session.KindOf(err) != session.KindNotFound || !strings.Contains(session.Message(err), "Domain not found") {
		t.Fatalf("Get of a domain that is not there: %v", err)
	}
}

// TestPages reads every page: a domain left out would expire unseen.
func TestPages(t *testing.T) {
	s := cftest.Demo()
	all := make([]map[string]any, 120)
	for i := range all {
		all[i] = map[string]any{"domain_name": strings.Repeat("a", i+1) + ".example", "status": "active"}
	}
	s.Handle("GET "+registrations, func(r *cftest.Request) cftest.Response { return cftest.Page(r, all) })
	if list, err := registrar.NewClient(s.Session()).List(t.Context(), cftest.AccountID); err != nil || len(list) != len(all) {
		t.Fatalf("List has %d of %d, %v", len(list), len(all), err)
	}
}

// TestContacts merges the roles one contact has, and leaves out those nobody has.
func TestContacts(t *testing.T) {
	s := cftest.Demo()
	c := registrar.NewClient(s.Session())
	list, err := c.Contacts(t.Context(), cftest.AccountID, "example.com")
	if err != nil || len(list) != 2 || !slices.Equal(list[0].Roles, []registrar.Role{registrar.Registrant, registrar.Administrator, registrar.Billing}) || list[0].Organization != "Acme Labs" || list[0].Country != "US" || list[1].Name != "Lee Park" {
		t.Fatalf("Contacts = %+v, %v", list, err)
	}
	s.Handle("GET "+registrations+"/{domain}/contacts", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"contacts": map[string]any{}})
	})
	if list, err = c.Contacts(t.Context(), cftest.AccountID, "example.com"); err != nil || len(list) != 0 {
		t.Fatalf("Contacts = %+v, %v", list, err)
	}
}

// flow is a change to example.com in a state.
func flow(state string, more map[string]any) cftest.Response {
	w := map[string]any{"domain_name": "example.com", "state": state, "completed": state == "succeeded" || state == "failed", "created_at": time.Now().UTC(), "updated_at": time.Now().UTC()}
	for k, v := range more {
		w[k] = v
	}
	return cftest.Result(w)
}

// TestSlowChange waits for a change that takes longer than its request, up to a point, and tells one that failed.
func TestSlowChange(t *testing.T) {
	for state, want := range map[string]func(error) bool{
		"succeeded":   func(err error) bool { return err == nil },
		"in_progress": func(err error) bool { return errors.Is(err, registrar.ErrPending) },
		"failed": func(err error) bool {
			f, ok := errors.AsType[*registrar.Failure](err)
			return ok && f.Code == "registry_error" && err.Error() == "The registry refused the change"
		},
		"action_required": func(err error) bool { return errors.Is(err, registrar.ErrPending) },
	} {
		t.Run(state, func(t *testing.T) {
			s := cftest.Demo()
			sent, asked := 0, 0
			s.Handle("PATCH "+registrations+"/{domain}", func(r *cftest.Request) cftest.Response {
				if sent++; string(r.Body) != `{"auto_renew":false}` {
					t.Errorf("the request was %s", r.Body)
				}
				return flow("in_progress", nil)
			})
			s.Handle("GET "+registrations+"/{domain}/update-status", func(*cftest.Request) cftest.Response {
				if asked++; asked < 3 {
					return flow("in_progress", nil)
				}
				return flow(state, map[string]any{"error": map[string]any{"code": "registry_error", "message": "The registry refused the change"}})
			})
			if _, err := registrar.NewClient(s.Session()).Hurry().SetAutoRenew(t.Context(), cftest.AccountID, "example.com", false); !want(err) {
				t.Errorf("SetAutoRenew: %v", err)
			}
			if sent != 1 || asked < 3 || asked > 6 {
				t.Errorf("sent %d changes and asked %d times", sent, asked)
			}
		})
	}
}

func TestOffers(t *testing.T) {
	s := cftest.Demo()
	c := registrar.NewClient(s.Session())
	list, err := c.Search(t.Context(), cftest.AccountID, "acme shop")
	if err != nil || len(list) < 10 || list[0] != (registrar.Offer{Name: "acmeshop.com", Available: true, Price: "10.46", Renewal: "10.46", Currency: "USD"}) {
		t.Fatalf("Search = %+v, %v", list, err)
	}
	for name, reason := range map[string]registrar.Reason{"example.com": registrar.Taken, "ai.com": registrar.Premium, "acme-shop.lol": registrar.DashboardOnly, "acme-shop.example": registrar.Unsupported} {
		if o, err := c.Check(t.Context(), cftest.AccountID, name); err != nil || len(o) != 1 || o[0].Available || o[0].Reason != reason || o[0].Price != "" {
			t.Errorf("Check(%s) = %+v, %v", name, o, err)
		}
	}
	if o, err := c.Check(t.Context(), cftest.AccountID, "acme-shop.xyz"); err != nil || len(o) != 1 || !o[0].Available || o[0].Price != "2.04" || o[0].Renewal != "11.18" {
		t.Errorf("Check = %+v, %v", o, err)
	}
	if o, err := c.Check(t.Context(), cftest.AccountID, "nothing"); err != nil || len(o) != 0 {
		t.Errorf("Check of no domain = %+v, %v", o, err)
	}
	if o, err := c.Check(t.Context(), cftest.AccountID, "acme-shop.com", "nothing"); err != nil || len(o) != 1 {
		t.Errorf("Check of a domain and none = %+v, %v", o, err)
	}
	if _, err := c.Search(t.Context(), cftest.AccountID, strings.Repeat("a", registrar.MaxQuery+1)); err == nil || !strings.Contains(session.Message(err), "exceeds maximum length") {
		t.Errorf("a query that is too long: %v", err)
	}
	if _, err := c.Check(t.Context(), cftest.AccountID); err == nil || !strings.Contains(session.Message(err), "at least one domain") {
		t.Errorf("a check of nothing: %v", err)
	}
	// A premium domain can be called registrable, and is not sold here.
	s.Handle("POST /accounts/{account}/registrar/domain-check", func(r *cftest.Request) cftest.Response {
		var in struct{ Domains []string }
		if err := json.Unmarshal(r.Body, &in); err != nil || !slices.Equal(in.Domains, []string{"gold.com"}) {
			t.Errorf("the request was %s", r.Body)
		}
		return cftest.Result(map[string]any{"domains": []any{map[string]any{"name": "gold.com", "registrable": true, "tier": "premium", "pricing": map[string]any{"currency": "USD", "registration_cost": "2500.00", "renewal_cost": "2500.00"}}}})
	})
	if o, err := c.Check(t.Context(), cftest.AccountID, "gold.com"); err != nil || len(o) != 1 || o[0].Available || o[0].Reason != registrar.Premium {
		t.Errorf("Check = %+v, %v", o, err)
	}
}

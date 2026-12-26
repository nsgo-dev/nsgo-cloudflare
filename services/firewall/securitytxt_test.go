package firewall_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
)

func securityTxt(t *testing.T, s *cftest.Server, zone string) *firewall.SecurityTxt {
	t.Helper()
	file, err := firewall.NewClient(s.Session()).SecurityTxt(t.Context(), zone)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// TestSecurityTxtClient keeps what it does not know, notices a change made elsewhere, and takes every answer for "none".
func TestSecurityTxtClient(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	was := securityTxt(t, s, cftest.ZoneID)
	if was == nil || !was.Enabled || len(was.Contact) != 2 || was.Languages != "en, ja" || len(was.Policy) != 1 {
		t.Fatalf("SecurityTxt = %+v", was)
	}
	next := *was
	next.Enabled, next.Policy, next.Hiring = false, nil, []string{"https://example.com/jobs"}
	if err := c.SetSecurityTxt(t.Context(), cftest.ZoneID, was, next); err != nil {
		t.Fatal(err)
	}
	if now := securityTxt(t, s, cftest.ZoneID); !now.Same(next) {
		t.Fatalf("saved %+v, want %+v", now, next)
	}
	if err := c.SetSecurityTxt(t.Context(), cftest.ZoneID, was, next); !errors.Is(err, firewall.ErrSecurityTxtChanged) {
		t.Fatalf("a change of an old file = %v", err)
	}
	if err := c.DeleteSecurityTxt(t.Context(), cftest.ZoneID); err != nil {
		t.Fatal(err)
	}
	if now := securityTxt(t, s, cftest.ZoneID); now != nil {
		t.Fatalf("after deleting it: %+v", now)
	}
	path := "GET /zones/{zone}/security-center/securitytxt"
	for name, answer := range map[string]cftest.Response{"nothing": cftest.Result(nil), "refused": cftest.Refuse(404, 10404, "not found")} {
		s.Handle(path, func(*cftest.Request) cftest.Response { return answer })
		if now := securityTxt(t, s, cftest.ZoneID); now != nil {
			t.Errorf("%s: %+v", name, now)
		}
	}
	var sent string
	s.Handle(path, func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"contact": []string{"tel:+1-201-555-0123"}, "expires": "2027-06-01T00:00:00Z", "csaf": []string{"https://example.com/csaf"}})
	})
	s.Handle("PUT /zones/{zone}/security-center/securitytxt", func(r *cftest.Request) cftest.Response {
		sent = string(r.Body)
		return cftest.Result(nil)
	})
	was = securityTxt(t, s, cftest.ZoneID)
	if err := c.SetSecurityTxt(t.Context(), cftest.ZoneID, was, *was); err != nil || !strings.Contains(sent, `"csaf":["https://example.com/csaf"]`) {
		t.Errorf("the field this package does not know: %s, %v", sent, err)
	}
}

func openSecurityTxt(t *testing.T, s *cftest.Server, zone string, width core.Points) *nsgotest.App {
	t.Helper()
	app := startZone(t, s, zone, width, false)
	app.WaitFor("id:more", wait)
	app.Press("id:more")
	app.WaitFor("id:open-security-txt", wait)
	app.Press("id:open-security-txt")
	return app
}

// TestSecurityTxt sets a file up on a phone, turns it off and deletes it.
func TestSecurityTxt(t *testing.T) {
	s := cftest.Demo()
	app := openSecurityTxt(t, s, otherZone, 360)
	app.WaitFor("id:security-txt-new", wait)
	app.Press("id:security-txt-new")
	app.WaitFor("id:form-contact", wait)
	if app.Enabled("id:security-txt-form-submit") {
		t.Fatal("a file without a contact can be saved")
	}
	app.Type("id:form-contact", "http://example.com")
	app.Submit("id:form-contact")
	app.WaitFor("text:/phone number with its country code/", wait)
	app.Press("label:Remove http://example.com")
	app.Type("id:form-contact", "security@example.com, +1 201 555 0123")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:security-txt-form-submit") })
	app.Press("id:security-txt-form-submit")
	app.WaitForGone("id:security-txt-form", wait)
	app.WaitFor("text:mailto:security@example.com", wait)
	file := securityTxt(t, s, otherZone)
	if !file.Enabled || !slices.Equal(file.Contact, []string{"mailto:security@example.com", "tel:+1-201-555-0123"}) || file.Expires.IsZero() {
		t.Fatalf("saved %+v", file)
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:security-txt-on") })
	app.Press("id:security-txt-on")
	app.WaitUntil(wait, func() bool { return !securityTxt(t, s, otherZone).Enabled })
	app.Press("id:security-txt >> id:more")
	app.WaitFor("id:security-txt-delete", wait)
	app.Press("id:security-txt-delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:no-security-txt", wait)
	if file := securityTxt(t, s, otherZone); file != nil {
		t.Errorf("the file is still there: %+v", file)
	}
}

// TestSecurityTxtTyped asks before it closes on a new file that has something other than a contact.
func TestSecurityTxtTyped(t *testing.T) {
	app := openSecurityTxt(t, cftest.Demo(), otherZone, 1000)
	app.WaitFor("id:security-txt-new", wait)
	app.Press("id:security-txt-new")
	app.WaitFor("id:form-languages", wait)
	app.Type("id:form-languages", "en")
	app.Press("id:security-txt-form-cancel")
	app.WaitFor("id:confirm-action", wait)
}

// TestSecurityTxtStale says that the file was changed elsewhere, and what Cloudflare refuses, in the dialog.
func TestSecurityTxtStale(t *testing.T) {
	s := cftest.Demo()
	app := openSecurityTxt(t, s, cftest.ZoneID, 1000)
	app.WaitFor("id:security-txt-edit", wait)
	app.WaitFor("text:https://example.com/disclosure", wait)
	was := securityTxt(t, s, cftest.ZoneID)
	next := *was
	next.Languages = "de"
	if err := firewall.NewClient(s.Session()).SetSecurityTxt(t.Context(), cftest.ZoneID, was, next); err != nil {
		t.Fatal(err)
	}
	app.Press("id:security-txt-edit")
	app.WaitFor("id:form-languages", wait)
	app.Type("id:form-languages", ", fr")
	app.Press("id:security-txt-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	if now := securityTxt(t, s, cftest.ZoneID); now.Languages != "de" {
		t.Errorf("the other change is lost: %q", now.Languages)
	}
	s.Handle("PUT /zones/{zone}/security-center/securitytxt", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(400, 10400, "security.txt is larger than 2048 bytes")
	})
	app.Press("id:security-txt-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:form-languages", wait)
	// Closing may load the file again by itself.
	app.WaitUntil(wait, func() bool { return app.Enabled("id:security-txt >> id:refresh") })
	app.Press("id:security-txt >> id:refresh")
	app.WaitFor("text:de", wait)
	app.Press("id:security-txt-edit")
	app.WaitFor("id:form-languages", wait)
	app.Type("id:form-languages", ", fr")
	app.Press("id:security-txt-form-submit")
	app.WaitFor("text:/larger than 2048 bytes/", wait)
}

func TestLookSecurityTxt(t *testing.T) {
	for name, width := range map[string]core.Points{"": 1000, "phone-": 360} {
		t.Run(name, func(t *testing.T) {
			app := openSecurityTxt(t, cftest.Demo(), cftest.ZoneID, width)
			app.WaitFor("text:https://example.com/disclosure", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "security-txt")
			app.Press("id:security-txt-edit")
			app.WaitFor("id:form-contact", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "security-txt-edit")
		})
	}
}

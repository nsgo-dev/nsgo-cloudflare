package zones_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
)

// TestOriginClient makes certificates whose keys belong to them, while Cloudflare gets the signing request alone.
func TestOriginClient(t *testing.T) {
	s := cftest.Demo()
	c, ctx := zones.NewClient(s.Session()), t.Context()
	list, err := c.OriginCertificates(ctx, cftest.ZoneID)
	if err != nil || len(list) != 2 || list[0].Key != zones.KeyECDSA || !list[0].Expires.Before(list[1].Expires) {
		t.Fatalf("OriginCertificates = %+v, %v", list, err)
	}
	var bodies strings.Builder
	watched := gate{RoundTripper: s, hold: func(r *http.Request) bool {
		if r.Body != nil {
			body, _ := io.ReadAll(r.Body)
			bodies.Write(body)
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		return false
	}}.session()
	for _, kind := range []string{zones.KeyRSA, zones.KeyECDSA} {
		hosts := []string{"example.com", "*.example.com"}
		made, key, err := zones.NewClient(watched).CreateOriginCertificate(ctx, hosts, kind, 90)
		if err != nil {
			t.Fatal(err)
		}
		pair, err := tls.X509KeyPair([]byte(made.PEM), []byte(key))
		if err != nil {
			t.Fatalf("%s: a server cannot take the pair: %v", kind, err)
		}
		switch k := pair.PrivateKey.(type) {
		case *rsa.PrivateKey:
			if kind != zones.KeyRSA || k.N.BitLen() != 2048 {
				t.Errorf("%s made an RSA key of %d bits", kind, k.N.BitLen())
			}
		case *ecdsa.PrivateKey:
			if kind != zones.KeyECDSA || k.Curve.Params().BitSize != 256 {
				t.Errorf("%s made a key on %s", kind, k.Curve.Params().Name)
			}
		}
		if days := time.Until(made.Expires).Hours() / 24; days < 89 || days > 90 || !slices.Equal(made.Hosts, hosts) || made.Key != kind {
			t.Errorf("made %+v", made)
		}
		block, _ := pem.Decode([]byte(key))
		if secret, _ := x509.MarshalPKCS8PrivateKey(pair.PrivateKey); block.Type != "PRIVATE KEY" || !slices.Equal(secret, block.Bytes) {
			t.Errorf("the key comes as %q", block.Type)
		}
		if err := c.RevokeOriginCertificate(ctx, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if sent := bodies.String(); strings.Contains(sent, "PRIVATE KEY") || strings.Count(sent, "BEGIN CERTIFICATE REQUEST") != 2 {
		t.Errorf("Cloudflare was sent %s", sent)
	}
	if _, key, err := c.CreateOriginCertificate(ctx, []string{"example.org"}, zones.KeyECDSA, 90); err == nil || !strings.Contains(err.Error(), "not part of your account") || strings.Contains(err.Error(), "KEY") || key != "" {
		t.Errorf("another's domain gives %q, %v", key, err)
	}
	if list, err := c.OriginCertificates(ctx, cftest.ZoneID); err != nil || len(list) != 2 {
		t.Errorf("after revoking there are %+v, %v", list, err)
	}
}

// TestOriginExpiry reads when a certificate ends from the field beside it when the certificate itself cannot be read, and lives with neither.
func TestOriginExpiry(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /certificates", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{
			{"id": "1", "certificate": "", "hostnames": []string{"a.example.com"}, "expires_on": "2030-01-02 03:04:05 +0000 UTC", "request_type": "origin-rsa"},
			{"id": "2", "certificate": "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----", "hostnames": []string{"b.example.com"}, "expires_on": "2031-01-02T03:04:05Z", "request_type": "origin-ecc"},
			{"id": "3", "certificate": nil, "hostnames": nil, "expires_on": "some day", "request_type": "keyless-certificate"},
		})
	})
	list, err := zones.NewClient(s.Session()).OriginCertificates(t.Context(), cftest.ZoneID)
	if err != nil || len(list) != 3 {
		t.Fatalf("OriginCertificates = %+v, %v", list, err)
	}
	for id, year := range map[string]int{"1": 2030, "2": 2031, "3": 1} {
		i := slices.IndexFunc(list, func(c zones.OriginCertificate) bool { return c.ID == id })
		if got := list[i].Expires.Year(); got != year {
			t.Errorf("%s ends in %d, not %d", id, got, year)
		}
	}
	app := origin(t, s, 360)
	app.WaitFor("id:origin-3", 5*time.Second)
	app.Press("id:origin-3")
	app.WaitFor("id:origin >> text:Keyless SSL", 5*time.Second)
}

// origin shows the SSL page of the demo's first website.
func origin(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := show(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID}, width, nsgotest.Size(width, 1500))
	app.WaitFor("id:create-origin", 5*time.Second)
	return app
}

// TestOriginCreate makes a certificate for a host typed and not entered, after a refusal, and shows its key until the user has it.
func TestOriginCreate(t *testing.T) {
	s := cftest.Demo()
	app := origin(t, s, 360)
	app.WaitFor("text:/^in 1[12] days/", 5*time.Second)
	app.Press("id:create-origin")
	app.WaitFor("id:origin-form >> text:*.example.com >> nth=0", 5*time.Second)
	fits(t, app, "id:origin-form", 360)
	app.Type("id:origin-hosts", "shop.example.org")
	app.Press("id:origin-form-submit")
	app.WaitFor("text:/Failed to validate requested hostname shop.example.org/", 5*time.Second)
	app.Clear("id:origin-hosts")
	app.Type("id:origin-hosts", "HTTPS://Shop.example.com/cart")
	app.Press("id:origin-key")
	app.Press("text:ECDSA P-256")
	app.Press("id:origin-days")
	app.Press("text:90 days")
	app.Press("id:origin-form-submit")
	app.WaitFor("id:origin-made", 5*time.Second)
	fits(t, app, "id:origin-made", 360)
	dir := t.TempDir()
	app.SaveFile = func(f nsgotest.FileSave) string { return filepath.Join(dir, f.Name) }
	app.Press("id:save-made-certificate")
	app.Press("id:save-made-key")
	app.Press("id:copy-key")
	certificate, err := os.ReadFile(filepath.Join(dir, "example.com.pem"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(filepath.Join(dir, "example.com.key"))
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(certificate, key)
	if err != nil {
		t.Fatalf("what is saved is no pair: %v", err)
	}
	if want := []string{"example.com", "*.example.com", "shop.example.com"}; !slices.Equal(pair.Leaf.DNSNames, want) {
		t.Errorf("the certificate is for %q", pair.Leaf.DNSNames)
	}
	if app.Clipboard != string(key) {
		t.Error("the copied key is another")
	}
	app.Key("escape")
	if !app.Exists("id:origin-made") {
		t.Fatal("Escape loses the key")
	}
	app.Press("id:origin-done")
	app.WaitForGone("id:origin-made", 5*time.Second)
	app.WaitFor("id:origin-certificates >> text:shop.example.com", 5*time.Second)
	if app.Exists("text:PRIVATE KEY") {
		t.Error("the key is still there")
	}
}

// TestOriginHosts holds what no certificate can be for, and says what it can.
func TestOriginHosts(t *testing.T) {
	s := cftest.Demo()
	app := origin(t, s, 900)
	app.Press("id:create-origin")
	app.WaitFor("id:origin-form", 5*time.Second)
	for _, host := range []string{"192.0.2.1", "*.com", "*.*.example.com", "localhost"} {
		app.Type("id:origin-hosts", host)
		if app.Enabled("id:origin-form-submit") {
			t.Errorf("a certificate for %s can be asked for", host)
		}
		app.Clear("id:origin-hosts")
	}
	if !app.Enabled("id:origin-form-submit") || app.Exists("text:Up to 200 names") {
		t.Error("the hosts of the website cannot be asked for")
	}
	app.Type("id:origin-hosts", "localhost,")
	app.WaitFor("text:Up to 200 names", 5*time.Second)
}

// TestOriginLate closes the form while Cloudflare signs: the key still shows, or nobody would have it.
func TestOriginLate(t *testing.T) {
	s := cftest.Demo()
	g := gate{RoundTripper: s, hold: func(r *http.Request) bool { return r.Method == http.MethodPost }, open: make(chan struct{})}
	app := show(t, zones.SSL{Session: g.session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}, 900, nsgotest.Size(900, 1500))
	app.WaitFor("id:create-origin", 5*time.Second)
	app.Press("id:create-origin")
	app.Press("id:origin-form-submit")
	app.Press("id:origin-form-cancel")
	app.WaitForGone("id:origin-form", 5*time.Second)
	close(g.open)
	app.WaitFor("id:origin-made", 5*time.Second)
	app.Press("id:origin-done")
	app.WaitForGone("id:origin-made", 5*time.Second)
}

// TestOriginHeld has a console ask before it shows something else in place of a key nobody has yet.
func TestOriginHeld(t *testing.T) {
	holds := &kit.Holds{}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.HoldsKey.Provide(cx, holds)
		return zones.SSL{Session: cftest.Demo().Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
	}, nsgotest.Size(900, 1500))
	app.WaitFor("id:create-origin", 5*time.Second)
	app.Press("id:create-origin")
	if holds.Any() {
		t.Error("a certificate not made yet is held")
	}
	app.Press("id:origin-form-submit")
	app.WaitFor("id:origin-made", 5*time.Second)
	if !holds.Any() {
		t.Error("leaving loses the key unasked")
	}
	app.Press("id:origin-done")
	app.WaitForGone("id:origin-made", 5*time.Second)
	if holds.Any() {
		t.Error("the key is held after the user has it")
	}
}

// TestOriginWidth gives a certificate's lines of 64 characters their room on a desktop.
func TestOriginWidth(t *testing.T) {
	app := origin(t, cftest.Demo(), 900)
	app.WaitFor("id:origin-certificates >> text:api.example.com", 5*time.Second)
	app.Press("id:origin-certificates >> text:api.example.com")
	app.WaitFor("id:origin >> text:ECDSA", 5*time.Second)
	app.Settle()
	if got := app.Find("id:origin").Bounds().Size.Width; got != 560 {
		t.Errorf("the dialog is %v wide", got)
	}
}

// TestOriginRevoke asks first, says what Cloudflare said, and takes the certificate off the list.
func TestOriginRevoke(t *testing.T) {
	s := cftest.Demo()
	app := origin(t, s, 360)
	app.WaitFor("id:origin-certificates >> text:api.example.com", 5*time.Second)
	app.Press("id:origin-certificates >> text:api.example.com")
	app.WaitFor("id:origin >> text:ECDSA", 5*time.Second)
	fits(t, app, "id:origin", 360)
	if app.Find("id:save-origin-pem").Props.Label != "Save Certificate as a file" {
		t.Errorf("the button to save reads %q", app.Find("id:save-origin-pem").Props.Label)
	}
	refused := true
	s.Handle("DELETE /certificates/{certificate}", func(*cftest.Request) cftest.Response {
		if refused {
			return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
		}
		return cftest.Refuse(http.StatusNotFound, 1004, "Certificate not found")
	})
	app.Press("id:revoke-origin")
	app.WaitFor("id:confirm >> text:Full (strict)", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", 5*time.Second)
	refused = false
	s.Handle("GET /certificates", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", 5*time.Second)
	app.WaitForGone("id:origin-certificates >> text:api.example.com", 5*time.Second)
}

// TestOriginRefused says why the certificates cannot be read, while the page's settings can.
func TestOriginRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /certificates", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app := origin(t, s, 360)
	app.WaitFor("id:origin-certificates >> id:failure", 5*time.Second)
	if !app.Exists("text:Universal · until") {
		t.Error("the edge certificates went too")
	}
}

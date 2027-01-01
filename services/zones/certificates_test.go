package zones_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// otherZone is not the demo's first website, which is the one with a paid plan.
const otherZone = "9a7806061c88ada191ed06f989cc3dac"

// hear returns a session of s that writes what it sends to body.
func hear(s *cftest.Server, body *strings.Builder) *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: heard{s, body}}})
}

type heard struct {
	http.RoundTripper
	body *strings.Builder
}

func (h heard) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		text, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		h.body.Write(text)
		r.Body = io.NopCloser(strings.NewReader(string(text)))
	}
	return h.RoundTripper.RoundTrip(r)
}

// TestClientCertificates makes one whose key stays here, revokes it and restores it.
func TestClientCertificates(t *testing.T) {
	var sent strings.Builder
	c, ctx := zones.NewClient(hear(cftest.Demo(), &sent)), t.Context()
	list, err := c.ClientCertificates(ctx, cftest.ZoneID)
	if err != nil || len(list) != 3 || list[0].Name != "build-agent" || list[2].Status != zones.ClientRevoked || list[0].Expires.IsZero() {
		t.Fatalf("ClientCertificates = %+v, %v", list, err)
	}
	made, key, err := c.CreateClientCertificate(ctx, cftest.ZoneID, "kiosk", zones.KeyECDSA, 90)
	if err != nil || made.Name != "kiosk" || made.Status != zones.ClientActive {
		t.Fatalf("CreateClientCertificate = %+v, %v", made, err)
	}
	if days := time.Until(made.Expires).Hours() / 24; days < 89 || days > 90 {
		t.Errorf("it is good for %v days", days)
	}
	if _, err := tls.X509KeyPair([]byte(made.PEM), []byte(key)); err != nil {
		t.Errorf("the key is another: %v", err)
	}
	if strings.Contains(sent.String(), "PRIVATE KEY") {
		t.Error("the key was sent")
	}
	status := func() string {
		list, err := c.ClientCertificates(ctx, cftest.ZoneID)
		if err != nil {
			t.Fatal(err)
		}
		return list[slices.IndexFunc(list, func(c zones.ClientCertificate) bool { return c.ID == made.ID })].Status
	}
	if err := c.RevokeClientCertificate(ctx, cftest.ZoneID, made.ID); err != nil || status() != zones.ClientRevoked {
		t.Errorf("revoked it is %s, %v", status(), err)
	}
	if err := c.RestoreClientCertificate(ctx, cftest.ZoneID, made.ID); err != nil || status() != zones.ClientActive {
		t.Errorf("restored it is %s, %v", status(), err)
	}
	add := func(host string) func([]string) ([]string, error) {
		return func(now []string) ([]string, error) { return append(slices.Clone(now), host), nil }
	}
	if hosts, err := c.SetClientHosts(ctx, cftest.ZoneID, add("shop.example.com")); err != nil || !slices.Equal(hosts, []string{"api.example.com", "shop.example.com"}) {
		t.Errorf("SetClientHosts = %v, %v", hosts, err)
	}
	if _, err := c.SetClientHosts(ctx, cftest.ZoneID, add("shop.example.org")); err == nil {
		t.Error("another's host is taken")
	}
	stop := errors.New("stop")
	if _, err := c.SetClientHosts(ctx, cftest.ZoneID, func([]string) ([]string, error) { return nil, stop }); !errors.Is(err, stop) {
		t.Errorf("SetClientHosts = %v", err)
	}
	if hosts, err := c.ClientHosts(ctx, otherZone); err != nil || len(hosts) != 0 {
		t.Errorf("null is %v, %v", hosts, err)
	}
}

func ssl(t *testing.T, s *cftest.Server, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	app := show(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID}, width, append([]nsgotest.Option{nsgotest.Size(width, 2400)}, options...)...)
	app.WaitFor("id:create-client", 5*time.Second)
	app.WaitFor("id:client-certificates >> text:build-agent", 5*time.Second)
	return app
}

// TestClientView makes a certificate, shows its key once, revokes it after a question and restores it.
func TestClientView(t *testing.T) {
	s := cftest.Demo()
	app := ssl(t, s, 360)
	app.Press("id:create-client")
	app.WaitFor("id:client-form", 5*time.Second)
	if app.Enabled("id:client-form-submit") {
		t.Error("a certificate for nobody can be made")
	}
	fits(t, app, "id:client-form", 360)
	app.Type("id:client-name", "Front desk")
	app.Press("id:client-form-submit")
	app.WaitFor("id:client-made", 5*time.Second)
	fits(t, app, "id:client-made", 360)
	dir := t.TempDir()
	app.SaveFile = func(f nsgotest.FileSave) string { return filepath.Join(dir, f.Name) }
	app.Press("id:save-made-key")
	if key, err := os.ReadFile(filepath.Join(dir, "Front desk.key")); err != nil || !strings.Contains(string(key), "PRIVATE KEY") {
		t.Errorf("the key is saved as %q, %v", key, err)
	}
	app.Key("escape")
	app.Press("id:client-done")
	app.WaitForGone("id:client-made", 5*time.Second)
	app.WaitFor("id:client-certificates >> text:Front desk", 5*time.Second)
	app.Press("id:client-certificates >> text:Front desk")
	app.WaitFor("id:revoke-client", 5*time.Second)
	fits(t, app, "id:client", 360)
	app.Press("id:revoke-client")
	app.WaitFor("id:confirm >> text:/check for revoked ones/", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return len(app.Query("id:client-certificates >> text:Revoked")) == 2 })
	app.Press("id:client-certificates >> text:Front desk")
	app.WaitFor("id:restore-client", 5*time.Second)
	app.Press("id:restore-client")
	app.WaitForGone("id:client", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return len(app.Query("id:client-certificates >> text:Revoked")) == 1 })
}

// TestClientHostsView changes the hosts that ask for a certificate, and not over a change made elsewhere.
func TestClientHostsView(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	app := ssl(t, s, 900)
	app.WaitFor("id:client-hosts >> text:api.example.com", 5*time.Second)
	app.Press("id:client-hosts")
	app.WaitFor("id:client-hosts-form", 5*time.Second)
	app.Type("id:client-hosts-tags", "shop.example.org,")
	app.WaitFor("text:/^Names of this website/", 5*time.Second)
	if app.Enabled("id:client-hosts-form-submit") {
		t.Error("another website's host can ask")
	}
	app.Press("label:Remove shop.example.org")
	app.Type("id:client-hosts-tags", "shop.example.com")
	if _, err := c.SetClientHosts(t.Context(), cftest.ZoneID, func([]string) ([]string, error) { return []string{"www.example.com"}, nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("id:client-hosts-form-submit")
	app.WaitFor("text:/changed elsewhere/", 5*time.Second)
	app.Press("id:client-hosts-form-cancel")
	app.WaitForGone("id:client-hosts-form", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:client-hosts >> text:www.example.com", 5*time.Second)
	app.Press("id:client-hosts")
	app.WaitFor("id:client-hosts-form", 5*time.Second)
	app.Type("id:client-hosts-tags", "shop.example.com")
	app.Press("id:client-hosts-form-submit")
	app.WaitForGone("id:client-hosts-form", 5*time.Second)
	app.WaitFor("id:client-hosts >> text:www.example.com, shop.example.com", 5*time.Second)
}

// TestClientHostsKept adds a host beside one that this check would not take.
func TestClientHostsKept(t *testing.T) {
	s := cftest.Demo()
	hosts := []string{"*.example.com"}
	s.Handle("GET /zones/{zone}/certificate_authorities/hostname_associations", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"hostnames": hosts})
	})
	s.Handle("PUT /zones/{zone}/certificate_authorities/hostname_associations", func(r *cftest.Request) cftest.Response {
		var in struct{ Hostnames []string }
		r.Decode(&in)
		hosts = in.Hostnames
		return cftest.Result(map[string]any{"hostnames": hosts})
	})
	app := ssl(t, s, 900)
	app.WaitFor("id:client-hosts >> text:*.example.com", 5*time.Second)
	app.Press("id:client-hosts")
	app.WaitFor("id:client-hosts-form", 5*time.Second)
	app.Type("id:client-hosts-tags", "shop.example.com")
	app.Press("id:client-hosts-form-submit")
	app.WaitForGone("id:client-hosts-form", 5*time.Second)
	if !slices.Equal(hosts, []string{"*.example.com", "shop.example.com"}) {
		t.Errorf("saved %v", hosts)
	}
}

// business puts the demo's first website on the Business plan, which takes certificates of one's own.
func business(s *cftest.Server) {
	s.Handle("GET /zones/{zone}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": r.PathValue("zone"), "name": "example.com", "status": "active", "plan": map[string]any{"name": "Business Website"}})
	})
}

// issued is a certificate for host that signs itself and ends after days, with its key as OpenSSL writes one.
func issued(t *testing.T, host string, days int) (certificate, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{Organization: []string{"Acme Labs"}, CommonName: host}, DNSNames: []string{host}, NotBefore: time.Now(), NotAfter: time.Now().AddDate(0, 0, days)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	curve, err := asn1.Marshal(asn1.ObjectIdentifier{1, 2, 840, 10045, 3, 1, 7})
	if err != nil {
		t.Fatal(err)
	}
	text := func(kind string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	return text("CERTIFICATE", der), text("EC PARAMETERS", curve) + text("EC PRIVATE KEY", secret)
}

// TestCustomCertificates uploads one without the curve OpenSSL writes before its key, replaces and deletes it, and keeps back a key that is not its own.
func TestCustomCertificates(t *testing.T) {
	s := cftest.Demo()
	business(s)
	var sent strings.Builder
	c, ctx := zones.NewClient(hear(s, &sent)), t.Context()
	certificate, key := issued(t, "www.example.com", 60)
	_, other := issued(t, "www.example.com", 60)
	if _, err := c.UploadCertificate(ctx, cftest.ZoneID, "", certificate, other, zones.BundleAsIs); err == nil || strings.Contains(err.Error(), "BEGIN") || sent.Len() > 0 {
		t.Fatalf("another key gives %v", err)
	}
	if _, err := c.UploadCertificate(ctx, cftest.ZoneID, "", certificate, key, zones.BundleCompatible); err == nil || strings.Contains(err.Error(), "PRIVATE KEY") {
		t.Errorf("one nobody trusts gives %v", err)
	}
	made, err := c.UploadCertificate(ctx, cftest.ZoneID, "", certificate, key, zones.BundleAsIs)
	if err != nil || made.ID == "" || !slices.Equal(made.Hosts, []string{"www.example.com"}) || made.Issuer != "Acme Labs" {
		t.Fatalf("UploadCertificate = %+v, %v", made, err)
	}
	if text := sent.String(); strings.Contains(text, "EC PARAMETERS") || !strings.Contains(text, `"type":"sni_custom"`) {
		t.Errorf("sent %s", text)
	}
	// A chain goes out whole only where it is served as uploaded.
	above, _ := issued(t, "ca.example.com", 60)
	for bundle, want := range map[string]int{zones.BundleAsIs: 2, zones.BundleModern: 1, zones.BundleCompatible: 1} {
		sent.Reset()
		_, _ = c.UploadCertificate(ctx, cftest.ZoneID, made.ID, certificate+above, key, bundle)
		if n := strings.Count(sent.String(), "BEGIN CERTIFICATE"); n != want {
			t.Errorf("%s sent %d certificates, want %d", bundle, n, want)
		}
	}
	certificate, key = issued(t, "shop.example.com", 90)
	if made, err = c.UploadCertificate(ctx, cftest.ZoneID, made.ID, certificate, key, zones.BundleAsIs); err != nil || made.Hosts[0] != "shop.example.com" {
		t.Errorf("replaced it is %+v, %v", made, err)
	}
	if list, err := c.CustomCertificates(ctx, cftest.ZoneID); err != nil || len(list) != 1 {
		t.Errorf("CustomCertificates = %+v, %v", list, err)
	}
	for range 2 {
		if err := c.DeleteCustomCertificate(ctx, cftest.ZoneID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCustomView uploads a certificate from its file and its key from the clipboard, and deletes it.
func TestCustomView(t *testing.T) {
	s := cftest.Demo()
	app := ssl(t, s, 360)
	app.Press("id:upload-certificate")
	app.WaitFor("id:custom-form", 5*time.Second)
	fits(t, app, "id:custom-form", 360)
	certificate, key := issued(t, "www.example.com", 60)
	old, _ := issued(t, "www.example.com", 9)
	app.Type("id:custom-pem", old)
	app.WaitFor("text:/valid for 14 more days/", 5*time.Second)
	app.Clear("id:custom-pem")
	file := filepath.Join(t.TempDir(), "www.pem")
	if err := os.WriteFile(file, []byte(certificate), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Name: "www.pem", Path: file}} }
	app.Press("id:custom-pem-file")
	app.WaitUntil(5*time.Second, func() bool { return strings.Contains(app.Find("id:custom-pem").Text, "BEGIN CERTIFICATE") })
	app.Type("id:custom-key", "nothing")
	app.WaitFor("text:/^Not the key of this certificate/", 5*time.Second)
	if app.Enabled("id:custom-form-submit") {
		t.Error("a certificate without its key can be sent")
	}
	app.Clear("id:custom-key")
	app.Type("id:custom-key", key)
	app.Press("id:custom-bundle")
	app.Press("role:option Served as uploaded")
	app.Press("id:custom-form-submit")
	app.WaitFor("text:/maximum number of custom certificates/", 5*time.Second)
	business(s)
	app.Press("id:custom-form-submit")
	app.WaitForGone("id:custom-form", 5*time.Second)
	app.WaitFor("id:custom-certificates >> text:www.example.com", 5*time.Second)
	app.Press("id:custom-certificates >> text:www.example.com")
	app.WaitFor("id:replace-certificate", 5*time.Second)
	app.Press("id:replace-certificate")
	app.WaitFor("id:custom-form", 5*time.Second)
	if app.Find("id:custom-key").Text != "" {
		t.Error("the key outlives its dialog")
	}
	app.Press("id:custom-form-cancel")
	app.WaitForGone("id:custom-form", 5*time.Second)
	app.Press("id:custom-certificates >> text:www.example.com")
	app.WaitFor("id:delete-certificate", 5*time.Second)
	app.Press("id:delete-certificate")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:custom-certificates >> text:www.example.com", 5*time.Second)
}

// TestAdvanced leads to the dashboard, which takes the order, and leaves out uploads for the plans without them.
func TestAdvanced(t *testing.T) {
	app := ssl(t, cftest.Demo(), 900)
	app.Press("id:order-advanced")
	if len(app.OpenedURLs) != 1 || !strings.HasSuffix(app.OpenedURLs[0], "/example.com/ssl-tls/edge-certificates") {
		t.Errorf("opened %v", app.OpenedURLs)
	}
	app = show(t, zones.SSL{Session: cftest.Demo().Session(), ZoneID: cftest.ZoneID, NoUploads: true}, 900, nsgotest.Size(900, 2400))
	app.WaitFor("id:create-client", 5*time.Second)
	if app.Exists("id:upload-certificate") || app.Exists("id:order-advanced") {
		t.Error("it offers what the plan does not have, or leads nowhere")
	}
}

// TestCertificatesPhone has the new sections and dialogs in Chinese within a phone's width, every control with a name.
func TestCertificatesPhone(t *testing.T) {
	app := ssl(t, cftest.Demo(), 360, nsgotest.Locale("zh-CN"))
	fits(t, app, "id:client-certificates", 360)
	for button, dialog := range map[string][]string{"create-client": {"client-form", "client-name", "client-key", "client-days"}, "upload-certificate": {"custom-form", "custom-pem", "custom-pem-file", "custom-key", "custom-key-file", "custom-bundle"}, "client-hosts": {"client-hosts-form"}} {
		app.Press("id:" + button)
		app.WaitFor("id:"+dialog[0], 5*time.Second)
		app.Advance(time.Second)
		fits(t, app, "id:"+dialog[0], 360)
		for _, id := range dialog[1:] {
			if app.Find("id:"+id).Props.Label == "" {
				t.Errorf("%s has no name", id)
			}
		}
		app.Press("id:" + dialog[0] + "-cancel")
		app.WaitForGone("id:"+dialog[0], 5*time.Second)
	}
}

// TestLookCertificates saves how clients' certificates and one's own look.
func TestLookCertificates(t *testing.T) {
	for width, name := range map[core.Points]string{940: "", 360: "phone-"} {
		s := cftest.Demo()
		business(s)
		certificate, key := issued(t, "www.example.com", 60)
		if _, err := zones.NewClient(s.Session()).UploadCertificate(t.Context(), cftest.ZoneID, "", certificate, key, zones.BundleAsIs); err != nil {
			t.Fatal(err)
		}
		options := []nsgotest.Option{nsgotest.Size(width, 900)}
		if width < 400 {
			options = append(options, nsgotest.Locale("zh-CN"))
		}
		app := show(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID}, width, options...)
		app.WaitFor("id:client-certificates >> text:build-agent", 5*time.Second)
		look := func(picture string) {
			app.Advance(time.Second)
			app.Screenshot(name + picture)
		}
		app.ScrollIntoView("id:upload-certificate")
		look("certificates-custom")
		app.ScrollIntoView("id:create-client")
		look("certificates-client")
		app.Press("id:client-hosts")
		look("client-hosts")
		app.Press("id:client-hosts-form-cancel")
		app.Press("id:client-certificates >> text:build-agent")
		look("client")
		app.Press("id:client-close")
		app.Press("id:create-client")
		app.WaitFor("id:client-form", 5*time.Second)
		app.Type("id:client-name", "front-desk")
		look("client-create")
		app.Press("id:client-form-submit")
		app.WaitFor("id:client-made", 5*time.Second)
		look("client-made")
		app.Press("id:client-done")
		app.WaitForGone("id:client-made", 5*time.Second)
		app.ScrollIntoView("id:upload-certificate")
		app.Press("id:upload-certificate")
		app.WaitFor("id:custom-form", 5*time.Second)
		look("custom-upload")
		app.Press("id:custom-form-cancel")
		app.Press("id:custom-certificates >> text:www.example.com")
		look("custom")
	}
}

package hyperdrive_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive"
)

const bind = "POST /accounts/{account}/hyperdrive/mtls/bind"

// signed makes a certificate that signs itself, and its key.
func signed(t *testing.T, name string, ca bool) (certificate, key string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0), IsCA: ca, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, private.Public(), private)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret}))
}

func TestUploadCheck(t *testing.T) {
	certificate, key := signed(t, "one", true)
	other, otherKey := signed(t, "two", true)
	for name, c := range map[string]struct {
		in   hyperdrive.Upload
		want error
	}{
		"authority":        {hyperdrive.Upload{CA: true, PEM: certificate}, nil},
		"client":           {hyperdrive.Upload{PEM: certificate, Key: key}, nil},
		"client's chain":   {hyperdrive.Upload{PEM: certificate + other, Key: key}, nil},
		"bundle":           {hyperdrive.Upload{CA: true, PEM: certificate + other}, hyperdrive.ErrBundle},
		"nothing":          {hyperdrive.Upload{CA: true}, hyperdrive.ErrCertificate},
		"text":             {hyperdrive.Upload{CA: true, PEM: "certificate"}, hyperdrive.ErrCertificate},
		"key as authority": {hyperdrive.Upload{CA: true, PEM: key}, hyperdrive.ErrCertificate},
		"no key":           {hyperdrive.Upload{PEM: certificate}, hyperdrive.ErrKey},
		"another's key":    {hyperdrive.Upload{PEM: certificate, Key: otherKey}, hyperdrive.ErrKey},
	} {
		if err := c.in.Check(); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// TestUpload uploads certificates, which a configuration takes once they are enabled for Hyperdrive.
func TestUpload(t *testing.T) {
	s := cftest.Demo()
	c, ctx := hyperdrive.NewClient(s.Session()), t.Context()
	certificate, key := signed(t, "Acme Root", true)
	ca, err := c.UploadCertificate(ctx, cftest.AccountID, hyperdrive.Upload{Name: "acme-root", CA: true, PEM: certificate})
	if err != nil || ca.ID == "" || ca.Name != "acme-root" || !ca.CA || ca.Expires.IsZero() {
		t.Fatalf("UploadCertificate = %+v, %v", ca, err)
	}
	client, err := c.UploadCertificate(ctx, cftest.AccountID, hyperdrive.Upload{Name: "acme-client", PEM: certificate, Key: key})
	if err != nil || client.CA {
		t.Fatalf("UploadCertificate = %+v, %v", client, err)
	}
	config, secrets := sample()
	config.TLS = hyperdrive.TLS{Mode: hyperdrive.VerifyFull, CA: ca.ID, Client: client.ID}
	if _, err := c.Create(ctx, cftest.AccountID, config, secrets); err != nil {
		t.Error(err)
	}
	s.Handle(bind, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if left, err := c.UploadCertificate(ctx, cftest.AccountID, hyperdrive.Upload{Name: "left", CA: true, PEM: certificate}); err == nil || left.ID == "" {
		t.Errorf("a certificate that was not enabled: %+v, %v", left, err)
	}
}

// file is one the user picks, with text in it.
func file(t *testing.T, name, text string) core.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return core.File{Name: name, Path: path, Size: int64(len(text))}
}

// TestUploadCA uploads the authority of a database from a file, where a configuration asks for it, and shows its name afterwards.
func TestUploadCA(t *testing.T) {
	certificate, _ := signed(t, "Acme Root", true)
	for _, width := range []core.Points{900, 360} {
		app := start(t, cftest.Demo(), width)
		open(t, app, "acme-orders")
		edit(t, app)
		app.ScrollIntoView("id:form-mode")
		app.Press("id:form-mode")
		app.WaitFor("id:mode-verify-full", wait)
		app.Press("id:mode-verify-full")
		app.WaitFor("id:form-ca-upload", wait)
		app.ScrollIntoView("id:form-ca-upload")
		if label := app.Find("id:form-ca-upload").Props.Label; label != "Upload a CA certificate" {
			t.Errorf("the button reads %q", label)
		}
		app.Press("id:form-ca-upload")
		app.WaitFor("id:form-ca-upload-form", wait)
		app.Type("id:form-ca-upload-pem", "certificate")
		app.WaitFor("text:Not a certificate in PEM format", wait)
		picked := file(t, "bundle.pem", certificate+certificate)
		app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{picked} }
		app.Press("id:form-ca-upload-pem-file")
		app.WaitFor("text:One CA certificate only, not a bundle", wait)
		if app.Enabled("id:form-ca-upload-form-submit") {
			t.Error("a bundle can be uploaded")
		}
		picked = file(t, "acme-root.pem", certificate)
		app.Clear("id:form-ca-upload-name")
		app.Press("id:form-ca-upload-pem-file")
		app.WaitForGone("id:form-ca-upload-pem-problem", wait)
		for _, id := range []string{"id:form-ca-upload-name", "id:form-ca-upload-pem", "id:form-ca-upload-pem-file", "id:form-ca-upload-form-submit"} {
			if b := app.Find(id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
				t.Errorf("%s at %v is outside a window of %v", id, b, width)
			}
		}
		app.Press("id:form-ca-upload-form-submit")
		app.WaitForGone("id:form-ca-upload-form", wait)
		app.WaitFor("id:form-ca >> text:acme-root", wait)
		app.Press("id:form-save")
		app.WaitForGone("id:form", wait)
		app.WaitFor("text:acme-root", wait)
	}
}

// TestUploadClient uploads a client's certificate that is there but not enabled at first: another press enables that one, and does not upload it again.
func TestUploadClient(t *testing.T) {
	certificate, key := signed(t, "hyperdrive", false)
	_, wrong := signed(t, "other", false)
	s := cftest.Demo()
	refused := false
	s.Handle(bind, func(*cftest.Request) cftest.Response {
		if !refused {
			refused = true
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result(map[string]any{"binding_status": "pending_deployment"})
	})
	app := start(t, s, 900)
	open(t, app, "acme-orders")
	edit(t, app)
	app.ScrollIntoView("id:form-client-upload")
	app.Press("id:form-client-upload")
	app.WaitFor("id:form-client-upload-form", wait)
	app.Type("id:form-client-upload-name", "worker")
	app.Type("id:form-client-upload-pem", certificate)
	app.Type("id:form-client-upload-key", wrong)
	app.WaitFor("text:Not this certificate's key, or locked with a password", wait)
	app.Clear("id:form-client-upload-key")
	app.Type("id:form-client-upload-key", key)
	app.Press("id:form-client-upload-form-submit")
	app.WaitFor("id:form-client-upload-form-error", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-client-upload-form-submit") })
	app.Press("id:form-client-upload-form-submit")
	app.WaitForGone("id:form-client-upload-form", wait)
	app.WaitFor("id:form-client >> text:worker", wait)
	uploads := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, "POST ") && strings.HasSuffix(r, "/mtls_certificates") {
			uploads++
		}
	}
	if uploads != 1 {
		t.Errorf("uploaded %d times", uploads)
	}
	app.Press("id:form-client-upload")
	app.WaitFor("id:form-client-upload-form", wait)
	if app.Find("id:form-client-upload-key").Text != "" {
		t.Error("the key stays in the dialog")
	}
	app.Type("id:form-client-upload-key", key)
	app.Press("id:form-client-upload-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	if !app.Exists("id:form-client-upload-form") {
		t.Error("the dialog closes with the key that was pasted, and does not ask")
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:form-client-upload-form", wait)
}

// TestLookUpload saves how the dialog and the name of a certificate look; only a run on a platform draws.
func TestLookUpload(t *testing.T) {
	certificate, _ := signed(t, "hyperdrive", false)
	for _, l := range []struct {
		prefix, locale string
		width          core.Points
	}{{"", "en-US", 900}, {"phone-", "en-US", 360}, {"chinese-", "zh-Hans-CN", 900}} {
		app := start(t, cftest.Demo(), l.width, func(e *core.Environment) { e.Locale = l.locale })
		open(t, app, "acme-billing")
		app.WaitFor("text:acme-database-ca", wait)
		app.ScrollIntoView("text:acme-database-ca")
		app.Advance(time.Second)
		app.Screenshot(l.prefix + "certificate-name")
		edit(t, app)
		app.ScrollIntoView("id:form-client-upload")
		app.Advance(time.Second)
		app.Screenshot(l.prefix + "certificates")
		app.Press("id:form-client-upload")
		app.WaitFor("id:form-client-upload-form", wait)
		app.Type("id:form-client-upload-name", "hyperdrive-worker")
		app.Type("id:form-client-upload-pem", certificate)
		app.Advance(time.Second)
		app.Screenshot(l.prefix + "certificate-upload")
	}
}

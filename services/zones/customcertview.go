package zones

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"io"
	"os"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

const (
	// leastLeft is how long a certificate has to be good for as Cloudflare takes it.
	leastLeft = 14 * day
	// maxPEM is the most of a file that is read as a certificate or a key, far more than either has.
	maxPEM = 1 << 20
)

// customCertificates are the certificates from elsewhere that Cloudflare serves, with the dialogs that upload, show and delete one.
type customCertificates struct {
	cx      *core.Scope
	client  *Client
	zoneID  string
	list    *core.Resource[[]CustomCertificate]
	confirm *kit.Confirm
	open    *core.Signal[bool]
	shown   *core.Signal[CustomCertificate]
	// The form replaces the certificate of the ID in replaced, or adds one when that is empty.
	uploading                *core.Signal[bool]
	replaced                 *core.Signal[string]
	certificate, key, bundle *core.Signal[string]
}

func newCustomCertificates(cx *core.Scope, client *Client, zoneID string, confirm *kit.Confirm) *customCertificates {
	c := &customCertificates{cx: cx, client: client, zoneID: zoneID, confirm: confirm, open: core.NewSignal(cx, false), shown: core.NewSignalFunc(cx, CustomCertificate{}, nil),
		uploading: core.NewSignal(cx, false), replaced: core.NewSignal(cx, ""), certificate: core.NewSignal(cx, ""), key: core.NewSignal(cx, ""), bundle: core.NewSignal(cx, BundleCompatible)}
	c.list = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]CustomCertificate, error) {
		return client.CustomCertificates(ctx, zoneID)
	})
	cx.Effect(func() {
		// The key does not outlive the dialog it was given in.
		if !c.uploading.Get() {
			c.key.Set("")
		}
	})
	return c
}

// has reports whether c is one of the uploaded certificates, which are listed on their own as far as they could be loaded.
func (c *customCertificates) has(one Certificate) bool {
	if c == nil || one.Type != "sni_custom" && one.Type != "legacy_custom" {
		return false
	}
	_, ok := c.list.Get()
	return ok && c.list.Err() == nil
}

// ask opens the form that puts a certificate in the place of the one with the ID id, or adds one when that is empty.
func (c *customCertificates) ask(id, bundle string) {
	c.replaced.Set(id)
	c.certificate.Set("")
	c.key.Set("")
	c.bundle.Set(bundle)
	c.uploading.Set(true)
}

func bundleText(cx *core.Scope, bundle string) string {
	switch bundle {
	case BundleCompatible:
		return locales.BundleCompatible(cx)
	case BundleModern:
		return locales.BundleModern(cx)
	case BundleAsIs:
		return locales.BundleAsIs(cx)
	}
	return bundle
}

func (c *customCertificates) section(cx *core.Scope) core.Node {
	row := func(cx *core.Scope, item func() CustomCertificate, _ func() int) core.Node {
		state := func() (string, ui.BadgeVariant) {
			if text, variant := expiry(cx, item().Expires); text != "" {
				return text, variant
			}
			if item().Status == "active" {
				return certificateStatus(cx, item().Status), ui.BadgeSuccess
			}
			return certificateStatus(cx, item().Status), ui.BadgeAccent
		}
		said := func() string { text, _ := state(); return text }
		return kit.Row(ui.FormRow{TitleFunc: func() string { return strings.Join(item().Hosts, ", ") }, TitleMaxLines: 1,
			DetailFunc: func() string {
				if item().Expires.IsZero() {
					return item().Issuer
				}
				return locales.TypeUntil(cx, item().Issuer, date(cx, item().Expires))
			},
			Control: ui.Badge{TextFunc: said, VariantFunc: func() ui.BadgeVariant { _, v := state(); return v }},
			OnPress: func() { c.shown.Set(item()); c.open.Set(true) }, TestID: "custom-" + item().ID}, said)
	}
	return ui.FormSection{Title: locales.CustomCertificates(cx), TestID: "custom-certificates", Children: []core.Node{
		kit.Async[[]CustomCertificate]{Resource: c.list, Then: func(_ *core.Scope, get func() []CustomCertificate) core.Node {
			return core.Each(get, func(one CustomCertificate) string { return one.ID }, row)
		}}.Render(cx),
		ui.FormRow{Title: locales.UploadCertificate(cx), Variant: ui.FormRowAccent, OnPress: func() { c.ask("", BundleCompatible) }, TestID: "upload-certificate"},
	}}
}

func (c *customCertificates) dialogs(cx *core.Scope) core.Node {
	return core.Group{core.Dynamic(c.form), core.Dynamic(func(cx *core.Scope) core.Node { return c.info(cx, c.shown.Get()) })}
}

func (c *customCertificates) info(cx *core.Scope, one CustomCertificate) core.Node {
	facts := []core.Node{}
	fact := func(title, text string) {
		if text != "" {
			facts = append(facts, ui.FormRow{Title: title, Value: func() string { return text }})
		}
	}
	fact(locales.Status(cx), certificateStatus(cx, one.Status))
	fact(locales.Authority(cx), one.Issuer)
	fact(locales.Chain(cx), bundleText(cx, one.Bundle))
	if !one.Expires.IsZero() {
		fact(locales.Expires(cx), date(cx, one.Expires))
	}
	hosts := make([]core.Node, len(one.Hosts))
	for i, h := range one.Hosts {
		hosts[i] = ui.FormRow{Title: h}
	}
	return kit.Info{Open: c.open, Title: locales.CustomCertificate(cx), TestID: "custom", Children: []core.Node{
		ui.FormSection{Children: facts}, ui.FormSection{Title: locales.Hosts(cx), Children: hosts},
		ui.Button{Text: locales.ReplaceCertificate(cx), Variant: ui.ButtonSecondary, TestID: "replace-certificate", OnPress: func() {
			c.open.Set(false)
			c.ask(one.ID, one.Bundle)
		}}},
		Danger: ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "delete-certificate", OnPress: func() {
			c.open.Set(false)
			c.confirm.Ask(locales.DeleteCertificateTitle(c.cx, strings.Join(one.Hosts, ", ")), locales.DeleteCertificateText(c.cx), kit.DeleteLabel(c.cx), func(ctx context.Context) error { return c.client.DeleteCustomCertificate(ctx, c.zoneID, one.ID) }, func() {
				kit.Notify(c.cx, locales.CertificateDeleted(c.cx))
				c.list.Refetch()
			})
		}}}
}

// leaf is the first certificate of a chain as PEM text, nil when there is none.
func leaf(chain string) *x509.Certificate {
	for rest := []byte(chain); ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			return nil
		}
		if block.Type == "CERTIFICATE" {
			cert, _ := x509.ParseCertificate(block.Bytes)
			return cert
		}
	}
}

func (c *customCertificates) form(cx *core.Scope) core.Node {
	id := c.replaced.Get()
	title := locales.UploadCertificate(cx)
	if id != "" {
		title = locales.ReplaceCertificate(cx)
	}
	first := core.NewMemo(cx, func() *x509.Certificate { return leaf(c.certificate.Get()) })
	good := func() bool { return first.Get() != nil && time.Until(first.Get().NotAfter) >= leastLeft }
	fits := core.NewMemo(cx, func() bool { return KeyFits(c.certificate.Get(), c.key.Get()) })
	// text is a field of PEM text, pasted or read from a file.
	text := func(label, id, hint, rule string, value *core.Signal[string], invalid func() bool) core.Node {
		return kit.Field{Label: label, Rule: rule, Invalid: func() bool { return strings.TrimSpace(value.Get()) != "" && invalid() }, Control: core.VStack(core.Style{Gap: 6},
			ui.Input{Label: label, Value: value.Get, OnChange: value.Set, Placeholder: hint, Multiline: true, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: id, Style: core.Style{Height: core.Pt(96), FontFamily: ui.Mono, FontSize: 11}},
			ui.Button{Text: locales.ChooseFile(cx), Label: locales.ChooseFileFor(cx, label), Icon: lucide.FileText, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, TestID: id + "-file", Style: core.Style{AlignSelf: core.AlignStart}, OnPress: func() { c.read(value) }})}
	}
	bundles := []ui.Option[string]{}
	for _, b := range []string{BundleCompatible, BundleModern, BundleAsIs} {
		bundles = append(bundles, ui.Option[string]{Value: b, Label: bundleText(cx, b)})
	}
	return kit.Form{Open: c.uploading, Title: title, Action: locales.UploadShort(cx), TestID: "custom-form", Reload: c.list.Refetch,
		Valid: func() bool { return good() && fits.Get() },
		Fields: []core.Node{
			text(locales.Certificate(cx), "custom-pem", "-----BEGIN CERTIFICATE-----", locales.CertificateRule(cx), c.certificate, func() bool { return !good() }),
			text(locales.PrivateKey(cx), "custom-key", "-----BEGIN PRIVATE KEY-----", locales.KeyRule(cx), c.key, func() bool { return first.Get() != nil && !fits.Get() }),
			kit.Field{Label: locales.Chain(cx), Control: ui.Select[string]{Options: bundles, Value: c.bundle.Get, OnChange: c.bundle.Set, Label: locales.Chain(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "custom-bundle"}},
		},
		Submit: func() func(ctx context.Context) error {
			certificate, key, bundle := c.certificate.GetUntracked(), c.key.GetUntracked(), c.bundle.GetUntracked()
			return func(ctx context.Context) error {
				_, err := c.client.UploadCertificate(ctx, c.zoneID, id, certificate, key, bundle)
				return err
			}
		},
		Done: func() {
			kit.Notify(c.cx, locales.CertificateUploaded(c.cx))
			c.list.Refetch()
		}}
}

// read puts a file the user chooses in value.
func (c *customCertificates) read(value *core.Signal[string]) {
	c.cx.PickFiles(core.PickFilesOptions{}, func(files []core.File, err error) {
		if err != nil || len(files) == 0 {
			kit.Fail(c.cx, err)
			return
		}
		go func() {
			text, err := readPEM(files[0])
			c.cx.Post(func() {
				if err != nil {
					kit.Fail(c.cx, err)
				} else if c.uploading.GetUntracked() {
					value.Set(text)
				}
			})
		}()
	})
}

func readPEM(file core.File) (string, error) {
	if file.Temporary {
		defer os.Remove(file.Path)
	}
	f, err := file.Open()
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPEM))
	return string(data), err
}

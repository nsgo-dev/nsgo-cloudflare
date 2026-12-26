package hyperdrive

import (
	"context"
	"errors"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive/locales"
)

// maxPEM is the most of a picked file that is read: a chain of certificates has a few KB.
const maxPEM = 256 << 10

// upload is the dialog that uploads a certificate and puts it into the form's field.
type upload struct {
	*form
	ca             bool
	into           *core.Signal[string]
	open           *core.Signal[bool]
	name, pem, key *core.Signal[string]
	testID         string
	// made is what this opening of the dialog uploaded already, so that another press only enables it.
	made *uploaded
	// sent is the made of the request that goes, which outlives the dialog's closing.
	sent *uploaded
}

type uploaded struct {
	Upload
	Certificate
}

func newUpload(cx *core.Scope, f *form, into *core.Signal[string], ca bool, testID string) *upload {
	u := &upload{form: f, ca: ca, into: into, testID: testID, open: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), pem: core.NewSignal(cx, ""), key: core.NewSignal(cx, "")}
	core.Watch(cx, u.open.Get, func(bool) {
		u.made = &uploaded{}
		u.name.Set("")
		u.pem.Set("")
		u.key.Set("")
	})
	return u
}

func (u *upload) title(cx *core.Scope) string {
	if u.ca {
		return locales.UploadCa(cx)
	}
	return locales.UploadClient(cx)
}

func (u *upload) filled() Upload {
	return Upload{Name: strings.TrimSpace(u.name.Get()), CA: u.ca, PEM: strings.TrimSpace(u.pem.Get()), Key: strings.TrimSpace(u.key.Get())}
}

// Render implements core.Node.
func (u *upload) Render(cx *core.Scope) core.Node {
	problem := func(errs ...error) func() string {
		return func() string {
			in := u.filled()
			if err := in.Check(); !slices.ContainsFunc(errs, func(e error) bool { return errors.Is(err, e) }) || in.PEM == "" || errors.Is(err, ErrKey) && in.Key == "" {
				return ""
			} else if errors.Is(err, ErrBundle) {
				return locales.OneCa(cx)
			} else if errors.Is(err, ErrKey) {
				return locales.BadKey(cx)
			}
			return locales.BadCertificate(cx)
		}
	}
	fields := []core.Node{
		kit.TextField(locales.Name(cx), u.name, ui.Input{AutoFocus: true, TestID: u.testID + "-name"}),
		u.text(cx, locales.Certificate(cx), u.pem, "-----BEGIN CERTIFICATE-----", problem(ErrCertificate, ErrBundle), u.testID+"-pem"),
	}
	if !u.ca {
		fields = append(fields, u.text(cx, locales.PrivateKey(cx), u.key, "-----BEGIN PRIVATE KEY-----", problem(ErrKey), u.testID+"-key"))
	}
	return kit.Form{Open: u.open, Title: u.title(cx), Action: locales.Upload(cx), TestID: u.testID + "-form", Fields: fields,
		Unsaved: func() bool { return strings.TrimSpace(u.pem.Get()+u.key.Get()) != "" },
		Valid:   func() bool { in := u.filled(); return in.Name != "" && in.Check() == nil },
		Submit: func() func(ctx context.Context) error {
			in, made := core.Untracked(cx, u.filled), u.made
			u.sent = made
			return func(ctx context.Context) (err error) {
				if made.ID != "" && made.Upload == in {
					return u.client.EnableCertificate(ctx, u.AccountID, made.ID)
				}
				made.Certificate, err = u.client.UploadCertificate(ctx, u.AccountID, in)
				made.Upload = in
				return err
			}
		},
		Done: func() {
			made := u.sent.Certificate
			u.sent = nil
			// The name shows at once, before the list has it.
			if list, ok := u.certificates.Get(); ok && u.certificates.Err() == nil {
				u.certificates.Mutate(append(slices.Clone(list), made))
			}
			u.into.Set(made.ID)
			u.certificates.Refetch()
		},
		Reload: u.certificates.Refetch}
}

// text is a field of PEM, typed or read from a file.
func (u *upload) text(cx *core.Scope, label string, s *core.Signal[string], placeholder string, problem func() string, testID string) core.Node {
	return kit.Field{Label: label, Control: core.VStack(core.Style{Gap: 6},
		ui.Input{Label: label, Value: s.Get, OnChange: s.Set, Multiline: true, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, AutoComplete: core.AutoCompleteOff, Placeholder: placeholder, Invalid: func() bool { return problem() != "" },
			Style: core.Style{MinHeight: core.Pt(84), MaxHeight: core.Pt(140), FontFamily: ui.Mono, FontSize: 12}, TestID: testID},
		wrong(problem, testID+"-problem"),
		ui.Button{Text: locales.ChooseFile(cx), Label: locales.ChooseFileOf(cx, label), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, Style: core.Style{AlignSelf: core.AlignStart}, TestID: testID + "-file", OnPress: func() { u.pick(cx, s) }})}
}

// pick fills s from a file, whose name a certificate without one takes.
func (u *upload) pick(cx *core.Scope, s *core.Signal[string]) {
	cx.PickFiles(core.PickFilesOptions{}, func(files []core.File, err error) {
		if err != nil || len(files) == 0 {
			kit.Fail(cx, err)
			return
		}
		text, err := readPEM(files[0])
		if err != nil {
			kit.Fail(cx, err)
			return
		}
		s.Set(text)
		if s == u.pem && strings.TrimSpace(u.name.GetUntracked()) == "" {
			u.name.Set(strings.TrimSuffix(files[0].Name, path.Ext(files[0].Name)))
		}
	})
}

func readPEM(file core.File) (string, error) {
	f, err := file.Open()
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPEM))
	return strings.ToValidUTF8(string(data), ""), err
}

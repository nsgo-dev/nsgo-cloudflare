package images_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/images"
)

// gif is the smallest picture there is.
const gif = "GIF89a\x01\x00\x01\x00\x00\x00\x00;"

func TestClient(t *testing.T) {
	s := cftest.Demo()
	c, ctx := images.NewClient(s.Session()), t.Context()
	all, err := c.List(ctx, cftest.AccountID, images.Query{}, "")
	if err != nil || len(all.Images) != 9 || all.Next != "" || all.Images[0].Filename != "summer-sale.webp" {
		t.Fatalf("List = %+v, %v", all, err)
	}
	if got := all.Images[0]; images.VariantOf(got.Addresses[0]) != "avatar" || string(got.Metadata) != `{"album":"campaigns"}` {
		t.Errorf("the first image is %+v", got)
	}
	some, err := c.List(ctx, cftest.AccountID, images.Query{Creator: "shop", Field: "sku", Value: "DESK-40", Oldest: true}, "")
	if err != nil || len(some.Images) != 1 || some.Images[0].Filename != "standing-desk.jpg" {
		t.Errorf("the filter found %+v, %v", some.Images, err)
	}
	u, err := c.Usage(ctx, cftest.AccountID)
	if err != nil || u != (images.Usage{Stored: 9, Allowed: 100000}) {
		t.Errorf("Usage = %+v, %v", u, err)
	}

	made, err := c.Upload(ctx, cftest.AccountID, images.Upload{File: strings.NewReader(gif), Name: "dot.gif", ID: "icons/dot"})
	if err != nil || made.ID != "icons/dot" || made.Filename != "dot.gif" {
		t.Fatalf("Upload = %+v, %v", made, err)
	}
	// An ID with a slash is one part of the path all the same.
	if got, err := c.Get(ctx, cftest.AccountID, "icons/dot"); err != nil || got.ID != made.ID {
		t.Errorf("Get = %+v, %v", got, err)
	}
	if err := c.Delete(ctx, cftest.AccountID, "icons/dot"); err != nil {
		t.Error(err)
	}
	if err := c.Delete(ctx, cftest.AccountID, "icons/dot"); err != nil {
		t.Errorf("deleting what is gone: %v", err)
	}
	if _, err := c.Upload(ctx, cftest.AccountID, images.Upload{File: strings.NewReader(strings.Repeat("x", images.MaxFile+1)), Name: "big.png"}); !errors.Is(err, images.ErrTooLarge) {
		t.Errorf("a file over the limit: %v", err)
	}
}

// TestPages asks for the next page with what the first one said.
func TestPages(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/images/v2", func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("continuation_token") == "two" {
			return cftest.Result(map[string]any{"images": []any{map[string]any{"id": "b", "meta": nil, "variants": nil}}, "continuation_token": nil})
		}
		return cftest.Result(map[string]any{"images": []any{map[string]any{"id": "a"}}, "continuation_token": "two"})
	})
	c := images.NewClient(s.Session())
	first, err := c.List(t.Context(), "a", images.Query{}, "")
	if err != nil || first.Next != "two" {
		t.Fatalf("the first page is %+v, %v", first, err)
	}
	if last, err := c.List(t.Context(), "a", images.Query{}, first.Next); err != nil || last.Next != "" || last.Images[0].ID != "b" {
		t.Fatalf("the last page is %+v, %v", last, err)
	}
}

// TestUsage tells an account that stores no images from one whose numbers Cloudflare leaves out.
func TestUsage(t *testing.T) {
	s := cftest.New()
	answer := ""
	s.Handle("GET /accounts/{account}/images/v1/stats", func(*cftest.Request) cftest.Response { return cftest.Result(json.RawMessage(answer)) })
	c := images.NewClient(s.Session())
	for text, want := range map[string]images.Usage{`{"count":{"current":0,"allowed":0}}`: {}, `{"count":{"current":3,"allowed":null}}`: {Stored: 3, Allowed: -1}, `{"count":null}`: {Allowed: -1}, `{}`: {Allowed: -1}} {
		answer = text
		if got, err := c.Usage(t.Context(), "a"); err != nil || got != want {
			t.Errorf("%s reads as %+v, %v", text, got, err)
		}
	}
}

func TestEdit(t *testing.T) {
	s := cftest.Demo()
	c, ctx := images.NewClient(s.Session()), t.Context()
	all, err := c.List(ctx, cftest.AccountID, images.Query{Creator: "design"}, "")
	if err != nil {
		t.Fatal(err)
	}
	old, on, nobody := all.Images[0], true, ""
	got, err := c.Edit(ctx, cftest.AccountID, old.ID, images.Change{Private: &on, Creator: &nobody, Metadata: json.RawMessage(`{"big":9007199254740993}`)})
	if err != nil || !got.Private || got.ID == old.ID || got.Creator != "" || len(got.Metadata) == 0 {
		t.Fatalf("Edit = %+v, %v", got, err)
	}
	// Nobody sees it without a signature but in the variant for everyone, and the account still has the file.
	if _, err := c.Picture(ctx, got.Addresses[slices.IndexFunc(got.Addresses, func(a string) bool { return images.VariantOf(a) == "public" })]); err == nil {
		t.Error("a private image is delivered")
	}
	if data, err := c.Picture(ctx, got.Addresses[slices.IndexFunc(got.Addresses, func(a string) bool { return images.VariantOf(a) == "avatar" })]); err != nil || !strings.HasPrefix(string(data), "\x89PNG") {
		t.Errorf("the variant for everyone gives %d bytes, %v", len(data), err)
	}
	original, err := c.Original(ctx, cftest.AccountID, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	if data, err := io.ReadAll(original); err != nil || len(data) == 0 {
		t.Errorf("the original has %d bytes, %v", len(data), err)
	}
}

// TestEditVariant sends back the options that Variant does not have.
func TestEditVariant(t *testing.T) {
	s := cftest.Demo()
	c, ctx := images.NewClient(s.Session()), t.Context()
	if err := c.EditVariant(ctx, cftest.AccountID, "backdrop", func(v *images.Variant) error { v.Width = 800; return nil }); err != nil {
		t.Fatal(err)
	}
	var now struct {
		Variant struct{ Options map[string]any }
	}
	if err := s.Session().JSON(ctx, http.MethodGet, "accounts/"+cftest.AccountID+"/images/v1/variants/backdrop", nil, nil, &now); err != nil || now.Variant.Options["blur"] != 40.0 || now.Variant.Options["width"] != 800.0 {
		t.Fatalf("the variant is now %+v, %v", now, err)
	}
	if err := c.CreateVariant(ctx, cftest.AccountID, images.Variant{ID: "small", Fit: images.Pad, Keep: images.KeepNone, Width: 10, Height: 20}); err != nil {
		t.Fatal(err)
	}
	list, err := c.Variants(ctx, cftest.AccountID)
	if err != nil || len(list) != 6 || list[4].ID != "small" || list[4].Fit != images.Pad || list[4].Height != 20 {
		t.Fatalf("Variants = %+v, %v", list, err)
	}
	if err := c.DeleteVariant(ctx, cftest.AccountID, "small"); err != nil {
		t.Fatal(err)
	}
}

// TestLostAnswer stores nothing twice when Cloudflare's answer does not say whether the first request worked.
func TestLostAnswer(t *testing.T) {
	s := cftest.Demo()
	asked := 0
	lost := func(*cftest.Request) cftest.Response {
		asked++
		return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
	}
	s.Handle("POST /accounts/{account}/images/v1", lost)
	s.Handle("PATCH /accounts/{account}/images/v1/{image}", lost)
	c, on := images.NewClient(s.Session()), true
	if _, err := c.Upload(t.Context(), cftest.AccountID, images.Upload{File: strings.NewReader(gif), Name: "dot.gif"}); err == nil || asked != 1 {
		t.Errorf("Upload sent %d requests, %v", asked, err)
	}
	asked = 0
	if _, err := c.Edit(t.Context(), cftest.AccountID, "x", images.Change{Private: &on}); err == nil || asked != 1 {
		t.Errorf("Edit sent %d requests, %v", asked, err)
	}
}

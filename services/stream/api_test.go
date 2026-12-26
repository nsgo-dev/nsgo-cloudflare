package stream_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/stream"
)

func TestVideos(t *testing.T) {
	s := cftest.Demo()
	c, ctx := stream.NewClient(s.Session()), t.Context()
	all, err := c.List(ctx, cftest.AccountID, stream.Query{}, nil)
	if err != nil || len(all.Videos) != 7 || all.More || all.Videos[1].Name != "Product launch" {
		t.Fatalf("List = %+v, %v", all, err)
	}
	launch := all.Videos[1]
	if launch.Length != 96500*time.Millisecond || launch.Width != 1920 || launch.Busy() || !all.Videos[0].Busy() || all.Videos[0].Percent != 62 {
		t.Errorf("the first videos are %+v and %+v", all.Videos[0], launch)
	}
	if got := launch.Player(); !strings.HasPrefix(got, "https://customer-") || !strings.HasSuffix(got, "/"+launch.ID+"/iframe") {
		t.Errorf("Player = %s", got)
	}
	if got := launch.Embed(stream.Sign(launch.Player(), launch.ID, "T0KEN")); !strings.Contains(got, "/T0KEN/iframe") || strings.Contains(got, launch.ID) || !strings.Contains(got, `height="1080" width="1920"`) {
		t.Errorf("Embed = %s", got)
	}
	failed := all.Videos[slices.IndexFunc(all.Videos, func(v stream.Video) bool { return v.State == stream.Failed })]
	if failed.Length != 0 || failed.Width != 0 || !strings.Contains(failed.Problem, "valid video") {
		t.Errorf("the failed video is %+v", failed)
	}
	if some, err := c.List(ctx, cftest.AccountID, stream.Query{Search: "DESK"}, nil); err != nil || len(some.Videos) != 1 {
		t.Errorf("the search found %+v, %v", some, err)
	}
	if u, err := c.Storage(ctx, cftest.AccountID); err != nil || u.Limit != 1000 || u.Videos != 7 || u.Minutes < 100 {
		t.Errorf("Storage = %+v, %v", u, err)
	}

	// What else the account keeps with a video stays, whatever its numbers are.
	if _, err := c.Edit(ctx, cftest.AccountID, launch.ID, func(v *stream.Video) error {
		v.Name, v.Signed, v.Origins = "Winter launch", true, []string{"example.com"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var now struct {
		Meta    map[string]any `json:"meta"`
		Signed  bool           `json:"requireSignedURLs"`
		Origins []string       `json:"allowedOrigins"`
	}
	if err := s.Session().JSON(ctx, http.MethodGet, "accounts/"+cftest.AccountID+"/stream/"+launch.ID, nil, nil, &now); err != nil || now.Meta["name"] != "Winter launch" || now.Meta["campaign"] != "winter" || !now.Signed || !slices.Equal(now.Origins, []string{"example.com"}) {
		t.Errorf("the video is now %+v, %v", now, err)
	}
	if _, err := c.Picture(ctx, launch.Thumbnail); err == nil {
		t.Error("a video for signed addresses shows its thumbnail")
	}
	if text, err := c.Token(ctx, cftest.AccountID, launch.ID, time.Now().Add(time.Hour), true); err != nil || text == "" {
		t.Errorf("Token = %q, %v", text, err)
	}
	for range 2 {
		if err := c.Delete(ctx, cftest.AccountID, launch.ID); err != nil {
			t.Error(err)
		}
	}
}

// TestPages goes on from the last video's second, and shows none twice.
func TestPages(t *testing.T) {
	s := cftest.New()
	at := time.Date(2026, 12, 1, 10, 0, 0, 500_000_000, time.UTC)
	asked := ""
	s.Handle("GET /accounts/{account}/stream", func(r *cftest.Request) cftest.Response {
		asked = r.URL.Query().Get("end")
		if asked != "" {
			return cftest.Result([]any{map[string]any{"uid": "v999", "created": at}, map[string]any{"uid": "old", "created": at.Add(-time.Hour), "status": nil, "meta": nil}})
		}
		list := make([]any, 1000)
		for i := range list {
			list[i] = map[string]any{"uid": "v" + string(rune('0'+i/100)) + string(rune('0'+i/10%10)) + string(rune('0'+i%10)), "created": at.Add(time.Duration(999-i) * time.Minute)}
		}
		return cftest.Result(list)
	})
	c := stream.NewClient(s.Session())
	first, err := c.List(t.Context(), "a", stream.Query{}, nil)
	if err != nil || len(first.Videos) != 1000 || !first.More {
		t.Fatalf("the first page has %d, more %v, %v", len(first.Videos), first.More, err)
	}
	last, err := c.List(t.Context(), "a", stream.Query{}, first.Videos)
	if err != nil || last.More || len(last.Videos) != 1 || last.Videos[0].ID != "old" {
		t.Fatalf("the last page is %+v, %v", last, err)
	}
	if end, err := time.Parse(time.RFC3339, asked); err != nil || !end.After(at) {
		t.Errorf("asked for videos before %s", asked)
	}
}

// TestNames changes nothing of a name that was not edited, which may be missing or no text, and takes one away that was.
func TestNames(t *testing.T) {
	s := cftest.New()
	meta, sent := "", ""
	answer := func() cftest.Response {
		return cftest.Result(map[string]any{"uid": "v", "meta": json.RawMessage(meta), "recording": map[string]any{"mode": "off"}})
	}
	save := func(r *cftest.Request) cftest.Response {
		var in struct{ Meta json.RawMessage }
		r.Decode(&in)
		sent = string(in.Meta)
		return cftest.Result(nil)
	}
	s.Handle("GET /accounts/{account}/stream/{id}", func(*cftest.Request) cftest.Response { return answer() })
	s.Handle("POST /accounts/{account}/stream/{id}", save)
	s.Handle("GET /accounts/{account}/stream/live_inputs/{id}", func(*cftest.Request) cftest.Response { return answer() })
	s.Handle("PUT /accounts/{account}/stream/live_inputs/{id}", save)
	c := stream.NewClient(s.Session())
	for _, one := range []struct{ meta, name, want string }{
		{`{"a":1}`, "", `{"a":1}`}, {`null`, "", `{}`}, {`{"name":7}`, "", `{"name":7}`}, {`{"a":1,"name":"Old"}`, "", `{"a":1}`}, {`{"a":1,"name":"Old"}`, "New", `{"a":1,"name":"New"}`},
	} {
		meta = one.meta
		// An answer without the video says that it was saved, and no more.
		if v, err := c.Edit(t.Context(), "a", "v", func(v *stream.Video) error { v.Name, v.Signed = one.name, true; return nil }); err != nil || sent != one.want || v.ID != "v" || !v.Signed {
			t.Errorf("a video with %s sends %s and is %+v, %v", one.meta, sent, v, err)
		}
		if i, err := c.EditInput(t.Context(), "a", "v", func(i *stream.Input) error { i.Name, i.Signed = one.name, true; return nil }); err != nil || sent != one.want || i.ID != "v" || !i.Signed {
			t.Errorf("a live input with %s sends %s and is %+v, %v", one.meta, sent, i, err)
		}
	}
}

func TestUpload(t *testing.T) {
	s := cftest.Demo()
	length := int64(0)
	var name string
	s.Handle("POST /accounts/{account}/stream", func(r *cftest.Request) cftest.Response {
		length = r.ContentLength
		r.Request.Body = io.NopCloser(bytes.NewReader(r.Body))
		_, header, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return cftest.Refuse(http.StatusBadRequest, 10005, "Bad Request")
		}
		name = header.Filename
		return cftest.Result(map[string]any{"uid": "new", "status": map[string]any{"state": "queued"}})
	})
	c := stream.NewClient(s.Session())
	sent := int64(0)
	v, err := c.Upload(t.Context(), cftest.AccountID, stream.Upload{File: strings.NewReader("moving pictures"), Size: 15, Name: "a.mp4", Progress: func(n int64) { sent = n }})
	if err != nil || v.ID != "new" || v.State != stream.Queued {
		t.Fatalf("Upload = %+v, %v", v, err)
	}
	if name != "a.mp4" || length <= 15 || sent != length {
		t.Errorf("sent %d of %d bytes of %q", sent, length, name)
	}
	if _, err := c.Upload(t.Context(), cftest.AccountID, stream.Upload{File: strings.NewReader(""), Size: stream.MaxFile + 1}); !errors.Is(err, stream.ErrTooLarge) {
		t.Errorf("a file over the limit: %v", err)
	}
	fetched, err := c.Fetch(t.Context(), cftest.AccountID, stream.Fetch{Address: "https://example.com/b.mp4", Name: "B", Signed: true})
	if err != nil || fetched.Name != "B" || !fetched.Signed || fetched.State != stream.Fetching {
		t.Errorf("Fetch = %+v, %v", fetched, err)
	}
}

func TestCaptions(t *testing.T) {
	s := cftest.Demo()
	c, ctx := stream.NewClient(s.Session()), t.Context()
	all, err := c.List(ctx, cftest.AccountID, stream.Query{Search: "launch"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := all.Videos[0].ID
	list, err := c.Captions(ctx, cftest.AccountID, id)
	if err != nil || len(list) != 2 || !list[1].Generated || list[0].Label != "Deutsch" {
		t.Fatalf("Captions = %+v, %v", list, err)
	}
	if err := c.Generate(ctx, cftest.AccountID, id, "en"); err == nil {
		t.Error("captions are generated over others")
	}
	if err := c.PutCaptions(ctx, cftest.AccountID, id, "zh-Hans", strings.NewReader("WEBVTT\n")); err != nil {
		t.Error(err)
	}
	if err := c.PutCaptions(ctx, cftest.AccountID, id, "fr", strings.NewReader("Bonjour")); err == nil {
		t.Error("a file that is no WebVTT passes")
	}
	if text, err := c.CaptionFile(ctx, cftest.AccountID, id, "zh-Hans"); err != nil || !strings.HasPrefix(string(text), "WEBVTT") {
		t.Errorf("CaptionFile = %q, %v", text, err)
	}
	if err := c.DeleteCaptions(ctx, cftest.AccountID, id, "zh-Hans"); err != nil {
		t.Error(err)
	}

	if err := c.CreateDownload(ctx, cftest.AccountID, id, stream.SoundOnly); err != nil {
		t.Fatal(err)
	}
	files, err := c.Downloads(ctx, cftest.AccountID, id)
	if err != nil || len(files) != 2 || files[0].Status != stream.Done || files[1].Kind != stream.SoundOnly || files[1].Status != stream.Working || files[1].Percent != 25 {
		t.Fatalf("Downloads = %+v, %v", files, err)
	}
	if err := c.DeleteDownload(ctx, cftest.AccountID, id, stream.WithPicture); err != nil {
		t.Error(err)
	}
	if none, err := c.Downloads(ctx, cftest.AccountID, all.Videos[0].ID); err != nil || len(none) != 1 {
		t.Errorf("Downloads = %+v, %v", none, err)
	}
	s.Handle("GET /accounts/{account}/stream/{video}/{part}", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if none, err := c.Downloads(ctx, cftest.AccountID, id); err != nil || none != nil {
		t.Errorf("without any: %+v, %v", none, err)
	}
}

// TestInputs keeps the settings of a live input that Input does not have.
func TestInputs(t *testing.T) {
	s := cftest.Demo()
	c, ctx := stream.NewClient(s.Session()), t.Context()
	list, total, err := c.Inputs(ctx, cftest.AccountID)
	if err != nil || total != 2 || len(list) != 2 || list[0].Name != "Studio A" || !list[0].Enabled || list[1].Enabled {
		t.Fatalf("Inputs = %+v, %d, %v", list, total, err)
	}
	id := list[0].ID
	i, err := c.Input(ctx, cftest.AccountID, id)
	if err != nil || i.State != "connected" || !i.Record || i.KeepDays != 90 || i.RTMPS.Key == "" || i.SRT.Passphrase == "" || i.WebRTC == "" {
		t.Fatalf("Input = %+v, %v", i, err)
	}
	if _, err := c.EditInput(ctx, cftest.AccountID, id, func(i *stream.Input) error { i.Signed, i.KeepDays = true, 0; return nil }); err != nil {
		t.Fatal(err)
	}
	var now struct {
		Days      any            `json:"deleteRecordingAfterDays"`
		Recording map[string]any `json:"recording"`
	}
	if err := s.Session().JSON(ctx, http.MethodGet, "accounts/"+cftest.AccountID+"/stream/live_inputs/"+id, nil, nil, &now); err != nil || now.Days != nil || now.Recording["timeoutSeconds"] != 30.0 || now.Recording["requireSignedURLs"] != true || now.Recording["mode"] != "automatic" {
		t.Errorf("the input is now %+v, %v", now, err)
	}
	rotated, err := c.RotateKeys(ctx, cftest.AccountID, id)
	if err != nil || rotated.RTMPS.Key == i.RTMPS.Key || rotated.Rotated.IsZero() {
		t.Errorf("RotateKeys = %+v, %v", rotated, err)
	}
	made, err := c.CreateInput(ctx, cftest.AccountID, stream.Input{Name: "Hall", Enabled: true})
	if err != nil || made.Name != "Hall" || made.Record || made.RTMPS.Key == "" {
		t.Errorf("CreateInput = %+v, %v", made, err)
	}
	if some, err := c.List(ctx, cftest.AccountID, stream.Query{Input: id}, nil); err != nil || len(some.Videos) != 1 {
		t.Errorf("the recordings are %+v, %v", some, err)
	}
	for range 2 {
		if err := c.DeleteInput(ctx, cftest.AccountID, made.ID); err != nil {
			t.Error(err)
		}
	}
}

// TestStatus reads a live input's status as the reference has it and as Cloudflare sends it.
func TestStatus(t *testing.T) {
	for raw, want := range map[string]string{`"reconnecting"`: "reconnecting", `null`: "", `{"current":{"state":"connected"}}`: "connected", `[]`: ""} {
		s := cftest.New()
		s.Handle("GET /accounts/{account}/stream/live_inputs/{input}", func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"uid": "i", "status": json.RawMessage(raw), "recording": nil, "meta": nil})
		})
		if i, err := stream.NewClient(s.Session()).Input(t.Context(), "a", "i"); err != nil || i.State != want || !i.Enabled {
			t.Errorf("status %s: %+v, %v", raw, i, err)
		}
	}
}

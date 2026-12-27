// Package stream shows and changes the videos of Cloudflare Stream, with their captions and downloads, and the inputs that live video comes in at: Client for a program's own use, View for an app's screen.
package stream

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfstream "github.com/cloudflare/cloudflare-go/v7/stream"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	// MaxFile is the largest file Upload sends. Stream takes files up to 30 GB, those over this one only in parts, with the tus protocol.
	MaxFile int64 = 200_000_000
	// maxPicture bounds what is read of a thumbnail.
	maxPicture = 10 << 20
	// maxCaptions bounds what is read of a file of captions.
	maxCaptions = 10 << 20
	// perPage is the most videos one request brings.
	perPage = 1000
	// recordingsPerPage is how many of a live input's: its page draws them all, where the list of videos draws those in sight.
	recordingsPerPage = 100
)

// State is how far a video is on its way to being watched.
type State string

const (
	// Awaited is a video whose file has not come yet, and Fetching one that Cloudflare gets from an address.
	Awaited  State = "pendingupload"
	Fetching State = "downloading"
	Queued   State = "queued"
	Encoding State = "inprogress"
	Ready    State = "ready"
	Failed   State = "error"
	// Live is a broadcast that goes on.
	Live State = "live-inprogress"
)

// Video is a video on demand, or the recording of a broadcast.
type Video struct {
	ID, Name string
	// Creator is whose the video is in the words of the account's own programs.
	Creator string
	Created time.Time
	// Length, Width and Height are 0 until Cloudflare knows them.
	Length        time.Duration
	Width, Height int
	Size          int64
	State         State
	// Percent is how much is encoded, and Problem why that failed.
	Percent float64
	Problem string
	// Signed videos are shown to who has a signed address alone.
	Signed bool
	// Origins are the sites that may show the video, any while there are none.
	Origins []string
	// HLS and DASH are the addresses a player of one's own takes, and Watch the video's own page.
	HLS, DASH, Watch string
	Thumbnail        string
	// Input is the live input the recording is of, empty for an upload.
	Input string
	// Deletes is when the video is deleted by itself, zero for never.
	Deletes time.Time
	// meta is all the account keeps with the video, of which the name is one.
	meta map[string]json.RawMessage
}

// Busy reports whether the video is still to change by itself.
func (v Video) Busy() bool {
	return slices.Contains([]State{Awaited, Fetching, Queued, Encoding, Live}, v.State)
}

// Player is the address of Stream's own player with the video, "" while it has none.
func (v Video) Player() string { return player(v.HLS, v.ID) }

// Embed is the HTML that shows the player at address in a page, as wide and high as the video, or 1280 by 720.
func (v Video) Embed(address string) string { return embed(address, v.Width, v.Height) }

func player(hls, id string) string {
	at, err := url.Parse(hls)
	if err != nil || at.Host == "" {
		return ""
	}
	return "https://" + at.Host + "/" + id + "/iframe"
}

func embed(address string, width, height int) string {
	return fmt.Sprintf(`<iframe src="%s" style="border: none" height="%d" width="%d" allow="accelerometer; gyroscope; autoplay; encrypted-media; picture-in-picture;" allowfullscreen="true"></iframe>`, address, cmp.Or(height, 720), cmp.Or(width, 1280))
}

// Sign is address, one of the video or live input id, with token in the place of the ID.
func Sign(address, id, token string) string {
	return strings.Replace(address, "/"+id+"/", "/"+token+"/", 1)
}

// Page is a part of the account's videos.
type Page struct {
	Videos []Video
	// More is whether there may be others after these.
	More bool
}

// Query chooses among the videos.
type Query struct {
	// Search looks for a part of the name. Cloudflare calls it slow in a large library.
	Search string
	// Input keeps the recordings of a live input.
	Input string
}

// Storage is how many minutes of video the account stores, of those it pays for.
type Storage struct{ Minutes, Limit, Videos int }

// Client reads and changes the videos and live inputs of accounts.
type Client struct {
	session *session.Session
	videos  *cfstream.StreamService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, videos: cfstream.NewStreamService(s.Options()...)}
}

func videoOf(v cfstream.Video) Video {
	out := Video{ID: v.UID, Creator: v.Creator, Created: v.Created, Size: int64(v.Size), State: State(v.Status.State), Problem: cmp.Or(v.Status.ErrorReasonText, v.Status.ErrorReasonCode), Signed: v.RequireSignedURLs,
		Origins: v.AllowedOrigins, HLS: v.Playback.Hls, DASH: v.Playback.Dash, Watch: v.Preview, Thumbnail: v.Thumbnail, Input: v.LiveInput, Deletes: v.ScheduledDeletion}
	out.Width, out.Height = int(max(v.Input.Width, 0)), int(max(v.Input.Height, 0))
	out.Length = time.Duration(max(v.Duration, 0) * float64(time.Second))
	out.Percent, _ = strconv.ParseFloat(v.Status.PctComplete, 64)
	out.meta, out.Name = metaOf(v.JSON.Meta.Raw())
	return out
}

// metaOf is what raw holds, and the name in it.
func metaOf(raw string) (meta map[string]json.RawMessage, name string) {
	_ = json.Unmarshal([]byte(raw), &meta)
	_ = json.Unmarshal(meta["name"], &name)
	return meta, name
}

// named is meta with another name, without one where name is empty. What stands there stays when the name is the same, as it may be no text.
func named(meta map[string]json.RawMessage, name string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range meta {
		out[k] = v
	}
	old := ""
	if _ = json.Unmarshal(meta["name"], &old); name == old {
		return out
	}
	if delete(out, "name"); name != "" {
		out["name"], _ = json.Marshal(name)
	}
	return out
}

// List returns the videos that q chooses and that come after have, the newest first; without any it begins.
func (c *Client) List(ctx context.Context, accountID string, q Query, have []Video) (Page, error) {
	limit := perPage
	if q.Input != "" {
		limit = recordingsPerPage
	}
	params := cfstream.StreamListParams{AccountID: sdk.String(accountID), Limit: sdk.Int(int64(limit))}
	if q.Search != "" {
		params.Search = sdk.String(q.Search)
	}
	if q.Input != "" {
		params.LiveInputID = sdk.String(q.Input)
	}
	if len(have) > 0 {
		// The time goes out in whole seconds, so this asks again for those of the last one's second.
		params.End.Value, params.End.Present = have[len(have)-1].Created.Add(time.Second), true
	}
	found, err := c.videos.List(ctx, params)
	if err != nil {
		return Page{}, err
	}
	known := map[string]bool{}
	for _, v := range have {
		known[v.ID] = true
	}
	var p Page
	for _, v := range found.Result {
		if !known[v.UID] {
			p.Videos = append(p.Videos, videoOf(v))
		}
	}
	p.More = len(found.Result) >= limit && len(p.Videos) > 0
	return p, nil
}

// Storage returns how much the account stores.
func (c *Client) Storage(ctx context.Context, accountID string) (Storage, error) {
	u, err := c.videos.Videos.StorageUsage(ctx, cfstream.VideoStorageUsageParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Storage{}, err
	}
	return Storage{Minutes: int(u.TotalStorageMinutes), Limit: int(u.TotalStorageMinutesLimit), Videos: int(u.VideoCount)}, nil
}

// Get returns a video.
func (c *Client) Get(ctx context.Context, accountID, id string) (Video, error) {
	v, err := c.videos.Get(ctx, url.PathEscape(id), cfstream.StreamGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Video{}, err
	}
	return videoOf(*v), nil
}

// Edit reads the video again, has change edit its Name, Signed and Origins and saves the result, so that what else the account keeps with it stays. An error of change saves nothing.
func (c *Client) Edit(ctx context.Context, accountID, id string, change func(*Video) error) (Video, error) {
	v, err := c.Get(ctx, accountID, id)
	if err != nil {
		return Video{}, err
	}
	if err := change(&v); err != nil {
		return Video{}, err
	}
	params := cfstream.StreamEditParams{AccountID: sdk.String(accountID), RequireSignedURLs: sdk.Bool(v.Signed)}
	params.Meta.Value, params.Meta.Present = named(v.meta, v.Name), true
	params.AllowedOrigins.Value, params.AllowedOrigins.Present = append([]cfstream.AllowedOriginsParam{}, v.Origins...), true
	saved, err := c.videos.Edit(ctx, url.PathEscape(id), params)
	if err != nil {
		return Video{}, err
	}
	if saved.UID == "" {
		return v, nil
	}
	return videoOf(*saved), nil
}

// Delete removes a video.
func (c *Client) Delete(ctx context.Context, accountID, id string) error {
	return session.Gone(c.videos.Delete(ctx, url.PathEscape(id), cfstream.StreamDeleteParams{AccountID: sdk.String(accountID)}))
}

// ErrTooLarge is a file over MaxFile.
var ErrTooLarge = errors.New("the file is larger than one request to Stream may be")

// Upload is a video's file.
type Upload struct {
	File io.Reader
	// Size is how many bytes File has.
	Size int64
	// Name is the file's own.
	Name string
	// Progress, when set, hears how much of the request went out so far. It runs on another goroutine.
	Progress func(sent int64)
}

type counter struct {
	io.Reader
	sent   int64
	report func(int64)
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	if c.sent += int64(n); c.report != nil && n > 0 {
		c.report(c.sent)
	}
	return n, err
}

// Upload stores a file, which Cloudflare then encodes.
func (c *Client) Upload(ctx context.Context, accountID string, u Upload) (Video, error) {
	if u.Size > MaxFile {
		return Video{}, ErrTooLarge
	}
	var frame bytes.Buffer
	form := multipart.NewWriter(&frame)
	if _, err := form.CreateFormFile("file", u.Name); err != nil {
		return Video{}, err
	}
	head := bytes.Clone(frame.Bytes())
	frame.Reset()
	if err := form.Close(); err != nil {
		return Video{}, err
	}
	body := &counter{Reader: io.MultiReader(bytes.NewReader(head), io.LimitReader(u.File, u.Size), &frame), report: u.Progress}
	size := int64(len(head)+frame.Len()) + u.Size
	var made struct {
		Result cfstream.Video `json:"result"`
	}
	// The SDK means its method for uploads with tus, which these options undo. A reader goes out in chunks unless the request says how long it is.
	err := c.videos.New(ctx, cfstream.StreamNewParams{AccountID: sdk.String(accountID)}, session.Once(), option.WithResponseBodyInto(&made), option.WithRequestBody(form.FormDataContentType(), body), option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
		req.ContentLength = size
		return next(req)
	}))
	if err != nil {
		return Video{}, err
	}
	return videoOf(made.Result), nil
}

// Fetch is a video on the web for Cloudflare to store.
type Fetch struct {
	Address, Name string
	Signed        bool
	Origins       []string
}

// Fetch has Cloudflare get a video from an address.
func (c *Client) Fetch(ctx context.Context, accountID string, f Fetch) (Video, error) {
	params := cfstream.CopyNewParams{AccountID: sdk.String(accountID), URL: sdk.String(f.Address), RequireSignedURLs: sdk.Bool(f.Signed)}
	if f.Name != "" {
		params.Meta.Value, params.Meta.Present = map[string]string{"name": f.Name}, true
	}
	if len(f.Origins) > 0 {
		params.AllowedOrigins.Value, params.AllowedOrigins.Present = f.Origins, true
	}
	v, err := c.videos.Copy.New(ctx, params, session.Once())
	if err != nil {
		return Video{}, err
	}
	return videoOf(*v), nil
}

// Token returns what stands in the place of the ID in the addresses of a video or live input that only signed ones show, and works until then, a day from now at most. downloads has it open the downloads too.
func (c *Client) Token(ctx context.Context, accountID, id string, until time.Time, downloads bool) (string, error) {
	t, err := c.videos.Token.New(ctx, url.PathEscape(id), cfstream.TokenNewParams{AccountID: sdk.String(accountID), Exp: sdk.Int(until.Unix()), Downloadable: sdk.Bool(downloads)}, session.Once())
	if err != nil {
		return "", err
	}
	return t.Token, nil
}

// Picture reads a thumbnail as a browser would: the credentials stay out of the request.
func (c *Client) Picture(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.session.HTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the thumbnail's address answers %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxPicture))
}

// Progress is how far something is that Cloudflare makes of a video.
type Progress string

const (
	Done    Progress = "ready"
	Working Progress = "inprogress"
	Broken  Progress = "error"
)

// Caption is a video's captions in one language.
type Caption struct {
	// Language is a BCP 47 tag, such as "en", and Label what the player calls it.
	Language, Label string
	// Generated captions are written by a model that listens to the video.
	Generated bool
	Status    Progress
}

// GeneratedLanguages are those that Generate knows.
var GeneratedLanguages = []string{"cs", "nl", "en", "fr", "de", "it", "ja", "ko", "pl", "pt", "ru", "es"}

func captionOf(c cfstream.Caption) Caption {
	return Caption{Language: c.Language, Label: c.Label, Generated: c.Generated, Status: Progress(c.Status)}
}

// Captions returns the captions of a video.
func (c *Client) Captions(ctx context.Context, accountID, id string) ([]Caption, error) {
	found, err := c.videos.Captions.Get(ctx, url.PathEscape(id), cfstream.CaptionGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return nil, err
	}
	list := make([]Caption, 0, len(found.Result))
	for _, one := range found.Result {
		list = append(list, captionOf(one))
	}
	return list, nil
}

// Generate has a model write captions in the language spoken in the video. Ones in that language must be deleted first.
func (c *Client) Generate(ctx context.Context, accountID, id, language string) error {
	_, err := c.videos.Captions.Language.New(ctx, url.PathEscape(id), url.PathEscape(language), cfstream.CaptionLanguageNewParams{AccountID: sdk.String(accountID)}, session.Once())
	return err
}

func captionsPath(accountID, id, language string) string {
	return streamPath(accountID, id, "captions", language)
}

// PutCaptions stores file, which is WebVTT, as the captions in language, in the place of those there are.
func (c *Client) PutCaptions(ctx context.Context, accountID, id, language string, file io.Reader) error {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", language+".vtt")
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, file); err != nil {
		return err
	}
	if err := form.Close(); err != nil {
		return err
	}
	resp, err := c.session.Do(ctx, http.MethodPut, captionsPath(accountID, id, language), nil, form.FormDataContentType(), &body)
	if err != nil {
		return err
	}
	return session.Read(resp, nil)
}

// CaptionFile returns the captions in language as WebVTT.
func (c *Client) CaptionFile(ctx context.Context, accountID, id, language string) ([]byte, error) {
	resp, err := c.session.Do(ctx, http.MethodGet, captionsPath(accountID, id, language)+"/vtt", nil, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, maxCaptions))
}

// DeleteCaptions removes the captions in language.
func (c *Client) DeleteCaptions(ctx context.Context, accountID, id, language string) error {
	_, err := c.videos.Captions.Language.Delete(ctx, url.PathEscape(id), url.PathEscape(language), cfstream.CaptionLanguageDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Kind is what a download has.
type Kind string

const (
	// WithPicture is an MP4 file, and SoundOnly an M4A one.
	WithPicture Kind = "default"
	SoundOnly   Kind = "audio"
)

// Download is a file of the whole video for others to keep.
type Download struct {
	Kind    Kind
	Status  Progress
	Percent float64
	Address string
}

// Downloads returns the downloads the video has, at most one of each kind.
func (c *Client) Downloads(ctx context.Context, accountID, id string) ([]Download, error) {
	// A video without any may have none for an answer, which is no failure.
	var raw json.RawMessage
	if err := c.session.JSON(ctx, http.MethodGet, streamPath(accountID, id, "downloads"), nil, nil, &raw); err != nil || raw == nil {
		return nil, err
	}
	var found map[Kind]*struct {
		Status          Progress `json:"status"`
		PercentComplete float64  `json:"percentComplete"`
		URL             string   `json:"url"`
	}
	if err := json.Unmarshal(raw, &found); err != nil {
		return nil, err
	}
	var list []Download
	for _, kind := range []Kind{WithPicture, SoundOnly} {
		if d := found[kind]; d != nil {
			list = append(list, Download{Kind: kind, Status: d.Status, Percent: d.PercentComplete, Address: d.URL})
		}
	}
	return list, nil
}

// CreateDownload has Cloudflare make a download, which takes a while.
func (c *Client) CreateDownload(ctx context.Context, accountID, id string, kind Kind) error {
	return c.session.JSON(ctx, http.MethodPost, streamPath(accountID, id, "downloads", string(kind)), nil, nil, nil)
}

// DeleteDownload removes a download. Its address stops working.
func (c *Client) DeleteDownload(ctx context.Context, accountID, id string, kind Kind) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, streamPath(accountID, id, "downloads", string(kind)), nil, nil, nil))
}

func streamPath(accountID string, parts ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/stream"
	for _, part := range parts {
		p += "/" + url.PathEscape(part)
	}
	return p
}

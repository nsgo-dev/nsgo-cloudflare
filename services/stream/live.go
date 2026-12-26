package stream

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfstream "github.com/cloudflare/cloudflare-go/v7/stream"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Input is where a broadcaster sends live video to. What Inputs leaves out is Record and all that follows it.
type Input struct {
	ID, Name string
	Created  time.Time
	// Enabled inputs take a broadcast.
	Enabled bool
	// Record has a broadcast shown at the addresses below and kept as a video.
	Record bool
	// Signed and Origins limit who sees the broadcasts, as they do for a Video.
	Signed  bool
	Origins []string
	// KeepDays is how long a recording is kept, 0 for as long as nobody deletes it.
	KeepDays int
	// State is how the connection of the broadcaster is, such as "connected", empty before the first one.
	State string
	// Rotated is when the keys were last made anew, zero for never.
	Rotated time.Time
	// RTMPS, SRT and WebRTC are where to send the video. They hold the keys: who has one can broadcast.
	RTMPS  RTMPS
	SRT    SRT
	WebRTC string
	// HLS, DASH and WebRTCPlay are where the broadcast is watched.
	HLS, DASH, WebRTCPlay string

	meta      map[string]json.RawMessage
	recording map[string]json.RawMessage
}

// RTMPS is what a broadcasting program asks for.
type RTMPS struct{ URL, Key string }

// SRT is what a broadcasting program asks for.
type SRT struct{ URL, StreamID, Passphrase string }

// Player is the address of Stream's own player with what is broadcast now, "" while the input has none.
func (i Input) Player() string { return player(i.HLS, i.ID) }

// Embed is the HTML that shows the player at address in a page.
func (i Input) Embed(address string) string { return embed(address, 0, 0) }

// input is an Input on the wire. The SDK takes the status for a text, where Cloudflare sends an object.
type input struct {
	UID         string          `json:"uid"`
	Created     time.Time       `json:"created"`
	Enabled     *bool           `json:"enabled"`
	Meta        json.RawMessage `json:"meta"`
	Recording   json.RawMessage `json:"recording"`
	KeepDays    float64         `json:"deleteRecordingAfterDays"`
	Status      json.RawMessage `json:"status"`
	KeysRotated time.Time       `json:"keysRotatedAt"`
	RTMPS       struct {
		URL       string `json:"url"`
		StreamKey string `json:"streamKey"`
	} `json:"rtmps"`
	SRT struct {
		URL        string `json:"url"`
		StreamID   string `json:"streamId"`
		Passphrase string `json:"passphrase"`
	} `json:"srt"`
	WebRTC struct {
		URL string `json:"url"`
	} `json:"webRTC"`
	WebRTCPlayback struct {
		URL string `json:"url"`
	} `json:"webRTCPlayback"`
	Playback struct {
		HLS  string `json:"hls"`
		DASH string `json:"dash"`
	} `json:"playback"`
}

func (w input) input() Input {
	out := Input{ID: w.UID, Created: w.Created, Enabled: w.Enabled == nil || *w.Enabled, KeepDays: int(w.KeepDays), State: connection(w.Status), Rotated: w.KeysRotated,
		RTMPS: RTMPS{w.RTMPS.URL, w.RTMPS.StreamKey}, SRT: SRT{w.SRT.URL, w.SRT.StreamID, w.SRT.Passphrase}, WebRTC: w.WebRTC.URL, WebRTCPlay: w.WebRTCPlayback.URL, HLS: w.Playback.HLS, DASH: w.Playback.DASH}
	out.meta, out.Name = metaOf(string(w.Meta))
	_ = json.Unmarshal(w.Recording, &out.recording)
	var mode string
	_ = json.Unmarshal(out.recording["mode"], &mode)
	_ = json.Unmarshal(out.recording["requireSignedURLs"], &out.Signed)
	_ = json.Unmarshal(out.recording["allowedOrigins"], &out.Origins)
	out.Record = mode == string(cfstream.LiveInputRecordingModeAutomatic)
	return out
}

// connection is the state that status tells: the reference has it as a text, and the answers as the state of the connection there is now.
func connection(status json.RawMessage) string {
	var state string
	if json.Unmarshal(status, &state) == nil {
		return state
	}
	var now struct {
		Current struct {
			State string `json:"state"`
		} `json:"current"`
	}
	_ = json.Unmarshal(status, &now)
	return now.Current.State
}

func inputPath(accountID string, parts ...string) string {
	return streamPath(accountID, append([]string{"live_inputs"}, parts...)...)
}

// Inputs returns the account's live inputs, the newest first, and how many there are: Cloudflare sends them at once and knows no pages, so more than it sends cannot be had.
func (c *Client) Inputs(ctx context.Context, accountID string) (list []Input, total int, err error) {
	var found struct {
		LiveInputs []input `json:"liveInputs"`
		Total      int     `json:"total"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, inputPath(accountID), url.Values{"include_counts": {"true"}}, nil, &found); err != nil {
		return nil, 0, err
	}
	for _, one := range found.LiveInputs {
		list = append(list, one.input())
	}
	slices.SortStableFunc(list, func(a, b Input) int { return b.Created.Compare(a.Created) })
	return list, max(found.Total, len(list)), nil
}

// Input returns a live input with its keys.
func (c *Client) Input(ctx context.Context, accountID, id string) (Input, error) {
	var found input
	if err := c.session.JSON(ctx, http.MethodGet, inputPath(accountID, id), nil, nil, &found); err != nil {
		return Input{}, err
	}
	return found.input(), nil
}

// wire is what i has to be set to, with what else the account keeps with it.
func (i Input) wire() map[string]any {
	recording := map[string]any{}
	for k, v := range i.recording {
		recording[k] = v
	}
	recording["mode"], recording["requireSignedURLs"], recording["allowedOrigins"] = cfstream.LiveInputRecordingModeOff, i.Signed, append([]string{}, i.Origins...)
	if i.Record {
		recording["mode"] = cfstream.LiveInputRecordingModeAutomatic
	}
	var keep any
	if i.KeepDays > 0 {
		keep = i.KeepDays
	}
	return map[string]any{"meta": named(i.meta, i.Name), "enabled": i.Enabled, "recording": recording, "deleteRecordingAfterDays": keep}
}

// CreateInput adds a live input with the Name, Enabled, Record, Signed, Origins and KeepDays of i.
func (c *Client) CreateInput(ctx context.Context, accountID string, i Input) (Input, error) {
	var made input
	if err := c.session.JSON(ctx, http.MethodPost, inputPath(accountID), nil, i.wire(), &made); err != nil {
		return Input{}, err
	}
	return made.input(), nil
}

// EditInput reads the input again, has change edit what CreateInput takes and saves the result. An error of change saves nothing.
func (c *Client) EditInput(ctx context.Context, accountID, id string, change func(*Input) error) (Input, error) {
	i, err := c.Input(ctx, accountID, id)
	if err != nil {
		return Input{}, err
	}
	if err := change(&i); err != nil {
		return Input{}, err
	}
	var saved input
	if err := c.session.JSON(ctx, http.MethodPut, inputPath(accountID, id), nil, i.wire(), &saved); err != nil {
		return Input{}, err
	}
	if now := saved.input(); now.ID != "" && now.recording != nil {
		return now, nil
	}
	return i, nil
}

// RotateKeys gives the input new keys and returns it with them. A broadcast with the old ones ends.
func (c *Client) RotateKeys(ctx context.Context, accountID, id string) (Input, error) {
	var now input
	if err := c.session.JSON(ctx, http.MethodPost, inputPath(accountID, id, "rotate_keys"), nil, nil, &now); err != nil {
		return Input{}, err
	}
	return now.input(), nil
}

// DeleteInput removes a live input.
func (c *Client) DeleteInput(ctx context.Context, accountID, id string) error {
	return session.Gone(c.videos.LiveInputs.Delete(ctx, url.PathEscape(id), cfstream.LiveInputDeleteParams{AccountID: cloudflare.F(accountID)}))
}

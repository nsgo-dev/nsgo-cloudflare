// Package d1 shows and changes an account's D1 databases: Client for a program's own use, with statements, table rows, imports, exports, migrations and time travel, and View for an app's screen.
package d1

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	cfd1 "github.com/cloudflare/cloudflare-go/v7/d1"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Database is a D1 database. The API also gives a count of its tables, but calls it inaccurate: Client.Tables lists them.
type Database struct {
	ID, Name string
	// Version is the storage behind it, "production" for any database made since 2024.
	Version string
	// Size is what it takes on disk, in bytes.
	Size    int64
	Created time.Time
	// Jurisdiction is where its data must stay, empty when anywhere.
	Jurisdiction string
	// Replicated reports whether read replication is on: Cloudflare keeps copies around the world, which answer the queries of Workers that use D1's Sessions API. List leaves it out.
	Replicated bool
}

// Location is where a new database runs. The zero value leaves it to Cloudflare, near who asks.
type Location struct {
	// Hint is a region of Hints to run near.
	Hint string
	// Jurisdiction is one of Jurisdictions the data never leaves. It wins over Hint.
	Jurisdiction string
}

// Hints are the regions a Location takes: western and eastern North America, western and eastern Europe, Asia-Pacific and Oceania.
var Hints = []string{"wnam", "enam", "weur", "eeur", "apac", "oc"}

// Jurisdictions are the ones a Location takes: the European Union, the United States and data centres that meet FedRAMP.
var Jurisdictions = []string{"eu", "us", "fedramp"}

// Client reads and changes the databases of accounts.
type Client struct {
	session   *session.Session
	databases *cfd1.DatabaseService
	// pollEvery is how long Export and Import wait between asking how far they are.
	pollEvery time.Duration
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, databases: cfd1.NewDatabaseService(s.Options()...), pollEvery: time.Second}
}

func databaseOf(d *cfd1.D1) Database {
	return Database{ID: d.UUID, Name: d.Name, Version: d.Version, Size: int64(d.FileSize), Created: d.CreatedAt, Jurisdiction: string(d.Jurisdiction), Replicated: d.ReadReplication.Mode == cfd1.D1ReadReplicationModeAuto}
}

type databaseJSON struct {
	UUID         string    `json:"uuid"`
	Name         string    `json:"name"`
	Version      string    `json:"version"`
	FileSize     float64   `json:"file_size"`
	CreatedAt    time.Time `json:"created_at"`
	Jurisdiction string    `json:"jurisdiction"`
}

func (d *databaseJSON) database() Database {
	return Database{ID: d.UUID, Name: d.Name, Version: d.Version, Size: int64(d.FileSize), Created: d.CreatedAt, Jurisdiction: d.Jurisdiction}
}

// List returns every database of the account, by name.
func (c *Client) List(ctx context.Context, accountID string) ([]Database, error) {
	var list []Database
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []databaseJSON `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		params := cfd1.DatabaseListParams{AccountID: sdk.String(accountID), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(100.0)}
		var resp *http.Response
		if _, err := c.databases.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 {
			capHint := len(page.Result)
			if page.Info.TotalCount > capHint {
				capHint = min(page.Info.TotalCount, 100000)
			}
			list = make([]Database, len(page.Result), capHint)
			for i := range page.Result {
				list[i] = page.Result[i].database()
			}
			if page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages {
				break
			}
			continue
		}
		if seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for i := range list {
				if list[i].ID != "" {
					seen[list[i].ID] = struct{}{}
				}
			}
		}
		added := 0
		for i := range page.Result {
			d := page.Result[i].database()
			if d.ID != "" {
				if _, dup := seen[d.ID]; dup {
					continue
				}
				seen[d.ID] = struct{}{}
			}
			list = append(list, d)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Database{}
	}
	slices.SortFunc(list, func(a, b Database) int {
		return cmp.Or(input.CompareFold(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}

// Get returns the database databaseID.
func (c *Client) Get(ctx context.Context, accountID, databaseID string) (Database, error) {
	d, err := c.databases.Get(ctx, databaseID, cfd1.DatabaseGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Database{}, err
	}
	return databaseOf(d), nil
}

// Create makes an empty database called name. It is not tried again by itself: when only the answer is lost, the database is there, and a second try would be refused for having its name.
func (c *Client) Create(ctx context.Context, accountID, name string, at Location) (Database, error) {
	p := cfd1.DatabaseNewParams{AccountID: sdk.String(accountID), Name: sdk.String(name)}
	if at.Jurisdiction != "" {
		p.Jurisdiction.Value, p.Jurisdiction.Present = cfd1.DatabaseNewParamsJurisdiction(at.Jurisdiction), true
	} else if at.Hint != "" {
		p.PrimaryLocationHint.Value, p.PrimaryLocationHint.Present = cfd1.DatabaseNewParamsPrimaryLocationHint(at.Hint), true
	}
	d, err := c.databases.New(ctx, p, session.Once())
	if err != nil {
		return Database{}, err
	}
	return databaseOf(d), nil
}

// Delete removes a database with all it holds, which Undelete brings back for UndeleteFor.
func (c *Client) Delete(ctx context.Context, accountID, databaseID string) error {
	_, err := c.databases.Delete(ctx, databaseID, cfd1.DatabaseDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// UndeleteFor is how long after its deletion a database can be brought back.
const UndeleteFor = 7 * 24 * time.Hour

// ErrDatabaseID is returned for a text that is not the ID of a database.
var ErrDatabaseID = errors.New("d1: not the ID of a database")

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// ValidDatabaseID reports whether id is written as the ID of a database.
func ValidDatabaseID(id string) bool { return uuid.MatchString(id) }

// Undelete brings a deleted database back with all it held, called name, or as before when that is empty. It takes the database's ID, which no list has once it is deleted, and another name when a database has taken the old one since. Time travel does not go back to before it.
func (c *Client) Undelete(ctx context.Context, accountID, id, name string) (Database, error) {
	if !ValidDatabaseID(id) {
		return Database{}, ErrDatabaseID
	}
	p := cfd1.DatabaseUndeleteParams{AccountID: sdk.String(accountID)}
	if name != "" {
		p.NewName = sdk.String(name)
	}
	d, err := c.databases.Undelete(ctx, id, p)
	if err != nil {
		return Database{}, err
	}
	return databaseOf(d), nil
}

// SetReplication turns read replication on or off. Copies may answer for up to a day after it is off.
func (c *Client) SetReplication(ctx context.Context, accountID, databaseID string, on bool) error {
	mode := cfd1.DatabaseEditParamsReadReplicationModeDisabled
	if on {
		mode = cfd1.DatabaseEditParamsReadReplicationModeAuto
	}
	params := cfd1.DatabaseEditParams{AccountID: sdk.String(accountID)}
	replication := cfd1.DatabaseEditParamsReadReplication{}
	replication.Mode.Value, replication.Mode.Present = mode, true
	params.ReadReplication.Value, params.ReadReplication.Present = replication, true
	_, err := c.databases.Edit(ctx, databaseID, params)
	return err
}

// Bookmark returns the name of the database's state at a time, the nearest one before it, or of its state now for the zero time. Cloudflare keeps 30 days, 7 on the free plan.
func (c *Client) Bookmark(ctx context.Context, accountID, databaseID string, at time.Time) (string, error) {
	p := cfd1.DatabaseTimeTravelGetBookmarkParams{AccountID: sdk.String(accountID)}
	if !at.IsZero() {
		p.Timestamp.Value, p.Timestamp.Present = at.UTC(), true
	}
	b, err := c.databases.TimeTravel.GetBookmark(ctx, databaseID, p)
	if err != nil {
		return "", err
	}
	return b.Bookmark, nil
}

// Restore puts the database back to the state bookmark names, dropping what was written since and cancelling the statements running. It returns the bookmark of the state it replaced, which undoes it. It is not tried again by itself: a second restore would answer with the bookmark of what the first one made. A program that may lose the answer asks Bookmark first.
func (c *Client) Restore(ctx context.Context, accountID, databaseID, bookmark string) (previous string, err error) {
	if bookmark == "" {
		return "", errors.New("d1: no bookmark to restore")
	}
	r, err := c.databases.TimeTravel.Restore(ctx, databaseID, cfd1.DatabaseTimeTravelRestoreParams{AccountID: sdk.String(accountID), Bookmark: sdk.String(bookmark)}, session.Once())
	if err != nil {
		return "", err
	}
	return r.PreviousBookmark, nil
}

// ExportOptions are what an export holds. The zero value is the whole database.
type ExportOptions struct {
	// Tables are the only ones to export, all when empty.
	Tables []string
	// NoData leaves out the rows, NoSchema the statements that make the tables.
	NoData, NoSchema bool
	// Progress, when set, receives what Cloudflare says as it works, on the goroutine that called Export.
	Progress func(message string)
}

// ErrExportStopped is an export that Cloudflare ended without saying why, and ErrExportDownload one that was made but could not be fetched.
var (
	ErrExportStopped  = errors.New("the export stopped before it was complete")
	ErrExportDownload = errors.New("the export could not be downloaded")
)

// Export writes the database to w as SQL that makes it again. The database answers nothing else while Cloudflare collects it, and one with virtual tables cannot be exported.
func (c *Client) Export(ctx context.Context, accountID, databaseID string, w io.Writer, o ExportOptions) error {
	options := cfd1.DatabaseExportParamsDumpOptions{NoData: sdk.Bool(o.NoData), NoSchema: sdk.Bool(o.NoSchema)}
	options.Tables.Value, options.Tables.Present = append([]string{}, o.Tables...), true
	p := cfd1.DatabaseExportParams{AccountID: sdk.String(accountID)}
	p.OutputFormat.Value, p.OutputFormat.Present = cfd1.DatabaseExportParamsOutputFormatPolling, true
	p.DumpOptions.Value, p.DumpOptions.Present = options, true
	for {
		r, err := c.databases.Export(ctx, databaseID, p)
		if err != nil {
			return err
		}
		if o.Progress != nil {
			for _, m := range r.Messages {
				o.Progress(m)
			}
		}
		switch {
		case r.Status == cfd1.DatabaseExportResponseStatusComplete:
			return c.download(ctx, r.Result.SignedURL, w)
		case r.Status == cfd1.DatabaseExportResponseStatusError || r.Error != "":
			if r.Error == "" {
				return ErrExportStopped
			}
			return errors.New(r.Error)
		case r.AtBookmark == "":
			return ErrExportStopped
		}
		p.CurrentBookmark = sdk.String(r.AtBookmark)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.pollEvery):
		}
	}
}

// download copies a signed URL to w. The URL carries its own signature, and is not the API's: the credentials stay out of the request.
func (c *Client) download(ctx context.Context, signed string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signed, nil)
	if err != nil {
		return ErrExportDownload
	}
	resp, err := c.session.HTTPClient().Do(req)
	if err != nil {
		// The error's own text would hold the signed URL, which is a secret for the hour it lasts.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			return &url.Error{Op: ue.Op, URL: "the export", Err: ue.Err}
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %s", ErrExportDownload, resp.Status)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

package d1

import (
	"cmp"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	cfd1 "github.com/cloudflare/cloudflare-go/v7/d1"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// MaxImport is the largest file Import takes, in bytes.
const MaxImport = 5 << 30

// ErrImportFile is a file that holds no SQL: one with nothing in it, or a database file, whose SQL has to be dumped first. ErrImportSize is one past MaxImport. ErrImportUpload is a file that did not reach Cloudflare whole, ErrImportStopped an import that Cloudflare ended without saying why, and ErrImportForgotten one that is over but may have run or not.
var (
	ErrImportFile      = errors.New("the file holds no SQL")
	ErrImportSize      = errors.New("the file is larger than 5 GB")
	ErrImportUpload    = errors.New("the file could not be uploaded")
	ErrImportStopped   = errors.New("the import stopped before it was complete")
	ErrImportForgotten = errors.New("Cloudflare no longer says how the import ended")
)

// notImporting is what Cloudflare answers a poll once it has forgotten the import.
const notImporting = "Not currently importing anything."

// ImportStage is what Import does now.
type ImportStage uint8

const (
	// ImportReading reads the file for the first time, to give Cloudflare its checksum.
	ImportReading ImportStage = iota
	// ImportUploading sends it.
	ImportUploading
	// ImportRunning has Cloudflare run its statements, which giving up the import no longer stops.
	ImportRunning
)

// ImportProgress is how far Import is.
type ImportProgress struct {
	Stage ImportStage
	// Sent is how many of the file's Size bytes are uploaded.
	Sent, Size int64
	// Message is what Cloudflare says as it works, once it does.
	Message string
}

// Imported is what an import did.
type Imported struct {
	// Statements is how many statements the file had.
	Statements int64
	// Bookmark names the database's state right after them.
	Bookmark string
	Meta     Meta
}

// Import runs the SQL of a file, such as one of Export's, in the database. open opens the file, which is read twice: once for its checksum and once to send it, which is left out where Cloudflare has the file already. progress, when set, receives how far it is, on whichever goroutine is at work. The database answers nothing else while it runs the file, and stays as it was when a statement fails. A program that may want to undo a whole import asks Bookmark first.
func (c *Client) Import(ctx context.Context, accountID, databaseID string, open func() (io.ReadCloser, error), progress func(ImportProgress)) (Imported, error) {
	if progress == nil {
		progress = func(ImportProgress) {}
	}
	progress(ImportProgress{Stage: ImportReading})
	sum, size, err := checksum(ctx, open)
	if err != nil {
		return Imported{}, err
	}
	// Neither is sent again by itself: both may start the import.
	init := cfd1.DatabaseImportParamsBodyInit{Etag: sdk.String(sum)}
	init.Action.Value, init.Action.Present = cfd1.DatabaseImportParamsBodyInitActionInit, true
	r, err := c.importStep(ctx, accountID, databaseID, init, session.Once())
	if err != nil {
		if unsure(err) {
			// The file may be there from before, and then runs although the answer was lost.
			progress(ImportProgress{Stage: ImportRunning, Size: size})
		}
		return Imported{}, err
	}
	if r.UploadURL != "" {
		if err := c.upload(ctx, r.UploadURL, open, sum, size, progress); err != nil {
			return Imported{}, err
		}
		progress(ImportProgress{Stage: ImportRunning, Size: size})
		ingest := cfd1.DatabaseImportParamsBodyIngest{Etag: sdk.String(sum), Filename: sdk.String(r.Filename)}
		ingest.Action.Value, ingest.Action.Present = cfd1.DatabaseImportParamsBodyIngestActionIngest, true
		r, err = c.importStep(ctx, accountID, databaseID, ingest, session.Once())
		if err != nil {
			return Imported{}, err
		}
	}
	// at stays the same for the whole import, and an answer may leave it out.
	at := ""
	for {
		at = cmp.Or(r.AtBookmark, at)
		for _, m := range r.Messages {
			progress(ImportProgress{Stage: ImportRunning, Size: size, Message: m})
		}
		switch {
		case r.Status == cfd1.DatabaseImportResponseStatusComplete:
			m := r.Result.Meta
			return Imported{Statements: int64(r.Result.NumQueries), Bookmark: r.Result.FinalBookmark, Meta: Meta{RowsRead: int64(m.RowsRead), RowsWritten: int64(m.RowsWritten),
				Changes: int64(m.Changes), ChangedDB: m.ChangedDB, Duration: time.Duration(m.Duration * float64(time.Millisecond))}}, nil
		case at == "" || !r.Success:
			return Imported{}, ErrImportStopped
		}
		select {
		case <-ctx.Done():
			return Imported{}, ctx.Err()
		case <-time.After(c.pollEvery):
		}
		poll := cfd1.DatabaseImportParamsBodyPoll{CurrentBookmark: sdk.String(at)}
		poll.Action.Value, poll.Action.Present = cfd1.DatabaseImportParamsBodyPollActionPoll, true
		if r, err = c.importStep(ctx, accountID, databaseID, poll); err != nil {
			return Imported{}, err
		}
	}
}

// ImportError is why Cloudflare did not run an imported file, which left the database as it was.
type ImportError struct{ Message string }

func (e *ImportError) Error() string { return e.Message }

func (c *Client) importStep(ctx context.Context, accountID, databaseID string, step cfd1.DatabaseImportParamsBodyUnion, opts ...option.RequestOption) (*cfd1.DatabaseImportResponse, error) {
	r, err := c.databases.Import(ctx, databaseID, cfd1.DatabaseImportParams{AccountID: sdk.String(accountID), Body: step}, opts...)
	switch {
	case err != nil:
		return nil, err
	case r.Error == notImporting:
		return nil, ErrImportForgotten
	case r.Error != "":
		return nil, &ImportError{r.Error}
	case r.Status == cfd1.DatabaseImportResponseStatusError:
		return nil, ErrImportStopped
	}
	return r, nil
}

// databaseFile begins every database file of SQLite's, which holds no SQL.
const databaseFile = "SQLite format 3"

// checksum is the MD5 of the file, which Cloudflare knows it by, and its size.
func checksum(ctx context.Context, open func() (io.ReadCloser, error)) (string, int64, error) {
	f, err := open()
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h, head := md5.New(), make([]byte, len(databaseFile))
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", 0, err
	}
	if n == 0 || string(head) == databaseFile {
		return "", 0, ErrImportFile
	}
	h.Write(head[:n])
	rest, err := io.Copy(h, io.LimitReader(&reading{ctx: ctx, r: f}, MaxImport+1-int64(n)))
	switch size := int64(n) + rest; {
	case err != nil:
		return "", 0, err
	case size > MaxImport:
		return "", 0, ErrImportSize
	default:
		return hex.EncodeToString(h.Sum(nil)), size, nil
	}
}

// reading is r until ctx ends. sent, when set, receives how much of size was read, at each hundredth of it.
type reading struct {
	ctx        context.Context
	r          io.Reader
	size, done int64
	sent       func(done int64)
}

func (r *reading) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(b)
	before := r.done
	r.done += int64(n)
	if r.sent != nil && r.done*100/r.size != before*100/r.size {
		r.sent(r.done)
	}
	return n, err
}

// upload puts the file at a signed URL. Like download's, the URL is no part of the API and a secret for as long as it lasts.
func (c *Client) upload(ctx context.Context, signed string, open func() (io.ReadCloser, error), sum string, size int64, progress func(ImportProgress)) error {
	f, err := open()
	if err != nil {
		return err
	}
	defer f.Close()
	report := func(sent int64) { progress(ImportProgress{Stage: ImportUploading, Sent: sent, Size: size}) }
	report(0)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, signed, &reading{ctx: ctx, r: f, size: size, sent: report})
	if err != nil {
		return ErrImportUpload
	}
	// The signed URL takes no body of a length it is not told.
	req.ContentLength = size
	resp, err := c.session.HTTPClient().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return fmt.Errorf("%w: %w", ErrImportUpload, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %s", ErrImportUpload, resp.Status)
	}
	// The checksum of what arrived.
	if strings.Trim(resp.Header.Get("ETag"), `"`) != sum {
		return ErrImportUpload
	}
	return nil
}

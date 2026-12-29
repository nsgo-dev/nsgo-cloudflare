package r2

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfr2 "github.com/cloudflare/cloudflare-go/v7/r2"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// MaxUpload is the largest object Upload sends: Cloudflare's API takes 300 MB in one request, and has no upload in parts. Larger objects need R2's S3 API, whose keys are not those of a session.
const MaxUpload int64 = 300 << 20

// ErrTooLarge is an upload over MaxUpload.
var ErrTooLarge = errors.New("the file is over 300 MB, the most Cloudflare's API takes in one upload")

// ErrKey is an object key the API's paths cannot carry: an empty one, "." and "..".
var ErrKey = errors.New("an object's key cannot be empty, \".\" or \"..\"")

// Delimiter parts keys into folders, which R2 itself does not have: a folder is what its objects' keys start with.
const Delimiter = "/"

// Object is an object without its content.
type Object struct {
	Key          string
	Size         int64
	ContentType  string
	ETag         string
	StorageClass string
	Modified     time.Time
}

// Query chooses the objects of a Listing.
type Query struct {
	// Prefix is what the keys start with, a folder's with its slash at the end.
	Prefix string
	// Delimiter gathers the keys that hold it after Prefix into Listing.Folders. Empty lists every key.
	Delimiter string
	// Cursor goes on where an earlier Listing of the same query ended.
	Cursor string
	// Limit is how many objects and folders to return at most, 1000 when 0, which is also Cloudflare's most.
	Limit int
}

// Listing is part of a bucket's keys, in the order of their bytes.
type Listing struct {
	// Folders are whole prefixes, each up to and with the delimiter.
	Folders []string
	Objects []Object
	// Cursor is where the next Listing starts, empty when there is no more.
	Cursor string
}

// Name is the last part of a key or of a folder's prefix, a folder's without its slash.
func Name(key string) string {
	trimmed := strings.TrimSuffix(key, Delimiter)
	return trimmed[strings.LastIndex(trimmed, Delimiter)+1:]
}

// Parent is the folder a key or a folder's prefix is in, with its slash, and empty at the bucket's top.
func Parent(key string) string {
	return key[:strings.LastIndex(strings.TrimSuffix(key, Delimiter), Delimiter)+1]
}

// escapeKey is key as one segment of a URL: Cloudflare reads a slash of a key written as %2F, and would take a "." or ".." between bare slashes for a step in the path.
func escapeKey(key string) (string, error) {
	if key == "" || key == "." || key == ".." {
		return "", ErrKey
	}
	return url.PathEscape(key), nil
}

type objectJSON struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	ETag         string    `json:"etag"`
	Modified     time.Time `json:"last_modified"`
	StorageClass string    `json:"storage_class"`
	HTTP         struct {
		ContentType string `json:"contentType"`
	} `json:"http_metadata"`
}

// Objects lists the part of a bucket q asks for.
func (c *Client) Objects(ctx context.Context, accountID string, bucket Ref, q Query) (Listing, error) {
	params := cfr2.BucketObjectListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(cmp.Or(q.Limit, 1000)))}
	if q.Prefix != "" {
		params.Prefix = sdk.String(q.Prefix)
	}
	if q.Delimiter != "" {
		params.Delimiter = sdk.String(q.Delimiter)
	}
	if q.Cursor != "" {
		params.Cursor = sdk.String(q.Cursor)
	}
	// The SDK's own page leaves out the folders.
	var page struct {
		sdk.Status
		Result []objectJSON `json:"result"`
		Info   struct {
			Cursor    string   `json:"cursor"`
			Folders   []string `json:"delimited"`
			Truncated *bool    `json:"is_truncated"`
		} `json:"result_info"`
	}
	var resp *http.Response
	if _, err := c.buckets.Objects.List(ctx, bucket.path(), params, in(bucket.Jurisdiction, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)...); err != nil {
		return Listing{}, err
	}
	if err := session.Read(resp, &page); err != nil {
		return Listing{}, err
	}
	l := Listing{Folders: page.Info.Folders}
	if page.Info.Truncated == nil || *page.Info.Truncated {
		l.Cursor = page.Info.Cursor
	}
	if len(page.Result) > 0 {
		l.Objects = make([]Object, len(page.Result))
		for i := range page.Result {
			o := &page.Result[i]
			l.Objects[i] = Object{Key: o.Key, Size: o.Size, ContentType: o.HTTP.ContentType, ETag: strings.Trim(o.ETag, `"`), StorageClass: cmp.Or(o.StorageClass, Standard), Modified: o.Modified}
		}
	}
	return l, nil
}

// Exists reports whether there is an object at key.
func (c *Client) Exists(ctx context.Context, accountID string, bucket Ref, key string) (bool, error) {
	// A key comes before every longer one that starts with it.
	l, err := c.Objects(ctx, accountID, bucket, Query{Prefix: key, Limit: 1})
	return err == nil && len(l.Objects) == 1 && l.Objects[0].Key == key, err
}

// Upload is an object to store.
type Upload struct {
	// Key may hold any characters. An object already there is replaced.
	Key string
	// Body is read once as it is sent, so a large file never is in memory as a whole. Size is how many bytes it has, which the API must know first.
	Body io.Reader
	Size int64
	// ContentType is told from Key's extension when empty.
	ContentType string
	// StorageClass is the bucket's own when empty.
	StorageClass string
	// Progress, when set, is called as bytes are sent, on the goroutine that sends them.
	Progress func(sent int64)
}

// TypeOf tells an object's content type from its key's extension, "application/octet-stream" when it says nothing.
func TypeOf(key string) string {
	ext := strings.ToLower(path.Ext(key))
	// What a system knows differs, and these are told wrong or not at all by some.
	switch ext {
	case ".md", ".markdown":
		return "text/markdown; charset=utf-8"
	case ".ts", ".tsx":
		return "text/plain; charset=utf-8"
	case ".log", ".toml", ".ini", ".conf":
		return "text/plain; charset=utf-8"
	case ".yaml", ".yml":
		return "application/yaml"
	}
	return cmp.Or(mime.TypeByExtension(ext), "application/octet-stream")
}

// Upload stores an object and returns what Cloudflare says of it. It fails with ErrTooLarge over MaxUpload without sending anything, and is not tried again by itself, as Body can be read only once.
func (c *Client) Upload(ctx context.Context, accountID string, bucket Ref, u Upload) (Object, error) {
	key, err := escapeKey(u.Key)
	if err != nil {
		return Object{}, err
	}
	if u.Size > MaxUpload {
		return Object{}, ErrTooLarge
	}
	kind := cmp.Or(u.ContentType, TypeOf(u.Key))
	var body io.Reader = http.NoBody
	if u.Size > 0 {
		body = &progressReader{r: u.Body, report: u.Progress}
	}
	params := cfr2.BucketObjectUploadParams{AccountID: sdk.String(accountID)}
	if u.StorageClass != "" {
		params.CfR2StorageClass.Value, params.CfR2StorageClass.Present = cfr2.BucketObjectUploadParamsCfR2StorageClass(u.StorageClass), true
	}
	opts := c.checked(bucket.Jurisdiction, option.WithHeader("Content-Type", kind), session.Once(),
		// The SDK sends a reader in chunks, which Cloudflare refuses: it wants the length first.
		option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
			if req.ContentLength = u.Size; u.Size == 0 {
				req.Body = http.NoBody
			}
			return next(req)
		}))
	res, err := c.buckets.Objects.Upload(ctx, bucket.path(), key, body, params, opts...)
	if err != nil {
		return Object{}, catalogError(err)
	}
	return Object{Key: u.Key, Size: u.Size, ContentType: kind, ETag: strings.Trim(res.Etag, `"`), StorageClass: string(res.StorageClass), Modified: res.Uploaded}, nil
}

// ErrFolderExists is a new folder where keys start with its prefix already.
var ErrFolderExists = errors.New("the bucket has a folder with this name")

// CreateFolder keeps a place for objects to come: an empty object whose key is prefix, which must end in a slash. Cloudflare's dashboard makes a folder so too; R2 itself knows none. It fails with ErrFolderExists where there are such keys, one of which could be an object that this would overwrite.
func (c *Client) CreateFolder(ctx context.Context, accountID string, bucket Ref, prefix string) error {
	if !strings.HasSuffix(prefix, Delimiter) {
		return errors.New("a folder's prefix ends in a slash")
	}
	there, err := c.Objects(ctx, accountID, bucket, Query{Prefix: prefix, Limit: 1})
	if err != nil {
		return err
	}
	if len(there.Objects) > 0 {
		return ErrFolderExists
	}
	_, err = c.Upload(ctx, accountID, bucket, Upload{Key: prefix})
	return err
}

type progressReader struct {
	r      io.Reader
	sent   int64
	report func(int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.sent += int64(n)
	if n > 0 && p.report != nil {
		p.report(p.sent)
	}
	return n, err
}

// Download is an object's content on its way. Close Body when done with it.
type Download struct {
	Body io.ReadCloser
	// Size is how many bytes Body has, -1 when Cloudflare does not say.
	Size        int64
	ContentType string
}

// Download starts reading an object. Its content comes as Body is read; cancelling ctx stops it.
func (c *Client) Download(ctx context.Context, accountID string, bucket Ref, key string) (*Download, error) {
	escaped, err := escapeKey(key)
	if err != nil {
		return nil, err
	}
	// Compressing on the way would hide the size and hand out another content than was stored.
	res, err := c.buckets.Objects.Get(ctx, bucket.path(), escaped, cfr2.BucketObjectGetParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction, option.WithHeader("Accept-Encoding", "identity"))...)
	if err != nil {
		return nil, err
	}
	return &Download{Body: res.Body, Size: res.ContentLength, ContentType: res.Header.Get("Content-Type")}, nil
}

// DeleteObject removes an object. One that is not there is no error; a bucket that is not there is.
func (c *Client) DeleteObject(ctx context.Context, accountID string, bucket Ref, key string) error {
	escaped, err := escapeKey(key)
	if err != nil {
		return err
	}
	_, err = c.buckets.Objects.Delete(ctx, bucket.path(), escaped, cfr2.BucketObjectDeleteParams{AccountID: sdk.String(accountID)}, c.checked(bucket.Jurisdiction)...)
	return goneFrom(catalogError(err))
}

// maxDelete is how many objects Cloudflare deletes in one request.
const maxDelete = 1000

// noSuchKey is Cloudflare's code for an object that is not there.
const noSuchKey = 10007

// DeleteObjects removes objects, a thousand with each request, and returns how many are gone, among them those that were not there. Of a thousand Cloudflare deletes what it can, without naming the keys it had to leave; after such a failure no more are asked for. DeleteFolder is the way for a whole folder.
func (c *Client) DeleteObjects(ctx context.Context, accountID string, bucket Ref, keys []string) (int, error) {
	gone := 0
	for some := range slices.Chunk(keys, maxDelete) {
		body, err := json.Marshal(some)
		if err != nil {
			return gone, err
		}
		// The SDK's method for objects takes one key, and Cloudflare 1,200 requests in five minutes. The one for a bucket sends the same request to a path of ours.
		_, err = c.buckets.Delete(ctx, bucket.path()+"/objects", cfr2.BucketDeleteParams{AccountID: sdk.String(accountID)}, c.checked(bucket.Jurisdiction, option.WithRequestBody("application/json", body))...)
		if err == nil {
			gone += len(some)
			continue
		}
		answer, ok := session.AsAPIError(err)
		if !ok || answer.Status != http.StatusOK {
			return gone, catalogError(err)
		}
		missing, refused := 0, &session.APIError{Status: http.StatusOK}
		for _, p := range answer.Problems {
			if p.Code == noSuchKey {
				missing++
			} else if !slices.Contains(refused.Problems, p) {
				refused.Problems = append(refused.Problems, p)
			}
		}
		if missing > 0 && len(refused.Problems) == 0 {
			gone += len(some)
			continue
		}
		if left := len(answer.Problems) - missing; left > 0 {
			gone += max(len(some)-left, 0)
		}
		return gone, refused
	}
	return gone, nil
}

// Job is Cloudflare deleting many objects by itself.
type Job struct {
	ID string
	// Status is Cloudflare's: ENQUEUED, RUNNING, COMPLETED, FAILED or CANCELLED.
	Status string
	// Deleted is how many objects are gone so far.
	Deleted int64
}

// Done reports whether the job has ended, and OK whether it ended well.
func (j Job) Done() bool { return j.Status != "ENQUEUED" && j.Status != "RUNNING" }

func (j Job) OK() bool { return j.Status == "COMPLETED" }

// DeleteFolder has Cloudflare delete every object whose key starts with prefix, which must end in a slash. The answer comes before the work is done: Job tells how it goes.
func (c *Client) DeleteFolder(ctx context.Context, accountID string, bucket Ref, prefix string) (Job, error) {
	// An empty prefix would empty the bucket.
	if !strings.HasSuffix(prefix, Delimiter) {
		return Job{}, errors.New("a folder's prefix ends in a slash")
	}
	return c.deletePrefix(ctx, accountID, bucket, prefix)
}

// EmptyBucket has Cloudflare delete every object of the bucket, as DeleteFolder does a folder's.
func (c *Client) EmptyBucket(ctx context.Context, accountID string, bucket Ref) (Job, error) {
	return c.deletePrefix(ctx, accountID, bucket, "")
}

type jobJSON struct {
	Result struct {
		ID           string `json:"id"`
		Status       string `json:"status"`
		PrefixDelete struct {
			Deleted int64 `json:"deletedObjects"`
		} `json:"prefixDelete"`
	} `json:"result"`
}

func (j jobJSON) job() Job {
	return Job{ID: j.Result.ID, Status: j.Result.Status, Deleted: j.Result.PrefixDelete.Deleted}
}

func (c *Client) deletePrefix(ctx context.Context, accountID string, bucket Ref, prefix string) (Job, error) {
	var made jobJSON
	request := cfr2.BucketJobNewParamsBodyR2CreatePrefixDeleteJobRequest{Prefix: sdk.String(prefix)}
	request.JobType.Value, request.JobType.Present = cfr2.BucketJobNewParamsBodyR2CreatePrefixDeleteJobRequestJobTypePrefixDelete, true
	_, err := c.buckets.Jobs.New(ctx, bucket.path(), cfr2.BucketJobNewParams{AccountID: sdk.String(accountID), Body: request},
		c.checked(bucket.Jurisdiction, option.WithResponseBodyInto(&made), session.Once())...)
	if err != nil {
		return Job{}, catalogError(err)
	}
	return made.job(), nil
}

// Job returns how a job of the bucket goes.
func (c *Client) Job(ctx context.Context, accountID string, bucket Ref, id string) (Job, error) {
	var got jobJSON
	if _, err := c.buckets.Jobs.Get(ctx, bucket.path(), url.PathEscape(id), cfr2.BucketJobGetParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction, option.WithResponseBodyInto(&got))...); err != nil {
		return Job{}, err
	}
	return got.job(), nil
}

// ErrJobEnded is a job that Cloudflare ended before it was done. Asking after it again changes nothing: DeleteFolder and EmptyBucket start another.
var ErrJobEnded = errors.New("Cloudflare ended the deletion before it was done")

// WaitJob asks after a job every two seconds until it has ended, calling progress, when set, with each answer. A job that did not complete is returned with ErrJobEnded.
func (c *Client) WaitJob(ctx context.Context, accountID string, bucket Ref, id string, progress func(Job)) (Job, error) {
	failures := 0
	for {
		j, err := c.Job(ctx, accountID, bucket, id)
		switch {
		case err == nil:
			failures = 0
			if progress != nil {
				progress(j)
			}
			if j.OK() {
				return j, nil
			}
			if j.Done() {
				return j, ErrJobEnded
			}
		case ctx.Err() != nil:
			return Job{}, ctx.Err()
		default:
			// The job goes on without us, so a dropped connection is no reason to give up.
			if failures++; failures > 3 || session.KindOf(err) == session.KindNotFound || session.KindOf(err) == session.KindForbidden {
				return Job{}, err
			}
		}
		select {
		case <-ctx.Done():
			return Job{}, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// pollInterval is how long WaitJob rests between two questions.
const pollInterval = 2 * time.Second

// DownloadTo writes an object to a file at path, replacing what is there only once all of it has come. progress, when set, gets how many bytes have and how many there are, -1 when Cloudflare does not say, on the calling goroutine.
func (c *Client) DownloadTo(ctx context.Context, accountID string, bucket Ref, key, path string, progress func(received, size int64)) (err error) {
	d, err := c.Download(ctx, accountID, bucket, key)
	if err != nil {
		return err
	}
	defer d.Body.Close()
	f, err := partFile(path)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	body := &progressReader{r: d.Body}
	if progress != nil {
		body.report = func(n int64) { progress(n, d.Size) }
	}
	if _, err = io.Copy(f, body); err != nil {
		return err
	}
	if err = f.Close(); err != nil || f.Name() == path {
		return err
	}
	return os.Rename(f.Name(), path)
}

// partFile creates a file beside path to collect a download in, or path itself where the system lets the app write only that one, as macOS does an app in its sandbox.
func partFile(path string) (*os.File, error) {
	for i := range 100 {
		f, err := os.OpenFile(path+"."+strconv.Itoa(i)+".part", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, os.ErrExist) {
			break
		}
	}
	return os.Create(path)
}

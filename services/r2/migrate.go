package r2

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	cfr2 "github.com/cloudflare/cloudflare-go/v7/r2"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Provider is a store that objects can be copied from.
type Provider string

const (
	AWS   Provider = "aws"
	GCS   Provider = "gcs"
	Azure Provider = "azure"
	// S3 is any other store with an S3 API, and R2 this one, from another bucket.
	S3 Provider = "s3"
	R2 Provider = "r2"
)

// SippyProviders are the stores Sippy copies from, and MigrationProviders those of Super Slurper.
var (
	SippyProviders     = []Provider{AWS, GCS, Azure, S3}
	MigrationProviders = []Provider{AWS, GCS, S3, R2}
)

// Source is where objects are copied from.
type Source struct {
	Provider Provider
	// Bucket is its name, or that of Azure's container. Sippy has the Endpoint in place of it for S3.
	Bucket string
	// Endpoint is the https address of the store's API for S3: that of the bucket for Sippy, and of the whole store for a Migration.
	Endpoint string
	// Region is the bucket's at AWS or S3.
	Region string
	// Prefix is what the keys to copy start with, for a Migration.
	Prefix string
	// Jurisdiction is that of a bucket of R2.
	Jurisdiction string
}

// SourceKey is what a Source is read with: S3Key for AWS, S3 and R2, a service account's email and key for GCS, and a storage account's name and key for Azure. Printing or logging one gives nothing of it.
type SourceKey struct {
	S3Key
	Email, PrivateKey   string
	Account, AccountKey string
}

const hidden = "source key"

// String, Format and LogValue keep the secrets out of what is printed, as those of S3Key do.
func (SourceKey) String() string             { return hidden }
func (SourceKey) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, hidden) }
func (SourceKey) LogValue() slog.Value       { return slog.StringValue(hidden) }

// ErrServiceAccount is text that is not the JSON file of a service account's key, as Google Cloud makes it.
var ErrServiceAccount = errors.New("this is not the JSON file of a service account's key")

// ServiceAccount reads the file Google Cloud makes for the key of a service account.
func ServiceAccount(file string) (SourceKey, error) {
	var in struct {
		Email string `json:"client_email"`
		Key   string `json:"private_key"`
	}
	if json.Unmarshal([]byte(file), &in) != nil || in.Email == "" || in.Key == "" {
		return SourceKey{}, ErrServiceAccount
	}
	return SourceKey{Email: in.Email, PrivateKey: in.Key}, nil
}

// secret is k as both of Cloudflare's services take it for a store of provider.
func (k SourceKey) secret(provider Provider) map[string]any {
	switch provider {
	case GCS:
		return map[string]any{"clientEmail": k.Email, "privateKey": k.PrivateKey}
	case Azure:
		return map[string]any{"accountName": k.Account, "accountKey": k.AccountKey}
	}
	return map[string]any{"accessKeyId": k.ID, "secretAccessKey": k.Secret}
}

// Sippy is whether a bucket copies what is asked of it and not there from another store, and from which.
type Sippy struct {
	On     bool
	Source Source
}

// noSippy is Cloudflare's code for a bucket that never had Sippy.
const noSippy = 10007

// Sippy returns whether the bucket copies objects as they are read.
func (c *Client) Sippy(ctx context.Context, accountID string, bucket Ref) (Sippy, error) {
	got, err := c.buckets.Sippy.Get(ctx, bucket.path(), cfr2.BucketSippyGetParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction)...)
	if e, ok := session.AsAPIError(err); ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == noSippy }) {
		return Sippy{}, nil
	}
	if err != nil || !got.Enabled {
		return Sippy{}, err
	}
	from := got.Source
	return Sippy{On: true, Source: Source{Provider: Provider(from.Provider), Bucket: cmp.Or(from.Bucket, from.Container), Endpoint: from.BucketURL, Region: from.Region}}, nil
}

// TurnOnSippy has the bucket copy what is asked of it and not there from a store read with key, in place of the store it had. Cloudflare writes the copies with into, a key of the bucket's.
func (c *Client) TurnOnSippy(ctx context.Context, accountID string, bucket Ref, from Source, key SourceKey, into S3Key) error {
	source := key.secret(from.Provider)
	source["provider"] = string(from.Provider)
	switch from.Provider {
	case AWS:
		source["bucket"], source["region"] = from.Bucket, from.Region
	case GCS:
		source["bucket"] = from.Bucket
	case Azure:
		source["container"] = from.Bucket
	case S3:
		source["bucketUrl"] = from.Endpoint
	}
	body := cfr2.BucketSippyUpdateParamsBody{}
	body.Source.Value, body.Source.Present = source, true
	body.Destination.Value, body.Destination.Present = map[string]any{"provider": string(R2), "accessKeyId": into.ID, "secretAccessKey": into.Secret}, true
	_, err := c.buckets.Sippy.Update(ctx, bucket.path(), cfr2.BucketSippyUpdateParams{AccountID: sdk.String(accountID), Body: body}, in(bucket.Jurisdiction)...)
	return err
}

// TurnOffSippy has the bucket answer with its own objects alone. Those it copied stay.
func (c *Client) TurnOffSippy(ctx context.Context, accountID string, bucket Ref) error {
	_, err := c.buckets.Sippy.Delete(ctx, bucket.path(), cfr2.BucketSippyDeleteParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction)...)
	return err
}

// States of a Migration.
const (
	MigrationRunning   = "running"
	MigrationPaused    = "paused"
	MigrationAborted   = "aborted"
	MigrationCompleted = "completed"
)

// Migration is a job of Super Slurper, which copies the objects of another store to a bucket at once.
type Migration struct {
	ID   string
	From Source
	Into Ref
	// Overwrite is whether objects that are there already are copied over. They are skipped otherwise.
	Overwrite bool
	Status    string
	// Finished is zero until it is.
	Created, Finished time.Time
}

// Progress is how many objects a Migration has seen, and what became of them.
type Progress struct {
	Status                           string
	Objects, Copied, Skipped, Failed int64
}

// Done is how many objects are dealt with.
func (p Progress) Done() int64 { return p.Copied + p.Skipped + p.Failed }

type migrationJSON struct {
	ID         string
	CreatedAt  string
	FinishedAt string
	Overwrite  bool
	Status     string
	Source     struct{ Vendor, Bucket, Endpoint, Region, PathPrefix, Jurisdiction string }
	Target     struct{ Bucket, Jurisdiction string }
}

func (m migrationJSON) migration() Migration {
	from := Source{Provider: Provider(m.Source.Vendor), Bucket: m.Source.Bucket, Endpoint: m.Source.Endpoint, Region: m.Source.Region, Prefix: m.Source.PathPrefix, Jurisdiction: jurisdictionOf(m.Source.Jurisdiction)}
	// Super Slurper has one name for AWS and for every store like it.
	if from.Provider == S3 && from.Endpoint == "" {
		from.Provider = AWS
	}
	return Migration{ID: m.ID, From: from, Into: Ref{Name: m.Target.Bucket, Jurisdiction: jurisdictionOf(m.Target.Jurisdiction)}, Overwrite: m.Overwrite, Status: m.Status, Created: stamp(m.CreatedAt), Finished: stamp(m.FinishedAt)}
}

func jurisdictionOf(name string) string {
	if name == "default" {
		return ""
	}
	return name
}

// stamp reads a time that the reference calls text and no more. One in no known form is left out.
func stamp(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// migrationPage is how many migrations are asked for at a time.
const migrationPage = 50

// Migrations returns the account's migrations, the newest first.
func (c *Client) Migrations(ctx context.Context, accountID string) ([]Migration, error) {
	list, seen := []Migration{}, map[string]bool{}
	for offset := 0; ; {
		page, err := c.slurper.Jobs.List(ctx, cfr2.SuperSlurperJobListParams{AccountID: sdk.String(accountID), Limit: sdk.Int(migrationPage), Offset: sdk.Int(int64(offset))})
		if err != nil {
			return nil, err
		}
		fresh := 0
		for _, one := range page.Result {
			var m migrationJSON
			if err := json.Unmarshal([]byte(one.JSON.RawJSON()), &m); err != nil {
				return nil, err
			}
			// One that started meanwhile moves the others along.
			if !seen[m.ID] {
				seen[m.ID] = true
				fresh++
				list = append(list, m.migration())
			}
		}
		// A short page says nothing: the reference does not say how many Cloudflare gives at most. One without news is the end, or comes from a server that pays offset no heed.
		if offset += len(page.Result); fresh == 0 {
			slices.SortStableFunc(list, func(a, b Migration) int { return b.Created.Compare(a.Created) })
			return list, nil
		}
	}
}

// Migration returns one of the account's migrations.
func (c *Client) Migration(ctx context.Context, accountID, id string) (Migration, error) {
	got, err := c.slurper.Jobs.Get(ctx, url.PathEscape(id), cfr2.SuperSlurperJobGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Migration{}, err
	}
	var m migrationJSON
	if err := json.Unmarshal([]byte(got.JSON.RawJSON()), &m); err != nil {
		return Migration{}, err
	}
	return m.migration(), nil
}

// Progress returns how far a migration is.
func (c *Client) Progress(ctx context.Context, accountID, id string) (Progress, error) {
	got, err := c.slurper.Jobs.Progress(ctx, url.PathEscape(id), cfr2.SuperSlurperJobProgressParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Progress{}, err
	}
	return Progress{Status: string(got.Status), Objects: got.Objects, Copied: got.TransferredObjects, Skipped: got.SkippedObjects, Failed: got.FailedObjects}, nil
}

var (
	// ErrSource is a source that Cloudflare cannot read with the key it was given.
	ErrSource = errors.New("the source cannot be read with this key")
	// ErrTarget is a bucket that Cloudflare cannot write to with the key it was given.
	ErrTarget = errors.New("the bucket cannot be written to with this key")
)

// Migrate starts copying what m names: From, read with key, Into, written with into. Cloudflare tries both keys first, and nothing starts when one does not work. It returns the migration's ID.
func (c *Client) Migrate(ctx context.Context, accountID string, m Migration, key SourceKey, into S3Key) (string, error) {
	secret := key.secret(m.From.Provider)
	vendor := string(m.From.Provider)
	if m.From.Provider == AWS {
		vendor = string(S3)
	}
	check := cfr2.SuperSlurperConnectivityPrecheckSourceParamsBody{Bucket: sdk.String(m.From.Bucket)}
	check.Vendor.Value, check.Vendor.Present = cfr2.SuperSlurperConnectivityPrecheckSourceParamsBodyVendor(vendor), true
	check.Secret.Value, check.Secret.Present = secret, true
	source := cfr2.SuperSlurperJobNewParamsSource{Bucket: sdk.String(m.From.Bucket)}
	source.Vendor.Value, source.Vendor.Present = cfr2.SuperSlurperJobNewParamsSourceVendor(vendor), true
	source.Secret.Value, source.Secret.Present = secret, true
	if e := m.From.Endpoint; e != "" {
		check.Endpoint, source.Endpoint = sdk.String(e), sdk.String(e)
	}
	if r := m.From.Region; r != "" {
		check.Region, source.Region = sdk.String(r), sdk.String(r)
	}
	if p := m.From.Prefix; p != "" {
		check.PathPrefix, source.PathPrefix = sdk.String(p), sdk.String(p)
	}
	if j := m.From.Jurisdiction; j != "" {
		check.Jurisdiction.Value, check.Jurisdiction.Present = cfr2.SuperSlurperConnectivityPrecheckSourceParamsBodyJurisdiction(j), true
		source.Jurisdiction.Value, source.Jurisdiction.Present = cfr2.SuperSlurperJobNewParamsSourceJurisdiction(j), true
	}
	target := cfr2.SuperSlurperConnectivityPrecheckTargetParams{AccountID: sdk.String(accountID), Bucket: sdk.String(m.Into.Name)}
	target.Vendor.Value, target.Vendor.Present = cfr2.ProviderR2, true
	target.Secret.Value, target.Secret.Present = cfr2.SuperSlurperConnectivityPrecheckTargetParamsSecret{AccessKeyID: sdk.String(into.ID), SecretAccessKey: sdk.String(into.Secret)}, true
	job := cfr2.SuperSlurperJobNewParamsTarget{Bucket: sdk.String(m.Into.Name)}
	job.Vendor.Value, job.Vendor.Present = cfr2.ProviderR2, true
	job.Secret.Value, job.Secret.Present = cfr2.SuperSlurperJobNewParamsTargetSecret{AccessKeyID: sdk.String(into.ID), SecretAccessKey: sdk.String(into.Secret)}, true
	if j := m.Into.Jurisdiction; j != "" {
		target.Jurisdiction.Value, target.Jurisdiction.Present = cfr2.SuperSlurperConnectivityPrecheckTargetParamsJurisdiction(j), true
		job.Jurisdiction.Value, job.Jurisdiction.Present = cfr2.SuperSlurperJobNewParamsTargetJurisdiction(j), true
	}

	if ok, err := c.slurper.ConnectivityPrecheck.Source(ctx, cfr2.SuperSlurperConnectivityPrecheckSourceParams{AccountID: sdk.String(accountID), Body: check}); err != nil {
		return "", err
	} else if ok.ConnectivityStatus == cfr2.SuperSlurperConnectivityPrecheckSourceResponseConnectivityStatusError {
		return "", ErrSource
	}
	if ok, err := c.slurper.ConnectivityPrecheck.Target(ctx, target); err != nil {
		return "", err
	} else if ok.ConnectivityStatus == cfr2.SuperSlurperConnectivityPrecheckTargetResponseConnectivityStatusError {
		return "", ErrTarget
	}
	params := cfr2.SuperSlurperJobNewParams{AccountID: sdk.String(accountID), Overwrite: sdk.Bool(m.Overwrite)}
	params.Source.Value, params.Source.Present = source, true
	params.Target.Value, params.Target.Present = job, true
	made, err := c.slurper.Jobs.New(ctx, params, session.Once())
	if err != nil {
		return "", err
	}
	return made.ID, nil
}

// PauseMigration stops a running migration for a while.
func (c *Client) PauseMigration(ctx context.Context, accountID, id string) error {
	_, err := c.slurper.Jobs.Pause(ctx, url.PathEscape(id), cfr2.SuperSlurperJobPauseParams{AccountID: sdk.String(accountID)}, session.Once())
	return err
}

// ResumeMigration goes on with a paused migration.
func (c *Client) ResumeMigration(ctx context.Context, accountID, id string) error {
	_, err := c.slurper.Jobs.Resume(ctx, url.PathEscape(id), cfr2.SuperSlurperJobResumeParams{AccountID: sdk.String(accountID)}, session.Once())
	return err
}

// AbortMigration ends a migration for good. What it copied stays, and the objects it is copying now are finished.
func (c *Client) AbortMigration(ctx context.Context, accountID, id string) error {
	_, err := c.slurper.Jobs.Abort(ctx, url.PathEscape(id), cfr2.SuperSlurperJobAbortParams{AccountID: sdk.String(accountID)}, session.Once())
	return err
}

// ValidEndpoint reports whether text is an address a store's API can have.
func ValidEndpoint(text string) bool {
	u, err := url.Parse(strings.TrimSpace(text))
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

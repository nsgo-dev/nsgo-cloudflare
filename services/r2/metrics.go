package r2

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Period is the time a bucket's numbers cover, up to now.
type Period uint8

const (
	// Last24Hours comes by the hour.
	Last24Hours Period = iota
	// Last7Days and Last30Days come by the day, in UTC.
	Last7Days
	Last30Days
)

// Series is a number over a period: one of Values from each of Times on, the oldest first and none left out.
type Series struct {
	Period Period
	Times  []time.Time
	Values []float64
	// Total is their sum, 0 for sizes and counts, which do not add up.
	Total float64
}

// Operations counts the requests R2 bills for. Those it does not, such as deletions, are in neither.
type Operations struct {
	// ClassA is of those that write or list, ClassB of those that read.
	ClassA, ClassB Series
}

// Held is how much is in a bucket over a period, by the largest measure in each hour or day of each storage class; where there was none it is the last one's.
type Held struct {
	// Size is in bytes, metadata included.
	Size, Objects Series
	// Measured is whether there was a measure at all.
	Measured bool
}

// Bandwidth is the bytes that went out of a bucket and into it. Cloudflare leaves out transfers of less than 100 KiB.
type Bandwidth struct {
	Downloaded, Uploaded Series
}

// The operations of each class in R2's price list.
var (
	classA = []string{"ListBuckets", "PutBucket", "ListObjects", "PutObject", "CopyObject", "CompleteMultipartUpload", "CreateMultipartUpload", "LifecycleStorageTierTransition", "ListMultipartUploads", "UploadPart", "UploadPartCopy", "ListParts", "PutBucketEncryption", "PutBucketCors", "PutBucketLifecycleConfiguration"}
	classB = []string{"HeadBucket", "HeadObject", "GetObject", "UsageSummary", "GetBucketEncryption", "GetBucketLocation", "GetBucketCors", "GetBucketLifecycleConfiguration"}
)

// times are the starts of the period's hours or days, with the dimension that groups by them and how it is written.
func (p Period) times(now time.Time) (times []time.Time, dimension, layout string) {
	now = now.UTC()
	if p == Last24Hours {
		times = make([]time.Time, 24)
		for i := range times {
			times[i] = now.Truncate(time.Hour).Add(time.Duration(i-23) * time.Hour)
		}
		return times, "datetimeHour", time.RFC3339
	}
	times = make([]time.Time, 7)
	if p == Last30Days {
		times = make([]time.Time, 30)
	}
	for i := range times {
		times[i] = time.Date(now.Year(), now.Month(), now.Day()+i+1-len(times), 0, 0, 0, 0, time.UTC)
	}
	return times, "date", time.DateOnly
}

// measured is the bucket's name in Cloudflare's analytics.
func (r Ref) measured() string {
	if r.Jurisdiction != "" {
		return r.Jurisdiction + "_" + r.Name
	}
	return r.Name
}

// groupsQuery asks a dataset for a bucket's hours or days. The limit is the most Cloudflare takes, and more than the operations there are in every hour.
const groupsQuery = `query R2($account: string, $bucket: string, $from: Time, $to: Time) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      groups: %s(limit: 10000, filter: {bucketName: $bucket, datetime_geq: $from, datetime_leq: $to}) {
        dimensions { time: %s %s }
        %s
      }
    }
  }
}`

type group struct {
	Dimensions struct {
		Time   string `json:"time"`
		Action string `json:"actionType"`
	} `json:"dimensions"`
	Sum struct {
		Requests float64 `json:"requests"`
		Down     float64 `json:"bytesDownload"`
		Up       float64 `json:"bytesUpload"`
	} `json:"sum"`
	Max struct {
		Objects  float64 `json:"objectCount"`
		Payload  float64 `json:"payloadSize"`
		Metadata float64 `json:"metadataSize"`
	} `json:"max"`
}

// groups gives each every group of a dataset's answer with its place among times, or -1 for one from as much earlier than them as before asks for. Each dataset is a request of its own, so that one the account does not have takes no other with it.
func (c *Client) groups(ctx context.Context, accountID string, bucket Ref, p Period, before time.Duration, dataset, dimensions, fields string, each func(i int, g group)) (times []time.Time, err error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []group `json:"groups"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	err = c.session.GraphQL(ctx, fmt.Sprintf(groupsQuery, dataset, dimension, dimensions, fields), map[string]any{"account": accountID, "bucket": bucket.measured(),
		"from": times[0].Add(-before).Format(time.RFC3339), "to": now.Format(time.RFC3339)}, &data)
	if err != nil {
		return nil, err
	}
	if len(data.Viewer.Accounts) == 0 {
		// Reading this as nothing done would be wrong.
		return nil, errors.New("Cloudflare returned no analytics for this account")
	}
	index := map[int64]int{}
	for i, t := range times {
		index[t.Unix()] = i
	}
	for _, g := range data.Viewer.Accounts[0].Groups {
		at, err := time.Parse(layout, g.Dimensions.Time)
		if err != nil {
			return nil, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		if i, ok := index[at.Unix()]; ok {
			each(i, g)
		} else if at.Before(times[0]) {
			each(-1, g)
		}
	}
	return times, nil
}

func newSeries(p Period) Series {
	times, _, _ := p.times(time.Now())
	return Series{Period: p, Values: make([]float64, len(times))}
}

// latest is the newest of the values.
func (s Series) latest() float64 { return s.Values[len(s.Values)-1] }

func (s *Series) add(i int, v float64) {
	s.Values[i] += v
	s.Total += v
}

// Operations returns how often the bucket was asked for something R2 bills, failures included, though it does not bill those it turned down for their credentials. Cloudflare samples busy buckets, so the numbers are close rather than exact. The credentials need the Account Analytics permission, as for Held and Bandwidth.
func (c *Client) Operations(ctx context.Context, accountID string, bucket Ref, p Period) (Operations, error) {
	o := Operations{ClassA: newSeries(p), ClassB: newSeries(p)}
	times, err := c.groups(ctx, accountID, bucket, p, 0, "r2OperationsAdaptiveGroups", "actionType", "sum { requests }", func(i int, g group) {
		switch {
		case i < 0:
		case slices.Contains(classA, g.Dimensions.Action):
			o.ClassA.add(i, g.Sum.Requests)
		case slices.Contains(classB, g.Dimensions.Action):
			o.ClassB.add(i, g.Sum.Requests)
		}
	})
	if err != nil {
		return Operations{}, err
	}
	o.ClassA.Times, o.ClassB.Times = times, times
	return o, nil
}

// Held returns how much was in the bucket.
func (c *Client) Held(ctx context.Context, accountID string, bucket Ref, p Period) (Held, error) {
	h := Held{Size: newSeries(p), Objects: newSeries(p)}
	read := make([]bool, len(h.Size.Values))
	var size, objects float64
	earlier := ""
	// The first hour may have only a measure from before it. Asked without the storage class, a bucket with objects in two would be as large as the larger of them.
	times, err := c.groups(ctx, accountID, bucket, p, 6*time.Hour, "r2StorageAdaptiveGroups", "storageClass", "max { objectCount payloadSize metadataSize }", func(i int, g group) {
		h.Measured = true
		held := g.Max.Payload + g.Max.Metadata
		if i < 0 {
			// Times of one form sort as text.
			if g.Dimensions.Time > earlier {
				earlier, size, objects = g.Dimensions.Time, 0, 0
			}
			if g.Dimensions.Time == earlier {
				size, objects = size+held, objects+g.Max.Objects
			}
			return
		}
		read[i] = true
		h.Size.Values[i] += held
		h.Objects.Values[i] += g.Max.Objects
	})
	if err != nil {
		return Held{}, err
	}
	h.Size.Times, h.Objects.Times = times, times
	for i := range read {
		if !read[i] {
			h.Size.Values[i], h.Objects.Values[i] = size, objects
		}
		size, objects = h.Size.Values[i], h.Objects.Values[i]
	}
	return h, nil
}

// Bandwidth returns how much was read from the bucket and written to it.
func (c *Client) Bandwidth(ctx context.Context, accountID string, bucket Ref, p Period) (Bandwidth, error) {
	b := Bandwidth{Downloaded: newSeries(p), Uploaded: newSeries(p)}
	times, err := c.groups(ctx, accountID, bucket, p, 0, "r2BandwidthUsageAdaptiveGroups", "", "sum { bytesDownload bytesUpload }", func(i int, g group) {
		if i >= 0 {
			b.Downloaded.add(i, g.Sum.Down)
			b.Uploaded.add(i, g.Sum.Up)
		}
	})
	if err != nil {
		return Bandwidth{}, err
	}
	b.Downloaded.Times, b.Uploaded.Times = times, times
	return b, nil
}

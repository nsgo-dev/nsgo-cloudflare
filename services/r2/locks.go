package r2

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/option"
	cfr2 "github.com/cloudflare/cloudflare-go/v7/r2"
)

// What the Type of a Retention can be.
const (
	RetainAge     = "Age"
	RetainDate    = "Date"
	RetainForever = "Indefinite"
)

// LockRule keeps objects from being deleted and overwritten, those already in the bucket too, by lifecycle rules as by anyone. Where several are for an object, the longest holds.
type LockRule struct {
	// ID is the rule's name, which no other of the bucket's has.
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
	// Prefix is what the keys the rule is for start with, empty for all.
	Prefix    string    `json:"prefix,omitempty"`
	Condition Retention `json:"condition"`
}

// Retention is how long a LockRule keeps an object: until it is MaxAge seconds old when Type is RetainAge, until Date when it is RetainDate, or for as long as the rule is there.
type Retention struct {
	Type   string `json:"type"`
	MaxAge int64  `json:"maxAgeSeconds,omitempty"`
	// Date is a moment as RFC 3339 writes them.
	Date string `json:"date,omitempty"`
}

// Age is MaxAge as a duration.
func (r Retention) Age() time.Duration { return time.Duration(r.MaxAge) * time.Second }

var (
	// ErrLockExists is a LockRule with the ID of another.
	ErrLockExists = errors.New("the bucket has a lock rule with this name")
	// ErrNoLock is a change to a LockRule that is not there.
	ErrNoLock = errors.New("the bucket has no lock rule with this name")
)

// Locks returns the bucket's lock rules.
func (c *Client) Locks(ctx context.Context, accountID string, bucket Ref) (Rules[LockRule], error) {
	var got rulesJSON
	if _, err := c.buckets.Locks.Get(ctx, bucket.path(), cfr2.BucketLockGetParams{AccountID: cloudflare.F(accountID)}, in(bucket.Jurisdiction, option.WithResponseBodyInto(&got))...); err != nil {
		return Rules[LockRule]{}, err
	}
	return parseRules[LockRule](got.Result.Rules)
}

// SetLocks replaces the bucket's lock rules, given as SetCORS's are.
func (c *Client) SetLocks(ctx context.Context, accountID string, bucket Ref, rules string) error {
	body, _, err := rulesBody(rules)
	if err != nil {
		return err
	}
	_, err = c.buckets.Locks.Update(ctx, bucket.path(), cfr2.BucketLockUpdateParams{AccountID: cloudflare.F(accountID)}, in(bucket.Jurisdiction, option.WithRequestBody("application/json", body))...)
	return err
}

// AddLock adds a rule to the bucket's, or fails with ErrLockExists.
func (c *Client) AddLock(ctx context.Context, accountID string, bucket Ref, rule LockRule) error {
	return c.changeLocks(ctx, accountID, bucket, rule.ID, func(rules []json.RawMessage, at int) ([]json.RawMessage, error) {
		if at >= 0 {
			return nil, ErrLockExists
		}
		added, err := json.Marshal(rule)
		return append(rules, added), err
	})
}

// SetLockEnabled turns the rule of that ID on or off, or fails with ErrNoLock.
func (c *Client) SetLockEnabled(ctx context.Context, accountID string, bucket Ref, id string, enabled bool) error {
	return c.changeLocks(ctx, accountID, bucket, id, func(rules []json.RawMessage, at int) ([]json.RawMessage, error) {
		if at < 0 {
			return nil, ErrNoLock
		}
		var rule map[string]json.RawMessage
		if err := json.Unmarshal(rules[at], &rule); err != nil {
			return nil, err
		}
		rule["enabled"], _ = json.Marshal(enabled)
		changed, err := json.Marshal(rule)
		rules[at] = changed
		return rules, err
	})
}

// RemoveLock removes the rule of that ID. One that is not there is no error.
func (c *Client) RemoveLock(ctx context.Context, accountID string, bucket Ref, id string) error {
	return c.changeLocks(ctx, accountID, bucket, id, func(rules []json.RawMessage, at int) ([]json.RawMessage, error) {
		if at < 0 {
			return nil, nil
		}
		return slices.Delete(rules, at, at+1), nil
	})
}

// changeLocks stores what change makes of the rules as they are now, at being where the one of that ID is, or -1; nothing when it returns nil. Cloudflare takes them only as a whole, so the others go back as they came, with what this package does not know in them.
func (c *Client) changeLocks(ctx context.Context, accountID string, bucket Ref, id string, change func(rules []json.RawMessage, at int) ([]json.RawMessage, error)) error {
	select {
	case c.changing <- struct{}{}:
		defer func() { <-c.changing }()
	case <-ctx.Done():
		return ctx.Err()
	}
	now, err := c.Locks(ctx, accountID, bucket)
	if err != nil {
		return err
	}
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(now.JSON), &raw); err != nil {
		return err
	}
	raw, err = change(raw, slices.IndexFunc(now.Rules, func(r LockRule) bool { return r.ID == id }))
	if err != nil || raw == nil {
		return err
	}
	rules, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return c.SetLocks(ctx, accountID, bucket, string(rules))
}

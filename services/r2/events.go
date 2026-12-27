package r2

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfr2 "github.com/cloudflare/cloudflare-go/v7/r2"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// What happens to objects that a Notification can be about: CreateActions store one, also in the place of another, and DeleteActions take one away.
var (
	CreateActions = []string{"PutObject", "CopyObject", "CompleteMultipartUpload"}
	DeleteActions = []string{"DeleteObject", "LifecycleDeletion"}
)

// Notification has a bucket send a message to a queue whenever something happens to an object.
type Notification struct {
	// ID, QueueName and Created are Cloudflare's to give.
	ID        string
	QueueID   string
	QueueName string
	// Actions are of CreateActions and DeleteActions.
	Actions []string
	// Prefix and Suffix are what the keys start and end with, empty for all.
	Prefix, Suffix string
	Description    string
	Created        time.Time
}

// ErrNotification is a Notification without the ID it is removed by.
var ErrNotification = errors.New("the notification has no ID")

// Notifications returns whom the bucket tells of what happens to its objects, by the queue's name.
func (c *Client) Notifications(ctx context.Context, accountID string, bucket Ref) ([]Notification, error) {
	got, err := c.buckets.EventNotifications.List(ctx, bucket.path(), cfr2.BucketEventNotificationListParams{AccountID: sdk.String(accountID)}, in(bucket.Jurisdiction)...)
	if err != nil {
		if goneFrom(err) == nil {
			// It never had any.
			return nil, nil
		}
		return nil, err
	}
	var list []Notification
	for _, q := range got.Queues {
		for _, r := range q.Rules {
			n := Notification{ID: r.RuleID, QueueID: q.QueueID, QueueName: q.QueueName, Prefix: r.Prefix, Suffix: r.Suffix, Description: r.Description}
			n.Created, _ = time.Parse(time.RFC3339, r.CreatedAt)
			for _, a := range r.Actions {
				n.Actions = append(n.Actions, string(a))
			}
			list = append(list, n)
		}
	}
	slices.SortStableFunc(list, func(a, b Notification) int {
		return cmp.Or(strings.Compare(a.QueueName, b.QueueName), a.Created.Compare(b.Created))
	})
	return list, nil
}

// AddNotification adds n to the bucket's. Cloudflare refuses one that would tell of an event another tells of already.
func (c *Client) AddNotification(ctx context.Context, accountID string, bucket Ref, n Notification) error {
	rule := cfr2.BucketEventNotificationUpdateParamsRule{}
	var actions []cfr2.BucketEventNotificationUpdateParamsRulesAction
	for _, a := range n.Actions {
		actions = append(actions, cfr2.BucketEventNotificationUpdateParamsRulesAction(a))
	}
	rule.Actions.Value, rule.Actions.Present = actions, true
	if n.Prefix != "" {
		rule.Prefix = sdk.String(n.Prefix)
	}
	if n.Suffix != "" {
		rule.Suffix = sdk.String(n.Suffix)
	}
	if n.Description != "" {
		rule.Description = sdk.String(n.Description)
	}
	params := cfr2.BucketEventNotificationUpdateParams{AccountID: sdk.String(accountID)}
	params.Rules.Value, params.Rules.Present = []cfr2.BucketEventNotificationUpdateParamsRule{rule}, true
	_, err := c.buckets.EventNotifications.Update(ctx, bucket.path(), n.QueueID, params,
		in(bucket.Jurisdiction, session.Once())...)
	return err
}

// RemoveNotification removes one of the bucket's, by its ID and its queue's.
func (c *Client) RemoveNotification(ctx context.Context, accountID string, bucket Ref, n Notification) error {
	// A request that names none removes them all.
	if n.ID == "" {
		return ErrNotification
	}
	body, err := json.Marshal(map[string][]string{"ruleIds": {n.ID}})
	if err != nil {
		return err
	}
	_, err = c.buckets.EventNotifications.Delete(ctx, bucket.path(), n.QueueID, cfr2.BucketEventNotificationDeleteParams{AccountID: sdk.String(accountID)},
		// The SDK has no field for the IDs.
		in(bucket.Jurisdiction, option.WithRequestBody("application/json", body))...)
	return goneFrom(err)
}

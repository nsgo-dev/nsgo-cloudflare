package r2

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
)

// Key is one of the account's API tokens for R2 alone. Its ID is an Access Key ID of the S3 API.
type Key struct {
	ID, Name string
	// Grants are what the key may do, one for each policy of the token.
	Grants []KeyGrant
	// Status is what it was when Cloudflare was asked.
	Status tokens.Status
	// Expires is zero for a key that does not, and LastUsed for one never used.
	Created, Expires, LastUsed time.Time
}

// KeyGrant lets a key into buckets.
type KeyGrant struct {
	// Write is for changing and deleting besides reading.
	Write bool
	// Admin is for the buckets themselves and their settings besides their objects.
	Admin bool
	// All is for every bucket of the account; else Buckets are the ones.
	All     bool
	Buckets []Ref
}

// NewKey is a key to make. It gets at objects, not at the settings of buckets.
type NewKey struct {
	// Name has up to 120 characters.
	Name string
	KeyGrant
	// Expires is zero for a key that works until it is revoked.
	Expires time.Time
}

// ErrNoBucket is a NewKey for no bucket.
var ErrNoBucket = errors.New("a key needs a bucket to be for, or to be for all")

// ErrNoGrant is that Cloudflare does not offer the permission a new key needs.
var ErrNoGrant = errors.New("Cloudflare offers no permission for objects of R2 that this session may give")

// The kinds of resource a permission for R2 is about, and the groups a new key gets. A group that writes reads and lists too.
const (
	bucketResource  = "com.cloudflare.edge.r2.bucket."
	accountResource = tokens.ScopeAccount + "."
	readObjects     = "Workers R2 Storage Bucket Item Read"
	writeObjects    = "Workers R2 Storage Bucket Item Write"
	readR2          = "Workers R2 Storage Read"
	writeR2         = "Workers R2 Storage Write"
	// groupsOfR2 begins the names of these and of what else R2 has, such as its data catalog.
	groupsOfR2 = "Workers R2 "
	// noJurisdiction stands for none in the name of a bucket's resource.
	noJurisdiction = "default"
)

// Keys returns the account's tokens that are for R2 alone and take part in its S3 API. A token that does more is one as well, but what revoking it stops is not R2's to say; it is in the list of package tokens, as are the user's own.
func (c *Client) Keys(ctx context.Context, accountID string) ([]Key, error) {
	found, err := c.tokens.List(ctx, tokens.Owner{AccountID: accountID})
	if err != nil {
		return nil, err
	}
	list := []Key{}
	for _, t := range found {
		if k, ok := keyOf(t, accountID); ok {
			list = append(list, k)
		}
	}
	return list, nil
}

func keyOf(t tokens.Token, accountID string) (Key, bool) {
	k := Key{ID: t.ID, Name: t.Name, Status: t.State(time.Now()), Created: t.Created, Expires: t.Expires, LastUsed: t.LastUsed}
	for _, p := range t.Policies {
		if p.Deny {
			return Key{}, false
		}
		var g KeyGrant
		storage := false
		for _, group := range p.Groups {
			if !strings.HasPrefix(group.Name, groupsOfR2) {
				return Key{}, false
			}
			g.Write = g.Write || group.Name == writeObjects || group.Name == writeR2
			g.Admin = g.Admin || group.Name == readR2 || group.Name == writeR2
			storage = storage || g.Write || g.Admin || group.Name == readObjects
		}
		if !storage {
			continue
		}
		for _, r := range p.Resources {
			name, bucket := strings.CutPrefix(r.Name, bucketResource)
			switch {
			case strings.HasPrefix(r.Name, accountResource), name == "*":
				g.All = true
			case bucket:
				b, ok := refOf(name, accountID)
				if !ok {
					return Key{}, false
				}
				g.Buckets = append(g.Buckets, b)
			default:
				return Key{}, false
			}
		}
		k.Grants = append(k.Grants, g)
	}
	return k, len(k.Grants) > 0
}

// refOf reads "account_jurisdiction_bucket", in which none of the three has an underscore.
func refOf(name, accountID string) (Ref, bool) {
	parts := strings.Split(name, "_")
	if len(parts) != 3 || parts[0] != accountID {
		return Ref{}, false
	}
	if parts[1] == noJurisdiction {
		parts[1] = ""
	}
	return Ref{Name: parts[2], Jurisdiction: parts[1]}, true
}

// CreateKey makes an API token for objects of R2 and returns it as the S3 API takes it. The secret is in this answer alone: neither Cloudflare nor this package gives it again.
func (c *Client) CreateKey(ctx context.Context, accountID string, k NewKey) (Key, S3Key, error) {
	var on []tokens.Resource
	for _, b := range k.Buckets {
		jurisdiction := b.Jurisdiction
		if jurisdiction == "" {
			jurisdiction = noJurisdiction
		}
		on = append(on, tokens.Resource{Name: bucketResource + accountID + "_" + jurisdiction + "_" + b.Name, Access: "*"})
	}
	if k.All {
		on = []tokens.Resource{{Name: bucketResource + "*", In: accountResource + accountID, Access: "*"}}
	}
	if len(on) == 0 {
		return Key{}, S3Key{}, ErrNoBucket
	}
	owner, name := tokens.Owner{AccountID: accountID}, readObjects
	if k.Write {
		name = writeObjects
	}
	groups, err := c.tokens.Groups(ctx, owner)
	if err != nil {
		return Key{}, S3Key{}, err
	}
	i := slices.IndexFunc(groups, func(g tokens.Group) bool { return g.Name == name })
	if i < 0 {
		return Key{}, S3Key{}, ErrNoGrant
	}
	made, value, err := c.tokens.Create(ctx, owner, tokens.Token{Name: k.Name, Expires: k.Expires, Policies: []tokens.Policy{{Groups: groups[i : i+1], Resources: on}}})
	if err != nil {
		return Key{}, S3Key{}, err
	}
	if value == "" {
		return Key{}, S3Key{}, errors.New("Cloudflare made the key without giving its secret")
	}
	out, _ := keyOf(made, accountID)
	secret := sha256.Sum256([]byte(value))
	return out, S3Key{ID: made.ID, Secret: hex.EncodeToString(secret[:])}, nil
}

// DeleteKey revokes the key, which stops working at once, as do the links signed with it.
func (c *Client) DeleteKey(ctx context.Context, accountID, id string) error {
	return c.tokens.Delete(ctx, tokens.Owner{AccountID: accountID}, id)
}

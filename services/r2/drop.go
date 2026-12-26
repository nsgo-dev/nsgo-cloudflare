package r2

import (
	"github.com/nsgo-dev/nsgo/core"
)

// Drop is files that come to a folder of a bucket from outside the view, such as those that another app shares.
type Drop struct {
	AccountID string
	Bucket    Bucket
	// Prefix is the folder with its slash at the end, empty for the bucket's top.
	Prefix string
	Files  []core.File
}

// DropKey is provided by an app that has files for a View. The View of the account takes what is set there, opens the folder and uploads the files as if they were dropped on it. Over the page of a bucket's rules, which may hold some that are not saved, it uploads them without leaving.
var DropKey = core.NewKey[*core.Signal[*Drop]]("nsgo-cloudflare r2 drop", nil)

// takeDrops follows what the app provides under DropKey.
func (v *view) takeDrops() {
	drops := DropKey.Use(v.cx)
	if drops == nil {
		return
	}
	v.cx.Effect(func() {
		d := drops.Get()
		if d == nil || d.AccountID != v.AccountID {
			return
		}
		drops.Set(nil)
		v.cx.Untrack(func() {
			routes := v.nav.Routes()
			switch routes[len(routes)-1].Page {
			case pageCORS, pageLifecycle, pageLocks:
			default:
				v.open(d.Bucket, d.Prefix)
			}
			(&folder{view: v, bucket: d.Bucket, prefix: d.Prefix}).upload(d.Files, stored{})
		})
	})
}

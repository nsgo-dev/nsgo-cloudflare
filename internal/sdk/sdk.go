// Package sdk makes parameters for cloudflare-go without its root package. An app that embeds a view would pay for that one: importing it links the types of all of Cloudflare's services.
//
// The type of a parameter's field is in an internal package of the SDK, so nothing here can name it, and the compiler infers it from a field. A field of any other type than these four is assigned:
//
//	params.Status.Value, params.Status.Present = zones.ZoneListParamsStatusActive, true
package sdk

import (
	"sync"

	"github.com/cloudflare/cloudflare-go/v7/accounts"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/shared"
)

// Status embeds the top-level success field of Cloudflare's API envelope so session.Read can detect HTTP-200 refusals in the same JSON decode pass.
type Status struct {
	Success *bool `json:"success"`
}

// Failed reports whether the envelope explicitly reported success: false.
func (s *Status) Failed() bool { return s.Success != nil && !*s.Success }

// DeferRefusalHeader is an internal request header stripped by session's checked middleware before the request is sent.
const DeferRefusalHeader = "X-Nsgo-Defer-Refusal"

// DeferRefusal tells the session's checked middleware to skip its upfront refusal scan because the caller will decode the response via session.Read with a struct embedding Status.
var DeferRefusal = option.WithHeader(DeferRefusalHeader, "1")

var (
	text   = shared.RatePlanParam{}.Currency
	flag   = shared.PermissionGrantParam{}.Read
	whole  = accounts.AccountLegacyFlagsEnterpriseZoneQuotaParam{}.Available
	number = accounts.RoleListParams{}.PerPage
)

var (
	// String is a field that sends v.
	String = maker(&text, func(v string) { text.Value, text.Present = v, true })
	// Bool is a field that sends v.
	Bool = maker(&flag, func(v bool) { flag.Value, flag.Present = v, true })
	// Int is a field that sends v.
	Int = maker(&whole, func(v int64) { whole.Value, whole.Present = v, true })
	// Float is a field that sends v.
	Float = maker(&number, func(v float64) { number.Value, number.Present = v, true })
)

// maker returns a function that has set write a value to field, and hands out what is there then. The field is empty again after: a value may be a secret.
func maker[T, F any](field *F, set func(T)) func(v T) F {
	var mu sync.Mutex
	empty := *field
	return func(v T) F {
		mu.Lock()
		defer mu.Unlock()
		set(v)
		made := *field
		*field = empty
		return made
	}
}

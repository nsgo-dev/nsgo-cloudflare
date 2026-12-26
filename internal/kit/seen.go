package kit

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// maxSeen and maxSeenRows bound what a memory holds: how many answers, and how many rows they have together.
const (
	maxSeen     = 100
	maxSeenRows = 20000
)

// memoryKey has what a console's views loaded, provided by the console, and by Root for a view without one.
var memoryKey = core.NewKey[*memory]("nsgo-cloudflare memory", nil)

// memory holds what was loaded, so that a list or an item opened again shows at once while it is read again. It is never written anywhere, and ends with the console, as at sign-out.
type memory struct {
	// seen has the latest used last.
	seen []*seen
	// shown is what each resource of NewResource has now.
	shown map[any]*shown
}

// shown is the answer a resource has, nil before there is one, and what it was asked for last, which may be another list whose answer did not come.
type shown struct {
	*seen
	asked seenKey
}

// seen is an answer: of when it is, and how many writes the session had begun or ended by then.
type seen struct {
	key    seenKey
	value  any
	at     time.Time
	writes int64
	// refused is an answer that takes back the one before it.
	refused bool
}

// seenKey names what was asked: by whom, for what kind of thing, and which.
type seenKey struct {
	session *session.Session
	kind    reflect.Type
	id      string
}

// ProvideMemory has the views in cx share what they load for as long as cx lives.
func ProvideMemory(cx *core.Scope) {
	m := &memory{shown: map[any]*shown{}}
	memoryKey.Provide(cx, m)
	cx.Cleanup(func() { m.seen, m.shown = nil, map[any]*shown{} })
}

// current reports whether nothing the user did since may have changed what s says.
func (s *seen) current() bool { return s.key.session.Writes() == s.writes }

// recall returns the answer to key, unless it is gone or may be wrong.
func (m *memory) recall(key seenKey) *seen {
	i := slices.IndexFunc(m.seen, func(s *seen) bool { return s.key == key })
	if i < 0 {
		return nil
	}
	s := m.seen[i]
	m.seen = slices.Delete(m.seen, i, i+1)
	if !s.current() {
		return nil
	}
	m.seen = append(m.seen, s)
	return s
}

// keep takes s in place of what its key had, and lets go of what was not used for longest where there is no room.
func (m *memory) keep(s *seen) {
	m.seen = slices.DeleteFunc(m.seen, func(o *seen) bool { return o.key == s.key || !o.current() })
	if s.refused || !s.current() || rows(reflect.ValueOf(s.value)) > maxSeenRows {
		return
	}
	m.seen = append(m.seen, s)
	n := 0
	for i, o := range slices.Backward(m.seen) {
		if n += rows(reflect.ValueOf(o.value)); n > maxSeenRows || len(m.seen)-i > maxSeen {
			m.seen = slices.Delete(m.seen, 0, i+1)
			return
		}
	}
}

// rows is how many elements the lists of v have, itself or as fields.
func rows(v reflect.Value) int {
	n := 1
	switch v.Kind() {
	case reflect.Slice, reflect.Map:
		n += v.Len()
	case reflect.Struct:
		for _, field := range v.Fields() {
			n += rows(field)
		}
	}
	return n
}

// since returns how to ask of when r's value is when err keeps it from being read again, zero when that is not known, r was asked for something else since, or err says that it is not so any more. It returns nil for a resource that is not of NewResource.
func (m *memory) since(r any) func(err error) time.Time {
	if m == nil {
		return nil
	}
	s := m.shown[r]
	if s == nil {
		return nil
	}
	return func(err error) time.Time {
		if s.seen != nil && s.key == s.asked && unread(err) && s.current() {
			return s.at
		}
		return time.Time{}
	}
}

// unread reports whether err says nothing about what was asked for: Cloudflare did not answer, asks to wait or has a failure of its own.
func unread(err error) bool {
	switch session.KindOf(err) {
	case session.KindOffline, session.KindRateLimited:
		return true
	case session.KindOther:
		e, ok := session.AsAPIError(err)
		return ok && e.Status >= http.StatusInternalServerError
	}
	return false
}

// NewResource is core.NewResource for what a view shows and a user comes back to. What s loaded for the same id and source before is there from the start, as the value of a resource that is loading again, unless something was written since: any write drops everything, as the deletion of a tunnel changes DNS records too. id tells apart what is of one type T: the account or the zone, and whatever else the source does not say. A T with a secret in it is no such thing.
func NewResource[S, T any](cx *core.Scope, s *session.Session, id string, source func() (S, bool), fetch func(ctx context.Context, source S, info core.ResourceInfo) (T, error)) *core.Resource[T] {
	m := memoryKey.Use(cx)
	if m == nil {
		return core.NewResource(cx, source, fetch)
	}
	key := func(src S) seenKey { return seenKey{s, reflect.TypeFor[T](), fmt.Sprintf("%s %v", id, src)} }
	// arrived is what the last load brought, until the resource has it.
	var arrived atomic.Pointer[seen]
	load := func(ctx context.Context, src S, info core.ResourceInfo) (T, error) {
		answer := &seen{key: key(src), writes: s.Writes()}
		v, err := fetch(ctx, src, info)
		answer.value, answer.at, answer.refused = v, time.Now(), err != nil
		if ctx.Err() == nil && (err == nil || !unread(err)) {
			arrived.Store(answer)
		}
		return v, err
	}
	var first S
	if source != nil {
		first = core.Untracked(cx, func() S { src, _ := source(); return src })
	}
	now := &shown{asked: key(first)}
	now.seen = m.recall(now.asked)
	asks := source
	if source != nil {
		asks = func() (S, bool) {
			src, ok := source()
			if ok {
				now.asked = key(src)
			}
			return src, ok
		}
	}
	var r *core.Resource[T]
	if before := now.seen; before != nil {
		r = core.NewResourceWithValue(cx, before.value.(T), asks, load)
	} else {
		r = core.NewResource(cx, asks, load)
	}
	m.shown[r] = now
	cx.Cleanup(func() { delete(m.shown, r) })
	cx.Effect(func() {
		// An answer may be there before the resource has it.
		if r.Loading() {
			return
		}
		if answer := arrived.Swap(nil); answer != nil {
			m.keep(answer)
			if now.seen = answer; answer.refused {
				now.seen = nil
			}
		}
	})
	return r
}

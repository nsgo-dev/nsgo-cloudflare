package session

import (
	"context"
	"reflect"

	"github.com/cloudflare/cloudflare-go/v7/packages/pagination"
)

// Pager is what the SDK's ListAutoPaging methods return.
type Pager[T any] interface {
	Next() bool
	Current() T
	Err() error
}

type rawJSONer interface {
	RawJSON() string
}

var rawJSONType = reflect.TypeFor[rawJSONer]()

// All reads every page of p, and stops as Until does.
//
// The SDK also asks for pages until an empty one comes, which never does from an endpoint that answers the same page whatever is asked: All ends there. An item that a change elsewhere moved onto the next page is in the list once.
func All[T any](ctx context.Context, p Pager[T]) ([]T, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Run inline when ctx cannot cancel, when p is already wrapped in Until, or for SinglePageAutoPager which never issues network calls in Next.
	if ctx.Done() == nil || isSinglePage(p) || isUntil(p) {
		return collectAll(ctx, p)
	}
	type result struct {
		all []T
		err error
	}
	done := make(chan result, 1)
	go func() {
		all, err := collectAll(ctx, p)
		done <- result{all: all, err: err}
	}()
	select {
	case r := <-done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return r.all, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func isSinglePage[T any](p Pager[T]) bool {
	_, ok := any(p).(*pagination.SinglePageAutoPager[T])
	return ok
}

func isUntil[T any](p Pager[T]) bool {
	_, ok := p.(*until[T])
	return ok
}

func collectAll[T any](ctx context.Context, p Pager[T]) ([]T, error) {
	t := reflect.TypeFor[T]()
	if t != nil && t.Kind() == reflect.Struct {
		if f, ok := t.FieldByName("JSON"); ok && len(f.Index) == 1 && !f.Anonymous && f.Type.Kind() == reflect.Struct && f.Type.Implements(rawJSONType) {
			return collectAllDirectJSON(ctx, p, f.Index[0])
		}
		// Struct without a JSON field: skip reflection and seen map completely.
		return collectAllPlain(ctx, p)
	}
	if t != nil && t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Struct {
		if f, ok := t.Elem().FieldByName("JSON"); ok && len(f.Index) == 1 && !f.Anonymous && f.Type.Kind() == reflect.Struct && f.Type.Implements(rawJSONType) {
			return collectAllPtrJSON(ctx, p, f.Index[0])
		}
		return collectAllPlain(ctx, p)
	}
	if t != nil && t.Kind() != reflect.Interface {
		return collectAllPlain(ctx, p)
	}
	var all []T
	seen := map[string]int{}
	for ctx.Err() == nil && p.Next() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		item := p.Current()
		if raw := rawJSON(item); raw != "" {
			seen[raw]++
			if n := seen[raw]; n == 3 {
				return all, nil
			} else if n > 1 {
				continue
			}
		}
		all = append(all, item)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return all, p.Err()
}

func collectAllDirectJSON[T any](ctx context.Context, p Pager[T], fieldIdx int) ([]T, error) {
	var all []T
	seen := map[string]uint8{}
	// Reuse a single slot and pre-bound interface to read RawJSON without per-item reflection or boxing.
	slot := new(T)
	getter := reflect.ValueOf(slot).Elem().Field(fieldIdx).Addr().Interface().(rawJSONer)
	for ctx.Err() == nil && p.Next() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		*slot = p.Current()
		if raw := getter.RawJSON(); raw != "" {
			n := seen[raw] + 1
			seen[raw] = n
			if n == 3 {
				return all, nil
			} else if n > 1 {
				continue
			}
		}
		all = append(all, *slot)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return all, p.Err()
}

func collectAllPtrJSON[T any](ctx context.Context, p Pager[T], fieldIdx int) ([]T, error) {
	var all []T
	seen := map[string]int{}
	for ctx.Err() == nil && p.Next() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		item := p.Current()
		if v := reflect.ValueOf(item); !v.IsNil() {
			if raw := v.Elem().Field(fieldIdx).Addr().Interface().(rawJSONer).RawJSON(); raw != "" {
				n := seen[raw] + 1
				seen[raw] = n
				if n == 3 {
					return all, nil
				} else if n > 1 {
					continue
				}
			}
		}
		all = append(all, item)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return all, p.Err()
}

func collectAllPlain[T any](ctx context.Context, p Pager[T]) ([]T, error) {
	var all []T
	for ctx.Err() == nil && p.Next() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		all = append(all, p.Current())
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return all, p.Err()
}

// Until is p ending with ctx, whose error it then has. The SDK asks for the pages after the first without the caller's context: a page under way as ctx ends is still read, on a goroutine of its own that nothing waits for, and none after it.
func Until[T any](ctx context.Context, p Pager[T]) Pager[T] {
	return &until[T]{Pager: p, ctx: ctx, inline: ctx.Done() == nil || isSinglePage(p)}
}

type until[T any] struct {
	Pager[T]
	ctx    context.Context
	inline bool
}

func (u *until[T]) Next() bool {
	if u.ctx.Err() != nil {
		return false
	}
	if u.inline {
		return u.Pager.Next()
	}
	more := make(chan bool, 1)
	go func() { more <- u.Pager.Next() }()
	select {
	case m := <-more:
		return m
	case <-u.ctx.Done():
		return false
	}
}

// Err does not ask the pager once ctx ended, since Next may still be at work in it.
func (u *until[T]) Err() error {
	if err := u.ctx.Err(); err != nil {
		return err
	}
	return u.Pager.Err()
}

// rawJSON is what Cloudflare sent for an item of the SDK's, empty for anything else.
func rawJSON(item any) string {
	v := reflect.Indirect(reflect.ValueOf(item))
	if v.Kind() != reflect.Struct {
		return ""
	}
	f := v.FieldByName("JSON")
	if !f.IsValid() || !f.CanInterface() {
		return ""
	}
	if j, ok := f.Interface().(rawJSONer); ok {
		return j.RawJSON()
	}
	return ""
}

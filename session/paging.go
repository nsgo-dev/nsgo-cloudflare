package session

import (
	"context"
	"reflect"
)

// Pager is what the SDK's ListAutoPaging methods return.
type Pager[T any] interface {
	Next() bool
	Current() T
	Err() error
}

// All reads every page of p, and stops as Until does.
//
// The SDK also asks for pages until an empty one comes, which never does from an endpoint that answers the same page whatever is asked: All ends there. An item that a change elsewhere moved onto the next page is in the list once.
func All[T any](ctx context.Context, p Pager[T]) ([]T, error) {
	p = Until(ctx, p)
	var all []T
	seen := map[string]int{}
	for p.Next() {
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

// Until is p ending with ctx, whose error it then has. The SDK asks for the pages after the first without the caller's context: a page under way as ctx ends is still read, on a goroutine of its own that nothing waits for, and none after it.
func Until[T any](ctx context.Context, p Pager[T]) Pager[T] { return &until[T]{Pager: p, ctx: ctx} }

type until[T any] struct {
	Pager[T]
	ctx context.Context
}

func (u *until[T]) Next() bool {
	if u.ctx.Err() != nil {
		return false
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
	if j, ok := f.Interface().(interface{ RawJSON() string }); ok {
		return j.RawJSON()
	}
	return ""
}

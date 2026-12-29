// Package order moves the items of a list whose places are numbers Cloudflare keeps, no two of them the same.
package order

import (
	"fmt"
	"slices"
)

// Item is an item's ID and its number: a lower one is further in front.
type Item struct {
	ID string
	At int64
}

// Moves are the numbers to give, in turn, so that the item id of list, which is in order, stands before the one called before, or last when that is empty. Usually that is one. Where no number is free between two neighbours, those after the place move up first, which keeps the order all along. others hold numbers too, and step is the room left after the last item.
func Moves(list, others []Item, id, before string, step int64) ([]Item, error) {
	i := slices.IndexFunc(list, func(o Item) bool { return o.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("there is no %s to move", id)
	}
	self := list[i]
	// The item keeps its own number until it has moved.
	taken := make(map[int64]bool, len(list)+len(others))
	for _, o := range list {
		taken[o.At] = true
	}
	for _, o := range others {
		taken[o.At] = true
	}
	rest := slices.Delete(slices.Clone(list), i, i+1)
	// free is a number nobody has above low and below high, near their middle.
	free := func(low, high int64) (int64, bool) {
		middle := low + (high-low)/2
		for v := max(middle, low+1); v < high; v++ {
			if !taken[v] {
				return v, true
			}
		}
		for v := middle; v > low; v-- {
			if v < high && !taken[v] {
				return v, true
			}
		}
		return 0, false
	}
	after := func(low int64) int64 {
		v := low + step
		for taken[v] {
			v++
		}
		return v
	}
	at := len(rest)
	if before != "" {
		if at = slices.IndexFunc(rest, func(o Item) bool { return o.ID == before }); at < 0 {
			return nil, fmt.Errorf("there is no %s to go before", before)
		}
	}
	// Cloudflare counts from 1, and an item that is in front already is there with any number.
	low := int64(0)
	if at > 0 {
		low = rest[at-1].At
	}
	if at == len(rest) {
		if at == 0 || self.At > low {
			return nil, nil
		}
		return []Item{{id, after(low)}}, nil
	}
	if (at == 0 || self.At > low) && self.At < rest[at].At {
		return nil, nil
	}
	if v, ok := free(low, rest[at].At); ok {
		return []Item{{id, v}}, nil
	}
	// The last of the items without a gap after it takes the next free number, and each before it the one that leaves.
	last, room := at, int64(0)
	for ; ; last++ {
		if last == len(rest)-1 {
			room = after(rest[last].At)
			break
		}
		if v, ok := free(rest[last].At, rest[last+1].At); ok {
			room = v
			break
		}
	}
	steps := make([]Item, 0, last-at+2)
	for j := last; j >= at; j-- {
		steps = append(steps, Item{rest[j].ID, room})
		room = rest[j].At
	}
	return append(steps, Item{id, room}), nil
}

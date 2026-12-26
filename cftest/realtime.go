package cftest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, realtimeData) }

// realtimeData answers the account's SFU applications and TURN keys. Only the answer that makes one has its secret.
func realtimeData(s *Server) {
	type object = map[string]any
	for path, names := range map[string][]string{"apps": {"acme-calls", "acme-calls-staging"}, "turn_keys": {"production", "office demo"}} {
		var items []object
		made := 0
		add := func(name string, at time.Time) object {
			made++
			n := made*7919 + len(path)*104729 + strings.Count(path, "e")
			o := object{"uid": fmt.Sprintf("%08x5e3a45f034f2a9d6%08x", 0x2b9c5ee7+n, 0x88661035+n*31), "name": name, "created": at.UTC().Format(time.RFC3339Nano), "modified": at.UTC().Format(time.RFC3339Nano)}
			items = append(items, o)
			return o
		}
		for i, name := range names {
			add(name, demoTime.Add(-time.Duration(120-40*i)*24*time.Hour))
		}
		base := "/accounts/{account}/calls/" + path
		on := func(method string, do func(r *Request, i int) Response) {
			s.Handle(method+" "+base+"/{id}", func(r *Request) Response {
				i := slices.IndexFunc(items, func(o object) bool { return o["uid"] == r.PathValue("id") })
				if i < 0 || r.PathValue("account") != AccountID {
					return Refuse(http.StatusNotFound, 10007, "Not found")
				}
				return do(r, i)
			})
		}
		name := func(r *Request) string {
			var in struct{ Name string }
			r.Decode(&in)
			return in.Name
		}
		s.Handle("GET "+base, func(r *Request) Response {
			if r.PathValue("account") != AccountID {
				return Result([]object{})
			}
			return Result(slices.Clone(items))
		})
		s.Handle("POST "+base, func(r *Request) Response {
			o := add(name(r), demoTime)
			whole := object{"secret": "k1" + strings.Repeat("ASucXudeOkXwNPKp", 6) + fmt.Sprintf("%08x", made)}
			for k, v := range o {
				whole[k] = v
			}
			return Result(whole)
		})
		on("GET", func(_ *Request, i int) Response { return Result(items[i]) })
		on("PUT", func(r *Request, i int) Response {
			items[i]["name"], items[i]["modified"] = name(r), demoTime.UTC().Format(time.RFC3339Nano)
			return Result(items[i])
		})
		on("DELETE", func(_ *Request, i int) Response {
			o := items[i]
			items = slices.Delete(items, i, i+1)
			return Result(o)
		})
	}
}

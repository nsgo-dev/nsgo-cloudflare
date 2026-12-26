package cftest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func init() { services = append(services, kvData) }

// kvItem is a key's value in the fake.
type kvItem struct {
	value    []byte
	expires  int64
	metadata json.RawMessage
}

type kvNamespace struct {
	id, title string
	items     map[string]*kvItem
}

// kvData answers Workers KV. The first account has namespaces to start with.
func kvData(s *Server) {
	add := func(account map[string][]*kvNamespace, id, title string) *kvNamespace {
		ns := &kvNamespace{id: s.ID(), title: title, items: map[string]*kvItem{}}
		account[id] = append(account[id], ns)
		return ns
	}
	accounts := map[string][]*kvNamespace{}
	soon := func(d time.Duration) int64 { return time.Now().Add(d + 5*time.Minute).Unix() }

	cache := add(accounts, AccountID, "acme-api-cache")
	cache.items["https://api.example.com/v1/products?page=2&sort=name#top"] = &kvItem{value: []byte(`{"items":[{"sku":"AC-1042","name":"Desk lamp","stock":18,"tags":["light","office"]},{"sku":"AC-1043","name":"Clamp mount","stock":0,"tags":["office"]}],"page":2,"total":37}`), expires: soon(time.Hour), metadata: json.RawMessage(`{"etag":"W/\"7f3a\"","status":200}`)}
	cache.items["https://api.example.com/v1/status"] = &kvItem{value: []byte("ok"), expires: soon(10 * time.Minute)}
	cache.items["rates/latest"] = &kvItem{value: []byte("base,quote,rate\nUSD,EUR,0.92\nUSD,JPY,151.4\n"), expires: soon(24 * time.Hour), metadata: json.RawMessage(`{"source":"ecb"}`)}
	cache.items["offer/50% off & more"] = &kvItem{value: []byte("spring"), expires: soon(7 * 24 * time.Hour)}
	cache.items["挨拶/こんにちは"] = &kvItem{value: []byte("こんにちは、世界\n")}

	assets := add(accounts, AccountID, "acme-docs-assets")
	assets.items["favicon.ico"] = &kvItem{value: append([]byte{0, 0, 1, 0, 1, 0, 16, 16}, make([]byte, 1142)...), metadata: json.RawMessage(`{"contentType":"image/x-icon"}`)}
	assets.items["robots.txt"] = &kvItem{value: []byte("User-agent: *\nDisallow: /drafts/\n"), metadata: json.RawMessage(`{"contentType":"text/plain"}`)}

	flags := add(accounts, AccountID, "feature-flags")
	flags.items["checkout/new-flow"] = &kvItem{value: []byte(`{"enabled":true,"rollout":0.25,"regions":["eu","jp"],"owner":"growth"}`), metadata: json.RawMessage(`{"version":7,"updatedBy":"mika"}`)}
	flags.items["search/semantic"] = &kvItem{value: []byte(`{"enabled":false,"rollout":0}`), metadata: json.RawMessage(`{"version":2,"updatedBy":"jonas"}`)}
	flags.items["banner"] = &kvItem{value: []byte("Maintenance on Sunday, 02:00 UTC"), expires: soon(3 * 24 * time.Hour)}

	sessions := add(accounts, AccountID, "sessions")
	for i := range 1240 {
		name := fmt.Sprintf("session:%05x", 0x10000+i*733)
		sessions.items[name] = &kvItem{value: fmt.Appendf(nil, `{"user":%d,"plan":"pro"}`, 4000+i), expires: soon(time.Duration(i%30+1) * time.Hour)}
	}

	find := func(r *Request) *kvNamespace {
		for _, ns := range accounts[r.PathValue("account")] {
			if ns.id == r.PathValue("ns") {
				return ns
			}
		}
		return nil
	}
	noNamespace := Refuse(http.StatusNotFound, 10013, "namespace not found")
	noKey := Refuse(http.StatusNotFound, 10009, "get: 'key not found'")
	in := func(h func(r *Request, ns *kvNamespace) Response) Handler {
		return func(r *Request) Response {
			ns := find(r)
			if ns == nil {
				return noNamespace
			}
			return h(r, ns)
		}
	}
	describe := func(ns *kvNamespace) map[string]any {
		return map[string]any{"id": ns.id, "title": ns.title, "supports_url_encoding": true}
	}
	refuse := func(message string) *Response {
		resp := Refuse(http.StatusBadRequest, 10021, message)
		return &resp
	}
	// title reads the title a request gives a namespace, or says why it cannot have it.
	title := func(r *Request) (string, *Response) {
		var body struct{ Title string }
		r.Decode(&body)
		switch {
		case body.Title == "" || utf8.RuneCountInString(body.Title) > 512:
			return "", refuse("a namespace's title has 1 to 512 characters")
		case slices.ContainsFunc(accounts[r.PathValue("account")], func(ns *kvNamespace) bool { return ns.title == body.Title }):
			taken := Refuse(http.StatusBadRequest, 10014, "a namespace with this account ID and title already exists")
			return "", &taken
		}
		return body.Title, nil
	}
	const base = "/accounts/{account}/storage/kv/namespaces"

	s.Handle("GET "+base, func(r *Request) Response {
		list := []map[string]any{}
		for _, ns := range accounts[r.PathValue("account")] {
			list = append(list, describe(ns))
		}
		return Page(r, list)
	})
	s.Handle("POST "+base, func(r *Request) Response {
		t, no := title(r)
		if no != nil {
			return *no
		}
		return Result(describe(add(accounts, r.PathValue("account"), t)))
	})
	s.Handle("PUT "+base+"/{ns}", in(func(r *Request, ns *kvNamespace) Response {
		t, no := title(r)
		if no != nil {
			return *no
		}
		ns.title = t
		return Result(describe(ns))
	}))
	s.Handle("DELETE "+base+"/{ns}", in(func(r *Request, ns *kvNamespace) Response {
		all := accounts[r.PathValue("account")]
		accounts[r.PathValue("account")] = slices.DeleteFunc(all, func(other *kvNamespace) bool { return other == ns })
		return Result(nil)
	}))
	s.Handle("GET "+base+"/{ns}/keys", in(func(r *Request, ns *kvNamespace) Response {
		if q := r.URL.Query(); q.Has("limit") {
			if n, err := strconv.Atoi(q.Get("limit")); err != nil || n < 10 || n > 1000 {
				return *refuse("limit must be between 10 and 1000")
			}
		}
		list := []map[string]any{}
		for name, item := range ns.items {
			if !strings.HasPrefix(name, r.URL.Query().Get("prefix")) {
				continue
			}
			k := map[string]any{"name": name}
			if item.expires > 0 {
				k["expiration"] = item.expires
			}
			if item.metadata != nil {
				k["metadata"] = item.metadata
			}
			list = append(list, k)
		}
		slices.SortFunc(list, func(a, b map[string]any) int { return strings.Compare(a["name"].(string), b["name"].(string)) })
		return Page(r, list)
	}))
	s.Handle("GET "+base+"/{ns}/values/{key}", in(func(r *Request, ns *kvNamespace) Response {
		item := ns.items[r.PathValue("key")]
		if item == nil {
			return noKey
		}
		resp := Raw("application/octet-stream", item.value)
		if item.expires > 0 {
			resp.Header = http.Header{"Expiration": {strconv.FormatInt(item.expires, 10)}}
		}
		return resp
	}))
	s.Handle("GET "+base+"/{ns}/metadata/{key}", in(func(r *Request, ns *kvNamespace) Response {
		item := ns.items[r.PathValue("key")]
		if item == nil {
			return noKey
		}
		return Result(item.metadata)
	}))
	s.Handle("PUT "+base+"/{ns}/values/{key}", in(func(r *Request, ns *kvNamespace) Response {
		item := &kvItem{value: r.Body}
		if kind, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind == "multipart/form-data" {
			parts := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
			for {
				part, err := parts.NextPart()
				if err != nil {
					break
				}
				data, _ := io.ReadAll(part)
				if part.FormName() == "metadata" {
					item.metadata = data
				} else {
					item.value = data
				}
			}
		}
		switch {
		case len(r.PathValue("key")) > 512:
			return Refuse(http.StatusRequestURITooLong, 10021, "a key has at most 512 bytes")
		case len(item.value) > 25<<20:
			return Refuse(http.StatusRequestEntityTooLarge, 10021, "a value has at most 25 MiB")
		case len(item.metadata) > 1024:
			return *refuse("metadata exceeds the limit of 1024 bytes")
		}
		q := r.URL.Query()
		if q.Has("expiration_ttl") {
			ttl, _ := strconv.ParseInt(q.Get("expiration_ttl"), 10, 64)
			if ttl < 60 {
				return *refuse("expiration_ttl must be at least 60")
			}
			item.expires = time.Now().Unix() + ttl
		} else {
			item.expires, _ = strconv.ParseInt(q.Get("expiration"), 10, 64)
		}
		if item.expires > 0 && item.expires < time.Now().Unix()+59 {
			return *refuse("expiration must be at least 60 seconds in the future")
		}
		ns.items[r.PathValue("key")] = item
		return Result(map[string]any{})
	}))
	s.Handle("DELETE "+base+"/{ns}/values/{key}", in(func(r *Request, ns *kvNamespace) Response {
		delete(ns.items, r.PathValue("key"))
		return Result(map[string]any{})
	}))
	s.Handle("POST "+base+"/{ns}/bulk/delete", in(func(r *Request, ns *kvNamespace) Response {
		var names []string
		r.Decode(&names)
		if len(names) > 10_000 {
			return *refuse("a request deletes at most 10000 keys")
		}
		for _, name := range names {
			delete(ns.items, name)
		}
		return Result(map[string]any{"successful_key_count": len(names), "unsuccessful_keys": []string{}})
	}))

	// loads are how busy the namespaces are, which the others are not at all.
	loads := map[string]float64{"sessions": 1, "acme-api-cache": 0.6, "feature-flags": 0.2}
	numbers := func(value func(ns *kvNamespace, i int, load, ago float64) []map[string]any) Handler {
		return func(r *Request) Response {
			var in struct {
				Variables struct{ Account, Namespace string }
			}
			r.Decode(&in)
			for _, ns := range accounts[in.Variables.Account] {
				if busy := loads[ns.title]; busy > 0 && ns.id == in.Variables.Namespace {
					return metricGroups(r, func(i int, load, ago float64) []map[string]any { return value(ns, i, load*busy, ago) })
				}
			}
			return metricGroups(r, func(int, float64, float64) []map[string]any { return nil })
		}
	}
	s.HandleGraphQL("kvOperationsAdaptiveGroups", numbers(func(_ *kvNamespace, _ int, load, _ float64) []map[string]any {
		var groups []map[string]any
		for _, o := range []struct {
			action string
			each   float64
		}{{"read", 8400}, {"write", 620}, {"delete", 45}, {"list", 6}} {
			if n := math.Round(o.each * load); n > 0 {
				groups = append(groups, map[string]any{"dimensions": map[string]any{"action": o.action}, "sum": map[string]any{"requests": n}})
			}
		}
		return groups
	}))
	s.HandleGraphQL("kvStorageAdaptiveGroups", numbers(func(ns *kvNamespace, i int, _, ago float64) []map[string]any {
		if i%5 == 2 && ago > 0 {
			// Not every hour has a reading.
			return nil
		}
		size := 0
		for name, item := range ns.items {
			size += len(name) + len(item.value) + len(item.metadata)
		}
		// It has grown to what it is now.
		grown := 1 - 0.005*ago
		return []map[string]any{{"max": map[string]any{"keyCount": math.Round(float64(len(ns.items)) * grown), "byteCount": math.Round(float64(size) * grown)}}}
	}))
	s.Handle("PUT "+base+"/{ns}/bulk", in(func(r *Request, ns *kvNamespace) Response {
		var pairs []struct {
			Key, Value *string
			Expiration int64
			TTL        *int64 `json:"expiration_ttl"`
			Metadata   json.RawMessage
			Base64     bool
		}
		if err := json.Unmarshal(r.Body, &pairs); err != nil {
			return *refuse("could not parse the request's body as a list of key-value pairs")
		}
		if len(pairs) > 10_000 {
			return *refuse("a request writes at most 10000 key-value pairs")
		}
		if len(r.Body) > 100_000_000 {
			return Refuse(http.StatusRequestEntityTooLarge, 10021, "a request has at most 100 MB")
		}
		// One pair that cannot be refuses them all.
		items := map[string]*kvItem{}
		now := time.Now().Unix()
		for _, p := range pairs {
			if p.Key == nil || p.Value == nil || *p.Key == "" || len(*p.Key) > 512 {
				return *refuse("a pair has a key of 1 to 512 bytes and a value")
			}
			item := &kvItem{value: []byte(*p.Value), expires: p.Expiration}
			if p.Base64 {
				var err error
				if item.value, err = base64.StdEncoding.DecodeString(*p.Value); err != nil {
					return *refuse("invalid base64 value")
				}
			}
			if string(p.Metadata) != "null" {
				item.metadata = p.Metadata
			}
			if p.TTL != nil {
				item.expires = now + *p.TTL
			}
			switch {
			case len(item.value) > 25<<20:
				return Refuse(http.StatusRequestEntityTooLarge, 10021, "a value has at most 25 MiB")
			case len(item.metadata) > 1024:
				return *refuse("metadata exceeds the limit of 1024 bytes")
			case item.expires > 0 && item.expires < now+59:
				return *refuse("expiration must be at least 60 seconds in the future")
			}
			items[*p.Key] = item
		}
		maps.Copy(ns.items, items)
		return Result(map[string]any{"successful_key_count": len(pairs), "unsuccessful_keys": []string{}})
	}))
	s.Handle("POST "+base+"/{ns}/bulk/get", in(func(r *Request, ns *kvNamespace) Response {
		var in struct {
			Keys         []string
			WithMetadata bool
		}
		r.Decode(&in)
		if len(in.Keys) == 0 || len(in.Keys) > 100 {
			return *refuse("a request reads 1 to 100 keys")
		}
		values := map[string]any{}
		for _, name := range in.Keys {
			item := ns.items[name]
			if item == nil {
				values[name] = nil
				continue
			}
			text := strings.ToValidUTF8(string(item.value), "\ufffd")
			values[name] = text
			if in.WithMetadata {
				v := map[string]any{"value": text, "metadata": item.metadata}
				if item.expires > 0 {
					v["expiration"] = item.expires
				}
				values[name] = v
			}
		}
		return Result(map[string]any{"values": values})
	}))
}

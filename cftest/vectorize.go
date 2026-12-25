package cftest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"mime"
	"mime/multipart"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, vectorizeData) }

// vectorizeVector is a vector in the fake. One without values has some that follow from its ID and topic, made when asked for, so that a thousand of them cost nothing until then.
type vectorizeVector struct {
	id, namespace, topic string
	values               []float32
	metadata             map[string]any
}

func (v *vectorizeVector) at(dimensions int) []float32 {
	if v.values != nil {
		return v.values
	}
	noise := func(seed string, weight float64, into []float64) {
		h := fnv.New64a()
		_, _ = h.Write([]byte(seed))
		r := rand.New(rand.NewPCG(h.Sum64(), 7))
		for i := range into {
			into[i] += weight * r.NormFloat64()
		}
	}
	sum := make([]float64, dimensions)
	noise(v.topic, 1, sum)
	noise(v.id, 0.45, sum)
	length := 0.0
	for _, n := range sum {
		length += n * n
	}
	v.values = make([]float32, dimensions)
	for i, n := range sum {
		v.values[i] = float32(n / math.Sqrt(length))
	}
	return v.values
}

// answer is v as get_by_ids and a query give it.
func (v *vectorizeVector) answer(dimensions int, values bool, metadata map[string]any) map[string]any {
	m := map[string]any{"id": v.id, "namespace": nil}
	if v.namespace != "" {
		m["namespace"] = v.namespace
	}
	if values {
		// Cloudflare writes the 32 bits it keeps with the digits of 64.
		wide := make([]float64, dimensions)
		for i, n := range v.at(dimensions) {
			wide[i] = float64(n)
		}
		m["values"] = wide
	}
	if metadata != nil {
		m["metadata"] = metadata
	}
	return m
}

// vectorizeWrite is a change on its way into an index.
type vectorizeWrite struct {
	mutation string
	looks    int
	do       func()
}

type vectorizeIndex struct {
	name, description, metric, preset string
	dimensions                        int
	created                           time.Time
	vectors                           []*vectorizeVector
	metadata                          []map[string]any
	waiting                           []vectorizeWrite
	mutation                          string
	processed                         time.Time
	// lists are the snapshots that cursors go on in.
	lists [][]string
}

func (x *vectorizeIndex) answer() map[string]any {
	config := map[string]any{"dimensions": x.dimensions, "metric": x.metric}
	if x.preset != "" {
		config["preset"] = x.preset
	}
	return map[string]any{"name": x.name, "description": x.description, "config": config, "created_on": x.created, "modified_on": x.created}
}

func (x *vectorizeIndex) find(id string) int {
	return slices.IndexFunc(x.vectors, func(v *vectorizeVector) bool { return v.id == id })
}

// score is how far apart a and b are, by the index's metric.
func (x *vectorizeIndex) score(a, b []float32) float64 {
	var dot, aa, bb, apart float64
	for i := range a {
		p, q := float64(a[i]), float64(b[i])
		dot += p * q
		aa += p * p
		bb += q * q
		apart += (p - q) * (p - q)
	}
	switch x.metric {
	case "euclidean":
		return math.Sqrt(apart)
	case "dot-product":
		return -dot
	}
	if aa == 0 || bb == 0 {
		return 0
	}
	return dot / math.Sqrt(aa*bb)
}

// property is the value at a path of names with dots between them.
func property(metadata map[string]any, path string) any {
	var now any = metadata
	for name := range strings.SplitSeq(path, ".") {
		m, ok := now.(map[string]any)
		if !ok {
			return nil
		}
		now = m[name]
	}
	return now
}

// passes reports whether metadata meets a query's filter. A property without a metadata index is never met.
func (x *vectorizeIndex) passes(metadata, filter map[string]any) bool {
	for path, want := range filter {
		if !slices.ContainsFunc(x.metadata, func(m map[string]any) bool { return m["propertyName"] == path }) {
			return false
		}
		have := property(metadata, path)
		conditions, ok := want.(map[string]any)
		if !ok {
			conditions = map[string]any{"$eq": want}
		}
		for op, to := range conditions {
			among := func() bool {
				list, _ := to.([]any)
				return slices.ContainsFunc(list, func(one any) bool { return reflect.DeepEqual(one, have) })
			}
			var order int
			comparable := true
			switch h := have.(type) {
			case float64:
				t, ok := to.(float64)
				order, comparable = cmp.Compare(h, t), ok
			case string:
				t, ok := to.(string)
				order, comparable = cmp.Compare(h, t), ok
			default:
				comparable = false
			}
			if met := map[string]func() bool{
				"$eq": func() bool { return reflect.DeepEqual(have, to) }, "$ne": func() bool { return !reflect.DeepEqual(have, to) }, "$in": among, "$nin": func() bool { return !among() },
				"$lt": func() bool { return comparable && order < 0 }, "$lte": func() bool { return comparable && order <= 0 },
				"$gt": func() bool { return comparable && order > 0 }, "$gte": func() bool { return comparable && order >= 0 },
			}[op]; met == nil || !met() {
				return false
			}
		}
	}
	return true
}

// vectorizeSizes are what Cloudflare makes of the presets.
var vectorizeSizes = map[string]int{"@cf/baai/bge-small-en-v1.5": 384, "@cf/baai/bge-base-en-v1.5": 768, "@cf/baai/bge-large-en-v1.5": 1024, "openai/text-embedding-ada-002": 1536, "cohere/embed-multilingual-v2.0": 768}

var vectorizeName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}[a-z0-9]$`)

// vectorizeData answers Vectorize. A write waits, as it does there, and the index has taken it in by the second time somebody asks for its info: the order is the same in each run, whatever the machine.
func vectorizeData(s *Server) {
	mutations := 0
	mutation := func() string {
		mutations++
		return fmt.Sprintf("7c1e42a0-5b1d-4f0e-9a6b-%012x", 0xd1f3a0+mutations)
	}
	accounts := map[string][]*vectorizeIndex{AccountID: {vectorizeDocs(mutation()), vectorizeProducts(mutation()),
		{name: "support-tickets", metric: "cosine", preset: "openai/text-embedding-ada-002", dimensions: 1536, created: demoTime}}}
	// gone are the names of deleted indexes, which stay known as such.
	gone := map[string]bool{}

	const root = "/accounts/{account}/vectorize/v2/indexes"
	refuse := func(code int, format string, args ...any) Response {
		return Refuse(http.StatusBadRequest, code, fmt.Sprintf(format, args...))
	}
	handle := func(pattern string, h func(r *Request, x *vectorizeIndex) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" "+root+"/{index}"+path, func(r *Request) Response {
			name := r.PathValue("index")
			for _, x := range accounts[r.PathValue("account")] {
				if x.name == name {
					return h(r, x)
				}
			}
			if gone[r.PathValue("account")+"/"+name] {
				return Refuse(http.StatusGone, 3005, fmt.Sprintf("vectorize.index.deleted - Index name %q", name))
			}
			return Refuse(http.StatusNotFound, 3000, fmt.Sprintf("vectorize.index.not_found - Index name %q", name))
		})
	}
	later := func(x *vectorizeIndex, do func()) Response {
		id := mutation()
		x.waiting = append(x.waiting, vectorizeWrite{mutation: id, do: do})
		return Result(map[string]any{"mutationId": id})
	}

	s.Handle("GET "+root, func(r *Request) Response {
		list := []map[string]any{}
		for _, x := range accounts[r.PathValue("account")] {
			list = append(list, x.answer())
		}
		return Result(list)
	})
	s.Handle("POST "+root, func(r *Request) Response {
		var in struct {
			Name, Description string
			Config            *struct {
				Dimensions     int
				Metric, Preset string
			}
		}
		r.Decode(&in)
		account := r.PathValue("account")
		switch {
		case !vectorizeName.MatchString(in.Name):
			return refuse(3001, "vectorize.index.invalid_name - Index name %q", in.Name)
		case slices.ContainsFunc(accounts[account], func(x *vectorizeIndex) bool { return x.name == in.Name }):
			return Refuse(http.StatusConflict, 3002, fmt.Sprintf("vectorize.index.duplicate_name - Index name %q", in.Name))
		case in.Config == nil:
			return refuse(3003, "vectorize.index.invalid_config - Config must be provided")
		}
		x := &vectorizeIndex{name: in.Name, description: in.Description, dimensions: in.Config.Dimensions, metric: in.Config.Metric, preset: in.Config.Preset, created: time.Now().UTC().Truncate(time.Millisecond)}
		if x.preset != "" {
			x.dimensions, x.metric = vectorizeSizes[x.preset], "cosine"
		}
		// The API's reference says from 1; what it answers says from 32.
		if x.dimensions < 32 || x.dimensions > 1536 {
			return refuse(3003, "vectorize.index.invalid_config - Dimensions must be in range: [32, 1536]")
		}
		accounts[account] = append(accounts[account], x)
		delete(gone, account+"/"+x.name)
		return Result(x.answer())
	})
	handle("GET ", func(_ *Request, x *vectorizeIndex) Response { return Result(x.answer()) })
	handle("DELETE ", func(r *Request, x *vectorizeIndex) Response {
		account := r.PathValue("account")
		accounts[account] = slices.DeleteFunc(accounts[account], func(o *vectorizeIndex) bool { return o == x })
		gone[account+"/"+x.name] = true
		return Result(nil)
	})
	handle("GET /info", func(_ *Request, x *vectorizeIndex) Response {
		done := 0
		for i := range x.waiting {
			if x.waiting[i].looks++; x.waiting[i].looks >= 2 {
				done = i + 1
			}
		}
		for _, w := range x.waiting[:done] {
			w.do()
			x.mutation, x.processed = w.mutation, time.Now().UTC().Truncate(time.Millisecond)
		}
		x.waiting = x.waiting[done:]
		info := map[string]any{"dimensions": x.dimensions, "vectorCount": len(x.vectors), "processedUpToDatetime": nil, "processedUpToMutation": nil}
		if x.mutation != "" {
			info["processedUpToDatetime"], info["processedUpToMutation"] = x.processed, x.mutation
		}
		return Result(info)
	})
	handle("GET /metadata_index/list", func(_ *Request, x *vectorizeIndex) Response {
		return Result(map[string]any{"metadataIndexes": append([]map[string]any{}, x.metadata...)})
	})
	handle("POST /metadata_index/create", func(r *Request, x *vectorizeIndex) Response {
		var in struct{ PropertyName, IndexType string }
		r.Decode(&in)
		kind, ok := map[string]string{"string": "String", "number": "Number", "boolean": "Boolean"}[in.IndexType]
		if in.PropertyName == "" || !ok {
			return refuse(1001, "vectorize.invalid_request_body")
		}
		// What a filter can name, by the documentation's page on filtering.
		if strings.HasPrefix(in.PropertyName, "$") || strings.ContainsAny(in.PropertyName, `"|`) || len(in.PropertyName) > 512 {
			return refuse(4001, "vectorize.metadata_index.invalid_property - Property name %q", in.PropertyName)
		}
		if len(x.metadata) >= 10 {
			return refuse(4003, "vectorize.metadata_index.limit_exceeded - max metadata indexes per index is 10")
		}
		return later(x, func() {
			if !slices.ContainsFunc(x.metadata, func(m map[string]any) bool { return m["propertyName"] == in.PropertyName }) {
				x.metadata = append(x.metadata, map[string]any{"propertyName": in.PropertyName, "indexType": kind})
			}
		})
	})
	handle("POST /metadata_index/delete", func(r *Request, x *vectorizeIndex) Response {
		var in struct{ PropertyName string }
		r.Decode(&in)
		return later(x, func() {
			x.metadata = slices.DeleteFunc(x.metadata, func(m map[string]any) bool { return m["propertyName"] == in.PropertyName })
		})
	})
	handle("GET /list", func(r *Request, x *vectorizeIndex) Response {
		q := r.URL.Query()
		count := 100
		if q.Has("count") {
			count, _ = strconv.Atoi(q.Get("count"))
		}
		if count < 1 || count > 1000 {
			return refuse(40004, "count must be between 1 and 1000")
		}
		var list, start int
		if c := q.Get("cursor"); c != "" {
			if _, err := fmt.Sscanf(c, "snapshot-%d-%d", &list, &start); err != nil || list >= len(x.lists) {
				return refuse(40004, "invalid cursor")
			}
		} else {
			ids := make([]string, len(x.vectors))
			for i, v := range x.vectors {
				ids[i] = v.id
			}
			x.lists, list = append(x.lists, ids), len(x.lists)
		}
		ids := x.lists[list]
		start = min(start, len(ids))
		end := min(start+count, len(ids))
		vectors := []map[string]any{}
		for _, id := range ids[start:end] {
			vectors = append(vectors, map[string]any{"id": id})
		}
		out := map[string]any{"count": len(vectors), "totalCount": len(ids), "isTruncated": end < len(ids), "vectors": vectors, "nextCursor": nil, "cursorExpirationTimestamp": nil}
		if end < len(ids) {
			out["nextCursor"], out["cursorExpirationTimestamp"] = fmt.Sprintf("snapshot-%d-%d", list, end), time.Now().UTC().Add(time.Hour).Format("2006-01-02T15:04:05.000000000+00:00")
		}
		return Result(out)
	})
	ids := func(r *Request, most int) ([]string, *Response) {
		var in struct{ IDs []string }
		r.Decode(&in)
		if len(in.IDs) > most {
			no := refuse(40007, "too many ids in payload; max id count is %d, got %d", most, len(in.IDs))
			return nil, &no
		}
		return in.IDs, nil
	}
	handle("POST /get_by_ids", func(r *Request, x *vectorizeIndex) Response {
		in, no := ids(r, 20)
		if no != nil {
			return *no
		}
		list := []map[string]any{}
		for _, id := range in {
			if i := x.find(id); i >= 0 {
				list = append(list, x.vectors[i].answer(x.dimensions, true, x.vectors[i].metadata))
			}
		}
		return Result(list)
	})
	handle("POST /delete_by_ids", func(r *Request, x *vectorizeIndex) Response {
		in, no := ids(r, 100)
		if no != nil {
			return *no
		}
		return later(x, func() {
			x.vectors = slices.DeleteFunc(x.vectors, func(v *vectorizeVector) bool { return slices.Contains(in, v.id) })
		})
	})
	write := func(replace bool) func(r *Request, x *vectorizeIndex) Response {
		return func(r *Request, x *vectorizeIndex) Response {
			body, ok := vectorizeBody(r)
			if !ok {
				return Refuse(http.StatusUnsupportedMediaType, 1002, "vectorize.unknown_content_type")
			}
			var add []*vectorizeVector
			for line := range bytes.Lines(body) {
				if len(bytes.TrimSpace(line)) == 0 {
					continue
				}
				var in struct {
					ID, Namespace string
					Values        []float32
					Metadata      map[string]any
				}
				if err := json.Unmarshal(line, &in); err != nil {
					if r.URL.Query().Get("unparsable-behavior") == "discard" {
						continue
					}
					return refuse(40002, "failed to parse vectors as ndjson: %v", err)
				}
				metadata, _ := json.Marshal(in.Metadata)
				switch {
				case len(in.ID) > 64:
					return refuse(40008, "id too long; max is 64 bytes, got %d bytes", len(in.ID))
				case len(in.Values) != x.dimensions:
					return refuse(40012, "invalid vector for id=%q, expected %d dimensions, and got %d dimensions", in.ID, x.dimensions, len(in.Values))
				case len(metadata) > 10<<10:
					return refuse(40016, "metadata too large for id=%q; max is 10240 bytes, got %d bytes", in.ID, len(metadata))
				}
				add = append(add, &vectorizeVector{id: in.ID, namespace: in.Namespace, values: in.Values, metadata: in.Metadata})
			}
			if len(add) > 5000 {
				return refuse(40013, "too many vectors in payload; max is 5000, got %d", len(add))
			}
			return later(x, func() {
				at := make(map[string]int, len(x.vectors))
				for i, v := range x.vectors {
					at[v.id] = i
				}
				for _, v := range add {
					i, there := at[v.id]
					switch {
					case !there:
						at[v.id] = len(x.vectors)
						x.vectors = append(x.vectors, v)
					case replace:
						x.vectors[i] = v
					}
				}
			})
		}
	}
	handle("POST /insert", write(false))
	handle("POST /upsert", write(true))
	handle("POST /query", func(r *Request, x *vectorizeIndex) Response {
		in := struct {
			Vector                              []float32
			VectorID, Namespace, ReturnMetadata string
			TopK                                float64
			ReturnValues                        bool
			Filter                              map[string]any
		}{TopK: 5}
		r.Decode(&in)
		full := in.ReturnValues || in.ReturnMetadata == "all"
		switch {
		case full && in.TopK > 50:
			return refuse(40025, "with returnValues=true or returnMetadata=all, max top K is 50, but got %v; for a top K up to 100, retry with returnValues=false and returnMetadata=indexed", in.TopK)
		case in.TopK > 100:
			return refuse(40025, "max top K is 100, but got %v", in.TopK)
		}
		vector := in.Vector
		if in.VectorID != "" {
			i := x.find(in.VectorID)
			if i < 0 {
				return Result(map[string]any{"count": 0, "matches": []any{}})
			}
			vector = x.vectors[i].at(x.dimensions)
		}
		if len(vector) != x.dimensions {
			return refuse(40006, "invalid query vector, expected %d dimensions, and got %d dimensions", x.dimensions, len(vector))
		}
		type match struct {
			v     *vectorizeVector
			score float64
		}
		found := []match{}
		for _, v := range x.vectors {
			if (in.Namespace == "" || v.namespace == in.Namespace) && x.passes(v.metadata, in.Filter) {
				found = append(found, match{v, x.score(vector, v.at(x.dimensions))})
			}
		}
		slices.SortStableFunc(found, func(a, b match) int {
			if x.metric == "cosine" {
				return cmp.Compare(b.score, a.score)
			}
			return cmp.Compare(a.score, b.score)
		})
		matches := []map[string]any{}
		for _, f := range found[:min(len(found), int(in.TopK))] {
			var metadata map[string]any
			switch in.ReturnMetadata {
			case "all":
				metadata = f.v.metadata
			case "indexed":
				metadata = maps.Clone(f.v.metadata)
				maps.DeleteFunc(metadata, func(name string, _ any) bool {
					return !slices.ContainsFunc(x.metadata, func(m map[string]any) bool { return m["propertyName"] == name })
				})
			}
			m := f.v.answer(x.dimensions, in.ReturnValues, metadata)
			m["score"] = f.score
			matches = append(matches, m)
		}
		return Result(map[string]any{"count": len(matches), "matches": matches})
	})
}

// vectorizeBody is the NDJSON of a write, sent by itself or as the file "vectors" of a form.
func vectorizeBody(r *Request) ([]byte, bool) {
	kind, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch kind {
	case "application/x-ndjson":
		return r.Body, true
	case "multipart/form-data":
		parts := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
		for {
			part, err := parts.NextPart()
			if err != nil {
				return nil, false
			}
			if part.FormName() == "vectors" {
				body, err := io.ReadAll(part)
				return body, err == nil
			}
		}
	}
	return nil, false
}

// vectorizeDocs is a site's pages in pieces, more of them than a page of the list holds.
func vectorizeDocs(mutation string) *vectorizeIndex {
	x := &vectorizeIndex{name: "acme-docs-search", description: "Pieces of docs.example.com for its search", metric: "cosine", preset: "@cf/baai/bge-base-en-v1.5", dimensions: 768, created: demoTime.AddDate(0, -3, 0), mutation: mutation, processed: demoTime,
		metadata: []map[string]any{{"propertyName": "section", "indexType": "String"}, {"propertyName": "updated", "indexType": "Number"}}}
	for _, language := range []string{"en", "ja"} {
		for _, section := range []string{"guides", "reference", "tutorials", "releases"} {
			for i, topic := range []string{"install", "sign-in", "billing", "webhooks", "exports", "search", "limits", "teams", "mobile", "errors", "regions"} {
				for piece := range 15 {
					x.vectors = append(x.vectors, &vectorizeVector{id: fmt.Sprintf("%s/%s/%s#%d", language, section, topic, piece), namespace: language, topic: topic,
						metadata: map[string]any{"section": section, "url": fmt.Sprintf("https://docs.example.com/%s/%s/%s", language, section, topic), "updated": float64(demoTime.AddDate(0, 0, -i*9).Unix()), "piece": float64(piece)}})
				}
			}
		}
	}
	return x
}

// vectorizeProducts is a shop's pictures, by a model of the shop's own.
func vectorizeProducts(mutation string) *vectorizeIndex {
	x := &vectorizeIndex{name: "product-images", metric: "euclidean", dimensions: 32, created: demoTime.AddDate(0, 0, -12), mutation: mutation, processed: demoTime.Add(-26 * time.Hour),
		metadata: []map[string]any{{"propertyName": "category", "indexType": "String"}, {"propertyName": "price", "indexType": "Number"}, {"propertyName": "inStock", "indexType": "Boolean"}}}
	for i, name := range []string{"desk-lamp", "clamp-mount", "floor-lamp", "monitor-arm", "side-table", "bookshelf", "pen-holder", "wall-clock"} {
		category := []string{"lighting", "office", "lighting", "office", "furniture", "furniture", "office", "decor"}[i]
		for view := range 6 {
			x.vectors = append(x.vectors, &vectorizeVector{id: fmt.Sprintf("AC-%d/%s/%d", 1042+i, name, view+1), topic: name,
				metadata: map[string]any{"category": category, "price": float64(19 + 14*i), "inStock": i%3 != 1, "image": map[string]any{"key": fmt.Sprintf("products/%s-%d.webp", name, view+1), "width": 1600.0}}})
		}
	}
	return x
}

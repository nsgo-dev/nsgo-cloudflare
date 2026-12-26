package cftest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"regexp"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, snippetsData) }

type snippetFile struct{ name, code string }

// snippetsData answers the snippets of the zones on a paid plan and the rules that say where they run. Only the first zone has any.
func snippetsData(s *Server) {
	type m = map[string]any
	type snippet struct {
		name              string
		created, modified time.Time
		// files start with the main one.
		files []snippetFile
	}
	day := 24 * time.Hour
	all := map[string][]*snippet{ZoneID: {
		{"ab_test", demoTime.Add(-40 * day), demoTime.Add(-3 * day), []snippetFile{
			{"index.js", "import { variant } from \"./variants.js\";\n\nexport default {\n\tasync fetch(request) {\n\t\tconst url = new URL(request.url);\n\t\turl.pathname = variant(request) + url.pathname;\n\t\treturn fetch(new Request(url, request));\n\t},\n};\n"},
			{"variants.js", "export function variant(request) {\n\tconst cookie = request.headers.get(\"Cookie\") ?? \"\";\n\treturn cookie.includes(\"variant=b\") ? \"/b\" : \"/a\";\n}\n"}}},
		{"maintenance_page", demoTime.Add(-200 * day), demoTime.Add(-200 * day), []snippetFile{{"snippet.js", "export default {\n\tasync fetch() {\n\t\treturn new Response(\"Back soon\", { status: 503, headers: { \"Retry-After\": \"600\" } });\n\t},\n};\n"}}},
		{"security_headers", demoTime.Add(-90 * day), demoTime.Add(-20 * day), []snippetFile{{"snippet.js", "export default {\n\tasync fetch(request) {\n\t\tconst response = await fetch(request);\n\t\tconst headers = new Headers(response.headers);\n\t\theaders.set(\"X-Content-Type-Options\", \"nosniff\");\n\t\theaders.delete(\"X-Powered-By\");\n\t\treturn new Response(response.body, { status: response.status, headers });\n\t},\n};\n"}}},
	}}
	rules := map[string][]m{ZoneID: {
		{"id": "5f0c7d1e9a3b4c28b6d17e5f4a9c0b21", "snippet_name": "security_headers", "description": "Every page", "expression": `http.host in {"example.com" "www.example.com"}`, "enabled": true, "last_updated": demoTime, "version": "3"},
		{"id": "8a1b6e4d2c7f4f09a5e38d6b1c2f7a90", "snippet_name": "ab_test", "description": "", "expression": `starts_with(http.request.uri.path, "/pricing")`, "enabled": false, "last_updated": demoTime, "version": "3"},
	}}
	find := func(zone, name string) (int, *snippet) {
		i := slices.IndexFunc(all[zone], func(s *snippet) bool { return s.name == name })
		if i < 0 {
			return i, nil
		}
		return i, all[zone][i]
	}
	shown := func(s *snippet) m {
		return m{"snippet_name": s.name, "created_on": s.created, "modified_on": s.modified}
	}
	missing := func() Response { return Refuse(http.StatusNotFound, 10007, "snippet not found") }
	// Neither the wording nor the code of the refusals here is in the documentation, only that the Free plan has no snippets and how many the others have.
	limits := map[string]int{"free": 0, "pro": 25, "business": 50}
	s.Handle("GET /zones/{zone}/snippets", func(r *Request) Response {
		list := []any{}
		for _, s := range all[r.PathValue("zone")] {
			list = append(list, shown(s))
		}
		return Page(r, list)
	})
	s.Handle("GET /zones/{zone}/snippets/{name}", func(r *Request) Response {
		if _, one := find(r.PathValue("zone"), r.PathValue("name")); one != nil {
			return Result(shown(one))
		}
		return missing()
	})
	s.Handle("GET /zones/{zone}/snippets/{name}/content", func(r *Request) Response {
		_, one := find(r.PathValue("zone"), r.PathValue("name"))
		if one == nil {
			return missing()
		}
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for _, f := range one.files {
			part, _ := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {multipart.FileContentDisposition(f.name, f.name)}, "Content-Type": {"application/javascript+module"}})
			_, _ = io.WriteString(part, f.code)
		}
		_ = form.Close()
		return Raw(form.FormDataContentType(), body.Bytes())
	})
	names := regexp.MustCompile(`^[a-z0-9_]+$`)
	s.Handle("PUT /zones/{zone}/snippets/{name}", func(r *Request) Response {
		zone, name := r.PathValue("zone"), r.PathValue("name")
		_, one := find(zone, name)
		if limit, ok := limits[s.plan(zone)]; ok && limit == 0 {
			return Refuse(http.StatusForbidden, 10000, "snippets are not available on the plan of this zone")
		} else if ok && one == nil && len(all[zone]) >= limit {
			return Refuse(http.StatusForbidden, 10000, fmt.Sprintf("exceeded the maximum number of snippets of the plan of this zone: %d", limit))
		}
		if !names.MatchString(name) {
			return Refuse(http.StatusBadRequest, 10001, fmt.Sprintf("invalid snippet name %q", name))
		}
		files, main, err := readSnippet(r)
		if err != nil {
			return Refuse(http.StatusBadRequest, 10002, err.Error())
		}
		i := slices.IndexFunc(files, func(f snippetFile) bool { return f.name == main })
		if i < 0 {
			return Refuse(http.StatusBadRequest, 10002, fmt.Sprintf("the main module %q is not among the files", main))
		}
		files[0], files[i] = files[i], files[0]
		size := 0
		for _, f := range files {
			size += len(f.code)
		}
		switch {
		case size > 32<<10:
			return Refuse(http.StatusBadRequest, 10003, "the snippet is larger than 32 KB")
		case !strings.Contains(files[0].code, "export default"):
			return Refuse(http.StatusBadRequest, 10004, "Uncaught SyntaxError: the main module has no default export")
		}
		now := time.Now().UTC()
		if one == nil {
			one = &snippet{name: name, created: now}
			all[zone] = append(all[zone], one)
		}
		one.modified, one.files = now, files
		return Result(shown(one))
	})
	s.Handle("DELETE /zones/{zone}/snippets/{name}", func(r *Request) Response {
		zone := r.PathValue("zone")
		i, one := find(zone, r.PathValue("name"))
		if one == nil {
			return missing()
		}
		if slices.ContainsFunc(rules[zone], func(rule m) bool { return rule["snippet_name"] == one.name }) {
			return Refuse(http.StatusConflict, 10005, "the snippet is used by a snippet rule")
		}
		all[zone] = slices.Delete(all[zone], i, i+1)
		return Result(nil)
	})
	listed := func(zone string) Response {
		if rules[zone] == nil {
			return Result([]m{})
		}
		return Result(rules[zone])
	}
	s.Handle("GET /zones/{zone}/snippets/snippet_rules", func(r *Request) Response { return listed(r.PathValue("zone")) })
	s.Handle("PUT /zones/{zone}/snippets/snippet_rules", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in struct{ Rules []m }
		r.Decode(&in)
		seen := map[string]bool{}
		for _, rule := range in.Rules {
			name, _ := rule["snippet_name"].(string)
			expression, _ := rule["expression"].(string)
			if _, one := find(zone, name); one == nil {
				return Refuse(http.StatusBadRequest, 10006, fmt.Sprintf("snippet %q does not exist", name))
			}
			if seen[name] {
				return Refuse(http.StatusBadRequest, 10006, fmt.Sprintf("snippet %q has more than one rule", name))
			}
			if strings.TrimSpace(expression) == "" || strings.Count(expression, `"`)%2 != 0 || strings.Count(expression, "(") != strings.Count(expression, ")") {
				return Refuse(http.StatusBadRequest, 20127, fmt.Sprintf("'%s' is not a valid value for expression because the expression is invalid: Filter parsing error", expression))
			}
			seen[name] = true
		}
		for _, rule := range in.Rules {
			rule["id"], rule["last_updated"], rule["version"] = s.ID(), time.Now().UTC(), "1"
		}
		rules[zone] = in.Rules
		return listed(zone)
	})
	s.Handle("DELETE /zones/{zone}/snippets/snippet_rules", func(r *Request) Response {
		rules[r.PathValue("zone")] = nil
		return Result([]m{})
	})
}

// readSnippet reads an uploaded snippet, whose form has its metadata and its files.
func readSnippet(r *Request) (files []snippetFile, main string, err error) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, "", err
	}
	form := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
	for part, err := form.NextPart(); err == nil; part, err = form.NextPart() {
		content, _ := io.ReadAll(part)
		if part.FormName() == "metadata" {
			var metadata struct {
				Main string `json:"main_module"`
			}
			if err := json.Unmarshal(content, &metadata); err != nil {
				return nil, "", err
			}
			main = metadata.Main
			continue
		}
		files = append(files, snippetFile{part.FileName(), string(content)})
	}
	return files, main, nil
}

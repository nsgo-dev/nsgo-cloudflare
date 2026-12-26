package cftest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
)

const (
	// workersMaxBindings and workersMaxText are what a script of a paid plan can have: variables with secrets, and the bytes of each.
	workersMaxBindings = 128
	workersMaxText     = 5 << 10
)

// workersClasses are the Durable Objects the demo's scripts implement, by class, with the IDs of their namespaces.
var workersClasses = map[string]map[string]string{
	"acme-api":    {"ChatRoom": DurableObjectsID, "RateLimiter": "b7a90c3e5d1f4826a3c4e9f016d8752b"},
	"docs-search": {"IndexLock": "e05c64d92b8a4f73915d7ab3c2f8061e"},
	"webhooks":    {"DeliveryState": DurableObjectsLegacyID},
}

// workersForm is what a change of a script's settings has. What is nil stays.
type workersForm struct {
	Bindings *[]map[string]any `json:"bindings"`
}

// settings are d's as the API gives them.
func (d *workersDemo) settings() map[string]any {
	return map[string]any{"bindings": d.bindings, "compatibility_date": d.compat, "compatibility_flags": d.flags, "usage_model": "standard", "placement": map[string]any{"mode": "smart"}, "logpush": false, "observability": d.observability, "tags": []string{}}
}

// served reports whether d's newest version takes traffic, which a change of its settings and secrets needs.
func (d *workersDemo) served() bool {
	return len(d.deployments) > 0 && slices.ContainsFunc(d.deployments[0]["versions"].([]map[string]any), func(v map[string]any) bool { return v["version_id"] == d.versions[0]["id"] })
}

// workersChange carries out a change of d's settings, and answers with what is wrong with it, or nil. exists tells whether the account has a script.
func workersChange(r *Request, d *workersDemo, exists func(name string) bool) *Response {
	refuse := func(code int, format string, args ...any) *Response {
		answer := Refuse(http.StatusBadRequest, code, fmt.Sprintf(format, args...))
		return &answer
	}
	if !d.served() {
		return refuse(10214, "Script edit failed. You attempted to deploy the latest version with modified settings, but the latest version isn't currently deployed. Either upload a new version to edit the version settings, or use the script-level settings API (/workers/scripts/{script_name}/script-settings) to modify the \"logpush\" and \"tail_consumers\" settings.")
	}
	var in workersForm
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return refuse(10021, "%v", err)
	}
	part, err := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"]).NextPart()
	if err != nil || part.FormName() != "settings" {
		return refuse(10021, "The settings are missing.")
	}
	data, _ := io.ReadAll(part)
	if err := json.Unmarshal(data, &in); err != nil {
		return refuse(10021, "%v", err)
	}
	if in.Bindings == nil {
		return nil
	}
	bound, names, variables := []map[string]any{}, map[string]bool{}, 0
	for _, b := range *in.Bindings {
		name, _ := b["name"].(string)
		text := func(key string) string { v, _ := b[key].(string); return v }
		if name == "" {
			return refuse(10052, "A binding needs a name.")
		}
		if names[name] {
			return refuse(10053, "Binding name '%s' already in use. Please use a different name and try again.", name)
		}
		names[name] = true
		switch b["type"] {
		case "inherit":
			i := slices.IndexFunc(d.bindings, func(had map[string]any) bool { return had["name"] == name })
			if i < 0 {
				// As Cloudflare documents it: without a word.
				continue
			}
			b = d.bindings[i]
		case "plain_text":
			if len(text("text")) > workersMaxText {
				return refuse(10054, "Variable '%s' exceeds the size limit of 5 KB.", name)
			}
		case "json":
			if text, _ := json.Marshal(b["json"]); len(text) > workersMaxText {
				return refuse(10054, "Variable '%s' exceeds the size limit of 5 KB.", name)
			}
		case "secret_text":
			b = map[string]any{"name": name, "type": "secret_text"}
		case "service":
			if !exists(text("service")) {
				return refuse(10143, "Service binding '%s' references Worker '%s' which was not found. Verify the Worker exists in your account and that the service name in your configuration is correct.", name, text("service"))
			}
			if b["environment"] == nil {
				b["environment"] = "production"
			}
		case "durable_object_namespace":
			script := text("script_name")
			if script == "" {
				script = d.fields["id"].(string)
			}
			namespace := workersClasses[script][text("class_name")]
			if namespace == "" {
				return refuse(10061, "Cannot create binding for class '%s' because it is not currently configured to implement Durable Objects. Ensure a --new-class migration has been applied to it.", text("class_name"))
			}
			b["namespace_id"] = namespace
		case "d1":
			b["id"] = b["database_id"]
		}
		if t := b["type"]; t == "plain_text" || t == "json" || t == "secret_text" {
			variables++
		}
		bound = append(bound, b)
	}
	if variables > workersMaxBindings {
		return refuse(10055, "Too many variables and secrets: a Worker can have %d.", workersMaxBindings)
	}
	d.bindings = bound
	return nil
}

package cftest

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, workflowsData) }

// flow is a workflow in the fake.
type flow struct {
	id, name, class, script string
	scriptDeleted           bool
	jurisdiction            string
	schedules               []map[string]any
	created                 time.Time
	versions                []map[string]any
	// instances are the oldest first.
	instances []*flowInstance
	// plan is what the code does, step by step, and result what it returns.
	plan   []flowStep
	result any
}

// flowStep is a step of a workflow's code: "step", "sleep" or "waitForEvent".
type flowStep struct {
	kind, name string
	output     any
	event      string
	timeout    time.Duration
}

// flowInstance is a run of a flow. One that is live goes a step on each time it is read, so that a demo moves and a test needs no clock.
type flowInstance struct {
	id, status, version, source string
	event                       map[string]any
	created, started, ended     time.Time
	params, output              any
	failure, rollback, schedule map[string]any
	steps                       []map[string]any
	// full has the outputs of the steps by name, which the log cuts short, and streams those that are bytes.
	full    map[string]any
	streams map[string][]byte
	live    bool
}

// flowLogLimit is where the fake's log cuts an output short. Cloudflare does not say where its own does.
const flowLogLimit = 2048

var flowName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]*$`)

// flowReserved are the instance IDs Cloudflare keeps for itself.
var flowReserved = regexp.MustCompile(`^cf_[0-9a-f]{64}$`)

func flowTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func flowError(name, message string) map[string]any {
	return map[string]any{"name": name, "message": message}
}

func flowFinished(status string) bool {
	return status == "complete" || status == "errored" || status == "terminated"
}

// flowText is output as the answers have it: a string, which for anything else but a string is its JSON.
func flowText(output any) any {
	switch output := output.(type) {
	case nil, string:
		return output
	}
	data, _ := json.Marshal(output)
	return string(data)
}

// flowOutput is output as the log has it.
func flowOutput(output any) any {
	text := flowText(output)
	if long, ok := text.(string); ok && len(long) > flowLogLimit {
		return long[:flowLogLimit]
	}
	return text
}

func (in *flowInstance) set(name string, output any) any {
	in.full[name] = output
	return flowOutput(output)
}

func flowConfig(limit int, delay any, backoff string, timeout any) map[string]any {
	return map[string]any{"retries": map[string]any{"limit": limit, "delay": delay, "backoff": backoff}, "timeout": timeout}
}

func flowAttempt(start, end time.Time, failure map[string]any) map[string]any {
	a := map[string]any{"start": flowTime(start), "end": flowTime(end), "success": nil, "error": nil}
	if !end.IsZero() {
		a["success"] = failure == nil
	}
	if failure != nil {
		a["error"] = failure
	}
	return a
}

// did adds a step that is over after took.
func (in *flowInstance) did(name string, start time.Time, took time.Duration, output any) {
	in.steps = append(in.steps, map[string]any{"type": "step", "name": name, "start": flowTime(start), "end": flowTime(start.Add(took)), "success": true, "error": nil, "output": in.set(name, output),
		"attempts": []any{flowAttempt(start, start.Add(took), nil)}, "config": flowConfig(5, 10000, "exponential", "10 minutes")})
}

// begin starts the plan's step n, or ends the instance after the last one.
func (in *flowInstance) begin(f *flow, n int) {
	now := time.Now()
	if n >= len(f.plan) {
		in.status, in.ended, in.output, in.live = "complete", now, f.result, false
		return
	}
	p := f.plan[n]
	switch p.kind {
	case "sleep":
		in.status = "waiting"
		in.steps = append(in.steps, map[string]any{"type": "sleep", "name": p.name, "start": flowTime(now), "end": flowTime(now.Add(p.timeout)), "finished": false, "error": nil})
	case "waitForEvent":
		in.status = "waiting"
		in.steps = append(in.steps, map[string]any{"type": "waitForEvent", "name": p.name, "start": flowTime(now), "end": flowTime(now.Add(p.timeout)), "finished": false, "error": nil, "output": nil, "event_type": p.event})
	default:
		in.status = "running"
		in.steps = append(in.steps, map[string]any{"type": "step", "name": p.name, "start": flowTime(now), "end": nil, "success": nil, "output": nil,
			"attempts": []any{flowAttempt(now, time.Time{}, nil)}, "config": flowConfig(5, 10000, "exponential", "10 minutes")})
	}
}

// tick moves a live instance on.
func (in *flowInstance) tick(f *flow) {
	if !in.live {
		return
	}
	now := time.Now()
	switch in.status {
	case "queued":
		in.started = now
		in.begin(f, len(in.steps))
	case "waitingForPause":
		in.status = "paused"
	case "rollingBack":
		start := now.Add(-300 * time.Millisecond)
		in.steps = append(in.steps, map[string]any{"type": "rollback", "name": in.steps[0]["name"], "start": flowTime(start), "end": flowTime(now), "success": true, "output": nil,
			"attempts": []any{flowAttempt(start, now, nil)}, "config": flowConfig(5, 10000, "exponential", "10 minutes")})
		in.rollback = map[string]any{"outcome": "complete", "error": nil}
		in.terminate()
	case "running", "waiting":
		n := len(in.steps) - 1
		if n < 0 || n >= len(f.plan) || f.plan[n].kind == "waitForEvent" && in.steps[n]["finished"] == false {
			return
		}
		if step := in.steps[n]; step["success"] != true && step["finished"] != true {
			in.end(f.plan[n], step)
		}
		in.begin(f, n+1)
	}
}

// end finishes a step of the plan.
func (in *flowInstance) end(p flowStep, step map[string]any) {
	now := time.Now()
	step["end"] = flowTime(now)
	switch p.kind {
	case "sleep":
		step["finished"] = true
	case "step":
		step["success"], step["output"] = true, in.set(p.name, p.output)
		attempt := step["attempts"].([]any)[0].(map[string]any)
		attempt["end"], attempt["success"] = flowTime(now), true
	}
}

func (in *flowInstance) terminate() {
	in.steps = append(in.steps, map[string]any{"type": "termination", "trigger": map[string]any{"source": "api"}})
	in.status, in.ended, in.live = "terminated", time.Now(), false
}

func (in *flowInstance) trigger() map[string]any {
	t := map[string]any{"source": in.source}
	if in.event != nil {
		t["event"] = in.event
	}
	return t
}

func (in *flowInstance) modified() time.Time {
	if !in.ended.IsZero() {
		return in.ended
	}
	if !in.started.IsZero() {
		return in.started
	}
	return in.created
}

// graph is what Cloudflare reads out of the flow's code, nil for a flow without a plan.
func (f *flow) graph() any {
	if f.plan == nil {
		return nil
	}
	do := func(name string, limit int) map[string]any {
		return map[string]any{"type": "step_do", "name": name, "config": flowConfig(limit, "10 seconds", "exponential", "10 minutes")}
	}
	nodes, functions := []any{}, map[string]any{}
	if f.name == "order-fulfilment" {
		// The code does more than an instance shows.
		block := func(nodes ...any) map[string]any { return map[string]any{"type": "block", "nodes": nodes} }
		functions["notifyCustomer"] = map[string]any{"type": "function_def", "name": "notifyCustomer", "nodes": []any{do("send confirmation", 5)}}
		nodes = append(nodes, do("reserve stock", 5),
			map[string]any{"type": "try", "try_block": block(do("charge card", 3)), "finally_block": nil,
				"catch_block": block(map[string]any{"type": "function_call", "name": "notifyCustomer"}, map[string]any{"type": "break", "kind": "return"})},
			map[string]any{"type": "parallel", "kind": "all", "nodes": []any{do("plan picking", 5), do("print label", 5)}},
			map[string]any{"type": "step_wait_for_event", "name": "wait for packing", "options": map[string]any{"event_type": "order-packed", "timeout": "24 hours"}},
			map[string]any{"type": "if", "branches": []any{
				map[string]any{"condition": "order.total > 100", "nodes": []any{map[string]any{"type": "loop", "nodes": []any{do("ask for a signature", 2), map[string]any{"type": "step_sleep", "name": "wait a day", "duration": "1 day"}}}}},
				map[string]any{"condition": nil, "nodes": []any{map[string]any{"type": "step_sleep", "name": "let the courier collect", "duration": 600000}}}}},
			map[string]any{"type": "function_call", "name": "notifyCustomer"})
	} else {
		for _, p := range f.plan {
			name := strings.TrimSuffix(p.name, "-1")
			if p.kind == "sleep" {
				nodes = append(nodes, map[string]any{"type": "step_sleep", "name": name, "duration": p.timeout.Milliseconds()})
				continue
			}
			nodes = append(nodes, do(name, 5))
		}
	}
	return map[string]any{"version": 1, "workflow": map[string]any{"class_name": f.class, "functions": functions, "nodes": nodes, "payload": map[string]any{"type": "unknown"}}}
}

// workflowsData answers Workflows. The first account has a few, with an instance in every state.
func workflowsData(s *Server) {
	accounts := map[string][]*flow{}
	retention := map[string]map[string]any{AccountID: {"default_retention": map[string]any{"success_retention": 7 * 24 * 3600 * 1000, "error_retention": 14 * 24 * 3600 * 1000}}}

	version := func(f *flow, at time.Time, more map[string]any) string {
		v := map[string]any{"id": s.uuid(), "class_name": f.class, "created_on": flowTime(at), "modified_on": flowTime(at), "has_dag": true, "language": "javascript", "workflow_id": f.id}
		maps.Copy(v, more)
		f.versions = append([]map[string]any{v}, f.versions...)
		return v["id"].(string)
	}
	add := func(name, class, script string, age time.Duration) *flow {
		f := &flow{id: s.uuid(), name: name, class: class, script: script, created: demoTime.Add(-age)}
		version(f, f.created, nil)
		accounts[AccountID] = append(accounts[AccountID], f)
		return f
	}
	run := func(f *flow, id, status, source string, ago, took time.Duration, params any) *flowInstance {
		start := time.Now().Add(-ago)
		in := &flowInstance{id: id, status: status, source: source, version: f.versions[0]["id"].(string), created: start, started: start.Add(120 * time.Millisecond), params: params, full: map[string]any{}, streams: map[string][]byte{}}
		if flowFinished(status) {
			in.ended = in.started.Add(took)
		}
		f.instances = append(f.instances, in)
		return in
	}

	orders := add("order-fulfilment", "OrderFulfilment", "acme-api", 120*24*time.Hour)
	version(orders, demoTime.Add(-20*24*time.Hour), nil)
	version(orders, demoTime, map[string]any{"default_retention": map[string]any{"success_retention": 3 * 24 * 3600 * 1000, "error_retention": 30 * 24 * 3600 * 1000}, "limits": map[string]any{"steps": 2000}, "concurrency": map[string]any{"limit": 50}})
	reserved := map[string]any{"warehouse": "lisbon", "reserved": []any{map[string]any{"sku": "AC-1042", "quantity": 2}, map[string]any{"sku": "AC-2210", "quantity": 1}}}
	orders.plan = []flowStep{
		{kind: "step", name: "reserve stock-1", output: reserved},
		{kind: "step", name: "charge card-1", output: map[string]any{"charge": "ch_3Q8", "amount": 84.5}},
		{kind: "waitForEvent", name: "wait for packing-1", event: "order-packed", timeout: 24 * time.Hour},
		{kind: "step", name: "send confirmation-1", output: "queued as msg_7741"},
	}
	orders.result = map[string]any{"order": "A-20420", "shipped": true}
	order := func(number string, total float64) map[string]any {
		return map[string]any{"order": number, "total": total, "customer": map[string]any{"name": "Ines Moreau", "country": "FR"}}
	}

	done := run(orders, "order-A-20398", "complete", "binding", 26*time.Hour, 3*time.Hour+12*time.Minute, order("A-20398", 129))
	done.did("reserve stock-1", done.started, 412*time.Millisecond, reserved)
	picks := []any{}
	for i := range 80 {
		picks = append(picks, map[string]any{"shelf": fmt.Sprintf("%c-%02d", 'A'+i%6, i), "sku": fmt.Sprintf("AC-%04d", 1000+i), "quantity": 1 + i%3})
	}
	done.did("plan picking-1", done.started.Add(time.Second), 2300*time.Millisecond, map[string]any{"route": picks})
	at := done.started.Add(4 * time.Second)
	done.steps = append(done.steps, map[string]any{"type": "waitForEvent", "name": "wait for packing-1", "start": flowTime(at), "end": flowTime(at.Add(3 * time.Hour)), "finished": true, "error": nil, "event_type": "order-packed",
		"output": done.set("wait for packing-1", map[string]any{"type": "order-packed", "payload": map[string]any{"boxes": 1, "weight": 2.4}, "timestamp": flowTime(at.Add(3 * time.Hour))})})
	at = at.Add(3 * time.Hour)
	label := []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n1 0 obj\n<< /Type /Catalog >>\nendobj\n")
	done.streams["print label-1"] = label
	done.did("print label-1", at, 1900*time.Millisecond, nil)
	at = at.Add(2 * time.Second)
	done.steps = append(done.steps, map[string]any{"type": "sleep", "name": "let the courier collect-1", "start": flowTime(at), "end": flowTime(at.Add(10 * time.Minute)), "finished": true, "error": nil})
	at = at.Add(10 * time.Minute)
	done.did("send confirmation-1", at, 640*time.Millisecond, "queued as msg_7702")
	done.did("send confirmation-2", at.Add(time.Second), 590*time.Millisecond, "queued as msg_7703")
	done.output = map[string]any{"order": "A-20398", "shipped": true, "tracking": "LX449102278PT"}

	declined := run(orders, "order-A-20405", "errored", "binding", 9*time.Hour, 2*time.Minute+35*time.Second, order("A-20405", 18.9))
	declined.did("reserve stock-1", declined.started, 388*time.Millisecond, reserved)
	refusal := flowError("PaymentError", "The card was declined: insufficient_funds")
	at = declined.started.Add(time.Second)
	charge := map[string]any{"type": "step", "name": "charge card-1", "start": flowTime(at), "end": flowTime(at.Add(150 * time.Second)), "success": false, "output": nil, "error": refusal, "config": flowConfig(3, "10 seconds", "exponential", "30 seconds")}
	attempts := []any{}
	for i, wait := range []time.Duration{0, 11 * time.Second, 32 * time.Second, 148 * time.Second} {
		failure := refusal
		if i == 0 {
			failure = flowError("TimeoutError", "The payment provider did not answer within 30 seconds")
		}
		attempts = append(attempts, flowAttempt(at.Add(wait), at.Add(wait+2*time.Second), failure))
	}
	charge["attempts"] = attempts
	declined.steps = append(declined.steps, charge)
	undone := declined.ended.Add(-time.Second)
	declined.steps = append(declined.steps, map[string]any{"type": "rollback", "name": "reserve stock-1", "start": flowTime(undone), "end": flowTime(undone.Add(240 * time.Millisecond)), "success": true, "output": nil,
		"attempts": []any{flowAttempt(undone, undone.Add(240*time.Millisecond), nil)}, "config": flowConfig(5, 10000, "exponential", "10 minutes")})
	declined.failure, declined.rollback = refusal, map[string]any{"outcome": "complete", "error": nil}

	stopped := run(orders, "order-A-20409", "terminated", "binding", 7*time.Hour, 40*time.Minute, order("A-20409", 42))
	stopped.did("reserve stock-1", stopped.started, 401*time.Millisecond, reserved)
	stopped.steps = append(stopped.steps, map[string]any{"type": "termination", "trigger": map[string]any{"source": "api"}})

	held := run(orders, "order-A-20411", "paused", "binding", 5*time.Hour, 0, order("A-20411", 210))
	held.did("reserve stock-1", held.started, 377*time.Millisecond, reserved)
	held.live = true

	waits := run(orders, "order-A-20417", "waiting", "binding", 95*time.Minute, 0, order("A-20417", 84.5))
	waits.did("reserve stock-1", waits.started, 420*time.Millisecond, reserved)
	waits.did("charge card-1", waits.started.Add(time.Second), 1280*time.Millisecond, map[string]any{"charge": "ch_3Q7", "amount": 84.5})
	waits.steps[1]["config"].(map[string]any)["sensitive"] = "output"
	waits.steps[1]["output"], waits.full["charge card-1"] = "[REDACTED]", "[REDACTED]"
	at = waits.started.Add(3 * time.Second)
	waits.steps = append(waits.steps, map[string]any{"type": "waitForEvent", "name": "wait for packing-1", "start": flowTime(at), "end": flowTime(at.Add(24 * time.Hour)), "finished": false, "error": nil, "output": nil, "event_type": "order-packed"})
	waits.live = true

	retries := run(orders, "order-A-20418", "running", "binding", 4*time.Minute, 0, order("A-20418", 12.5))
	retries.did("reserve stock-1", retries.started, 395*time.Millisecond, reserved)
	at = retries.started.Add(time.Second)
	retries.steps = append(retries.steps, map[string]any{"type": "step", "name": "charge card-1", "start": flowTime(at), "end": nil, "success": nil, "output": nil, "config": flowConfig(3, "10 seconds", "exponential", "30 seconds"),
		"attempts": []any{flowAttempt(at, at.Add(30*time.Second), flowError("TimeoutError", "The payment provider did not answer within 30 seconds"))}})

	images := add("image-pipeline", "ImagePipeline", "image-resizer", 60*24*time.Hour)
	images.plan = []flowStep{{kind: "step", name: "fetch original-1", output: map[string]any{"bytes": 481220, "type": "image/jpeg"}}, {kind: "step", name: "resize-1", output: []any{320, 640, 1280}}, {kind: "sleep", name: "wait for the cache-1", timeout: time.Minute}, {kind: "step", name: "publish-1", output: "ok"}}
	images.result = "published"
	for i := range 130 {
		status, took := "complete", time.Duration(2200+i*37%1900)*time.Millisecond
		if i%29 == 7 {
			status = "errored"
		}
		in := run(images, s.uuid(), status, "event", time.Duration(130-i)*17*time.Minute, took, map[string]any{"key": fmt.Sprintf("products/%04d.jpg", 130-i)})
		in.event = map[string]any{"type": "object-created", "source": map[string]any{"bucket": "acme-media"}}
		in.did("fetch original-1", in.started, 300*time.Millisecond, images.plan[0].output)
		if status == "errored" {
			in.failure = flowError("Error", "The original is not an image")
			continue
		}
		in.did("resize-1", in.started.Add(400*time.Millisecond), took-600*time.Millisecond, images.plan[1].output)
		in.did("publish-1", in.started.Add(took-200*time.Millisecond), 180*time.Millisecond, "ok")
		in.output = "published"
	}

	digest := add("weekly-digest", "WeeklyDigest", "acme-api", 45*24*time.Hour)
	tomorrow := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 1)
	monday := tomorrow.AddDate(0, 0, int(7+time.Monday-tomorrow.Weekday())%7)
	digest.schedules = []map[string]any{{"cron": "0 6 * * MON", "next_instance": flowTime(monday.Add(6 * time.Hour))}, {"cron": "*/30 9-17 * * *", "next_instance": flowTime(tomorrow.Add(9 * time.Hour))}}
	digest.plan = []flowStep{{kind: "step", name: "collect-1", output: map[string]any{"stories": 12}}, {kind: "step", name: "send-1", output: 4210}}
	digest.result = 4210
	sent := run(digest, "cron-*/30 9-17 * * *-1798272000000", "complete", "cron", 3*time.Hour, 4*time.Second, map[string]any{})
	sent.schedule = map[string]any{"cron": "*/30 9-17 * * *", "scheduledTime": sent.created.UnixMilli()}
	sent.did("collect-1", sent.started, 900*time.Millisecond, map[string]any{"stories": 12})
	sent.did("send-1", sent.started.Add(time.Second), 3*time.Second, 4210)
	sent.output = 4210

	add("onboarding", "Onboarding", "auth", 12*24*time.Hour).jurisdiction = "eu"
	add("legacy-import", "LegacyImport", "importer", 300*24*time.Hour).scriptDeleted = true

	describe := func(f *flow) map[string]any {
		counts := map[string]any{}
		var last time.Time
		for _, status := range []string{"queued", "running", "paused", "errored", "terminated", "complete", "waitingForPause", "waiting", "rollingBack"} {
			counts[status] = 0
		}
		for _, in := range f.instances {
			counts[in.status] = counts[in.status].(int) + 1
			if in.created.After(last) {
				last = in.created
			}
		}
		out := map[string]any{"id": f.id, "name": f.name, "class_name": f.class, "script_name": f.script, "created_on": flowTime(f.created), "modified_on": f.versions[0]["modified_on"], "triggered_on": flowTime(last), "instances": counts}
		if f.jurisdiction != "" {
			out["jurisdiction"] = f.jurisdiction
		}
		if f.scriptDeleted {
			out["script_deleted"] = true
		}
		if f.schedules != nil {
			out["schedules"] = f.schedules
		}
		return out
	}
	s.HandleGraphQL("workflowsAdaptiveGroups", func(r *Request) Response {
		var in struct {
			Query     string
			Variables struct{ Account, Workflow, From, To string }
		}
		r.Decode(&in)
		// How many start in a busy hour, and how long one takes in seconds.
		load := map[string][2]float64{"order-fulfilment": {6, 5200}, "image-pipeline": {4.4, 3.1}, "weekly-digest": {1.6, 4}}[in.Variables.Workflow]
		if !slices.ContainsFunc(accounts[in.Variables.Account], func(f *flow) bool { return f.name == in.Variables.Workflow }) {
			load = [2]float64{}
		}
		return overTime(in.Query, in.Variables.From, in.Variables.To, func(_ time.Time, i int, busy, hours float64) []map[string]any {
			started := math.Round(load[0] * busy * hours)
			if started == 0 {
				return nil
			}
			errored, terminated := math.Floor(started/24), 0.0
			if i%24 == 15 {
				errored = math.Ceil(started / 3)
			}
			if i%9 == 4 && load[1] > 60 {
				terminated = 1
			}
			group := func(event string, count, wall float64) map[string]any {
				return map[string]any{"count": count, "dimensions": map[string]any{"eventType": event}, "sum": map[string]any{"wallTime": math.Round(wall*100) / 100}}
			}
			complete := max(started-errored-terminated, 0)
			return []map[string]any{group("WORKFLOW_START", started, 0), group("STEP_SUCCESS", complete*3, 0), group("WORKFLOW_SUCCESS", complete, complete*load[1]*(0.7+busy/2)), group("WORKFLOW_FAILURE", errored, errored*load[1]*0.2), group("WORKFLOW_TERMINATED", terminated, terminated*load[1]*0.4)}
		})
	})
	noFlow := Refuse(http.StatusNotFound, 10200, "workflows.api.error.workflow.not_found")
	noInstance := Refuse(http.StatusNotFound, 10400, "workflows.api.error.instance.not_found")
	bad := Refuse(http.StatusBadRequest, 10001, "workflows.api.error.body")
	on := func(pattern string, h func(r *Request, f *flow) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" /accounts/{account}/workflows/{workflow}"+path, func(r *Request) Response {
			for _, f := range accounts[r.PathValue("account")] {
				if f.name == r.PathValue("workflow") {
					return h(r, f)
				}
			}
			return noFlow
		})
	}
	of := func(pattern string, h func(r *Request, f *flow, in *flowInstance) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		on(method+" /instances/{instance}"+path, func(r *Request, f *flow) Response {
			for _, in := range f.instances {
				if in.id == r.PathValue("instance") {
					return h(r, f, in)
				}
			}
			return noInstance
		})
	}

	s.Handle("GET /accounts/{account}/workflows", func(r *Request) Response {
		all := []map[string]any{}
		for _, f := range accounts[r.PathValue("account")] {
			if strings.Contains(f.name, r.URL.Query().Get("search")) {
				all = append(all, describe(f))
			}
		}
		return Page(r, all)
	})
	s.Handle("GET /accounts/{account}/workflows/settings", func(r *Request) Response {
		if set := retention[r.PathValue("account")]; set != nil {
			return Result(set)
		}
		return Result(map[string]any{})
	})
	on("GET ", func(_ *Request, f *flow) Response { return Result(describe(f)) })
	on("DELETE ", func(r *Request, f *flow) Response {
		account := r.PathValue("account")
		accounts[account] = slices.DeleteFunc(accounts[account], func(o *flow) bool { return o == f })
		return Result(map[string]any{"status": "ok", "success": true})
	})
	on("PUT ", func(r *Request, f *flow) Response {
		var b struct {
			Class       string           `json:"class_name"`
			Script      string           `json:"script_name"`
			Concurrency map[string]any   `json:"concurrency"`
			Limits      map[string]any   `json:"limits"`
			Retention   map[string]any   `json:"default_retention"`
			Schedules   []map[string]any `json:"schedules"`
		}
		if json.Unmarshal(r.Body, &b) != nil || b.Class == "" || b.Script == "" {
			return bad
		}
		if f.scriptDeleted {
			return Refuse(http.StatusNotFound, 10200, "workflows.api.error.script.not_found")
		}
		for _, kept := range b.Retention {
			if ms, number := kept.(float64); number && ms > 30*24*3600*1000 {
				return bad
			}
		}
		// What the request leaves out is gone, as a deployment without it has it.
		more := map[string]any{}
		for name, set := range map[string]map[string]any{"concurrency": b.Concurrency, "limits": b.Limits, "default_retention": b.Retention} {
			if set != nil {
				more[name] = set
			}
		}
		next := map[any]any{}
		for _, s := range f.schedules {
			next[s["cron"]] = s["next_instance"]
		}
		for _, s := range b.Schedules {
			s["next_instance"] = next[s["cron"]]
		}
		f.class, f.script, f.schedules = b.Class, b.Script, b.Schedules
		out := describe(f)
		out["version_id"] = version(f, time.Now(), more)
		return Result(out)
	})
	noVersion := Refuse(http.StatusNotFound, 10300, "workflows.api.error.version.not_found")
	on("GET /versions/{version}", func(r *Request, f *flow) Response {
		for _, v := range f.versions {
			if v["id"] == r.PathValue("version") {
				return Result(v)
			}
		}
		return noVersion
	})
	on("GET /versions/{version}/graph", func(r *Request, f *flow) Response {
		for _, v := range f.versions {
			if v["id"] == r.PathValue("version") {
				return Result(map[string]any{"id": v["id"], "class_name": f.class, "created_on": v["created_on"], "modified_on": v["modified_on"], "workflow_id": f.id, "graph": f.graph()})
			}
		}
		return noVersion
	})
	on("GET /versions", func(r *Request, f *flow) Response { return Page(r, f.versions) })
	on("GET /instances", func(r *Request, f *flow) Response {
		q := r.URL.Query()
		if q.Has("cursor") && q.Has("page") {
			return bad
		}
		size, _ := strconv.Atoi(q.Get("per_page"))
		if size == 0 {
			size = 50
		}
		if size > 100 {
			return bad
		}
		var from, to time.Time
		for name, bound := range map[string]*time.Time{"date_start": &from, "date_end": &to} {
			if text := q.Get(name); text != "" {
				at, err := time.Parse(time.RFC3339, text)
				if err != nil || !strings.HasSuffix(text, "Z") {
					return bad
				}
				*bound = at
			}
		}
		all, info := []map[string]any{}, map[string]any{"per_page": size}
		// The cursor is the last instance's place, so that those started since move nothing.
		before := len(f.instances)
		if n, err := strconv.Atoi(strings.TrimPrefix(q.Get("cursor"), "c")); err == nil {
			before = min(n, before)
		}
		for i := before - 1; i >= 0; i-- {
			in := f.instances[i]
			in.tick(f)
			if want := q.Get("status"); want != "" && in.status != want || in.created.Before(from) || !to.IsZero() && in.created.After(to) {
				continue
			}
			if len(all) == size {
				info["cursor"] = "c" + strconv.Itoa(i+1)
				break
			}
			all = append(all, map[string]any{"id": in.id, "status": in.status, "version_id": in.version, "workflow_id": f.id, "created_on": flowTime(in.created), "modified_on": flowTime(in.modified()),
				"started_on": flowTime(in.started), "ended_on": flowTime(in.ended), "trigger_source": in.source, "trigger": in.trigger()})
		}
		info["count"], info["total_count"] = len(all), len(f.instances)
		return envelope(http.StatusOK, map[string]any{"result": all, "result_info": info})
	})
	on("POST /instances", func(r *Request, f *flow) Response {
		var b struct {
			ID *string `json:"instance_id"`
			// Params are what the Worker gets: a string when a string is sent, whatever it holds.
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(r.Body, &b) != nil {
			return bad
		}
		id := s.uuid()
		if b.ID != nil {
			id = *b.ID
			if len(id) > 100 || !flowName.MatchString(id) || flowReserved.MatchString(id) {
				return bad
			}
		}
		if slices.ContainsFunc(f.instances, func(in *flowInstance) bool { return in.id == id }) {
			return Refuse(http.StatusBadRequest, 10405, "workflows.api.error.instance.already_exists")
		}
		if f.scriptDeleted {
			return Refuse(http.StatusNotFound, 10200, "workflows.api.error.script.not_found")
		}
		var params any = map[string]any{}
		if b.Params != nil && json.Unmarshal(b.Params, &params) != nil {
			return bad
		}
		in := &flowInstance{id: id, status: "queued", source: "api", version: f.versions[0]["id"].(string), created: time.Now(), params: params, full: map[string]any{}, streams: map[string][]byte{}, live: true}
		f.instances = append(f.instances, in)
		return Result(map[string]any{"id": id, "status": in.status, "version_id": in.version, "workflow_id": f.id, "trigger_source": "api"})
	})
	of("GET ", func(_ *Request, f *flow, in *flowInstance) Response {
		in.tick(f)
		output := in.output
		if _, number := output.(int); !number {
			output = flowText(output)
		}
		out := map[string]any{"status": in.status, "versionId": in.version, "params": in.params, "output": output, "error": nil, "success": nil, "queued": flowTime(in.created), "start": flowTime(in.started), "end": flowTime(in.ended),
			"trigger": in.trigger(), "steps": append([]map[string]any{}, in.steps...), "step_count": len(in.steps)}
		if flowFinished(in.status) {
			out["success"] = in.status == "complete"
		}
		if in.failure != nil {
			out["error"] = in.failure
		}
		if in.rollback != nil {
			out["rollback"] = in.rollback
		}
		if in.schedule != nil {
			out["schedule"] = in.schedule
		}
		return Result(out)
	})
	of("GET /step", func(r *Request, _ *flow, in *flowInstance) Response {
		q := r.URL.Query()
		if kind := q.Get("type"); kind != "step" && (kind != "waitForEvent" || q.Has("attempt")) {
			return bad
		}
		for _, step := range in.steps {
			if step["name"] != q.Get("name") || step["type"] != q.Get("type") {
				continue
			}
			if data, ok := in.streams[q.Get("name")]; ok {
				return Raw("application/octet-stream", data)
			}
			status := "running"
			if step["success"] == true || step["finished"] == true {
				status = "complete"
			} else if step["success"] == false {
				status = "errored"
			}
			return Result(map[string]any{"status": status, "output": in.full[q.Get("name")]})
		}
		return Refuse(http.StatusNotFound, 10400, "workflows.api.error.step.not_found")
	})
	of("PATCH /status", func(r *Request, _ *flow, in *flowInstance) Response {
		var b struct {
			Status   string `json:"status"`
			Rollback bool   `json:"rollback"`
			From     *struct {
				Name  string `json:"name"`
				Count int    `json:"count"`
				Type  string `json:"type"`
			} `json:"from"`
		}
		r.Decode(&b)
		over := Refuse(http.StatusConflict, 10402, "Cannot "+b.Status+" instance since its on a finite state")
		switch b.Status {
		case "pause":
			switch in.status {
			case "running":
				in.status, in.live = "waitingForPause", true
			case "queued", "waiting":
				in.status = "paused"
			case "complete", "errored", "terminated":
				return over
			}
		case "resume":
			if in.status == "paused" || in.status == "waitingForPause" {
				in.status = "running"
				if n := len(in.steps); n > 0 && in.steps[n-1]["finished"] == false {
					in.status = "waiting"
				}
			}
		case "terminate":
			if flowFinished(in.status) {
				return over
			}
			if b.Rollback && len(in.steps) > 0 {
				in.status, in.live = "rollingBack", true
			} else {
				in.terminate()
			}
		case "restart":
			if in.status == "queued" || in.status == "waitingForPause" || in.status == "rollingBack" {
				return Refuse(http.StatusConflict, 10403, "workflows.api.error.instance.not_restartable")
			}
			keep := 0
			if b.From != nil {
				kind := b.From.Type
				if kind == "" || kind == "do" {
					kind = "step"
				}
				keep = slices.IndexFunc(in.steps, func(step map[string]any) bool {
					return step["type"] == kind && step["name"] == fmt.Sprintf("%s-%d", b.From.Name, max(b.From.Count, 1))
				})
				if keep < 0 {
					return Refuse(http.StatusBadRequest, 10404, "workflows.api.error.step.not_found")
				}
			}
			in.steps = slices.Clone(in.steps[:keep])
			in.status, in.live, in.started, in.ended, in.output, in.failure, in.rollback = "queued", true, time.Time{}, time.Time{}, nil, nil, nil
		default:
			return bad
		}
		return Result(map[string]any{"status": in.status, "timestamp": flowTime(time.Now())})
	})
	of("POST /events/{event}", func(r *Request, _ *flow, in *flowInstance) Response {
		if !flowName.MatchString(r.PathValue("event")) || !json.Valid(r.Body) {
			return bad
		}
		if flowFinished(in.status) {
			return Refuse(http.StatusBadRequest, 10406, "Cannot send an event to an instance that is not running")
		}
		if n := len(in.steps) - 1; n >= 0 && in.steps[n]["event_type"] == r.PathValue("event") && in.steps[n]["finished"] == false {
			var payload any
			r.Decode(&payload)
			name, now := in.steps[n]["name"].(string), flowTime(time.Now())
			in.steps[n]["finished"], in.steps[n]["end"] = true, now
			in.steps[n]["output"] = in.set(name, map[string]any{"type": r.PathValue("event"), "payload": payload, "timestamp": now})
		}
		return Result(map[string]any{"instanceId": in.id, "timestamp": flowTime(time.Now())})
	})
}

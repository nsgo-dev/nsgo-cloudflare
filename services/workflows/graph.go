package workflows

import (
	"context"
	"encoding/json"
	"net/http"
)

// NodeType is what a Node is.
type NodeType string

// The types of a node: Cloudflare's, and NodeBranch, NodeCatch and NodeFinally for the parts it has inside others.
const (
	NodeDo         NodeType = "step_do"
	NodeSleep      NodeType = "step_sleep"
	NodeSleepUntil NodeType = "step_sleep_until"
	NodeWait       NodeType = "step_wait_for_event"
	NodeRunner     NodeType = "step_runner"
	NodeDynamic    NodeType = "step_dynamic"
	NodeLoop       NodeType = "loop"
	NodeParallel   NodeType = "parallel"
	NodeIf         NodeType = "if"
	NodeSwitch     NodeType = "switch"
	NodeBranch     NodeType = "branch"
	NodeTry        NodeType = "try"
	NodeCatch      NodeType = "catch"
	NodeFinally    NodeType = "finally"
	NodeCall       NodeType = "function_call"
	NodeBreak      NodeType = "break"
)

// Node is a step in a workflow's code, or what holds steps, such as a loop.
type Node struct {
	// Type is one of the constants, or one newer than this package.
	Type NodeType
	// Name is what the code calls a step or a function, and what a NodeSwitch goes by.
	Name string
	// Duration is how long a NodeSleep sleeps, and how long a NodeWait waits at most, as in a Retry; Until is the time a NodeSleepUntil wakes, as the code has it.
	Duration, Until string
	// Event is the type of the event a NodeWait waits for.
	Event string
	// Command is what a NodeRunner runs.
	Command string
	// Retry is when a NodeDo or a NodeRunner is tried again, nil when the code does not say.
	Retry *Retry
	// Kind is when a NodeParallel is over, as of JavaScript's Promise: "all", "all_settled", "any" or "race". Of a NodeBreak it is "break" or "return".
	Kind string
	// Condition is when a NodeBranch is taken, empty for when no other is.
	Condition string
	// Nodes are what it holds, in the code's order.
	Nodes []Node
}

type graphNode struct {
	Type         NodeType        `json:"type"`
	Name         string          `json:"name"`
	Duration     json.RawMessage `json:"duration"`
	Timestamp    string          `json:"timestamp"`
	Kind         string          `json:"kind"`
	Discriminant string          `json:"discriminant"`
	Config       *struct {
		Retries struct {
			Limit   float64         `json:"limit"`
			Delay   json.RawMessage `json:"delay"`
			Backoff string          `json:"backoff"`
		} `json:"retries"`
		Timeout json.RawMessage `json:"timeout"`
	} `json:"config"`
	Options *struct {
		Event   string          `json:"event_type"`
		Timeout json.RawMessage `json:"timeout"`
		Command string          `json:"command"`
	} `json:"options"`
	Nodes    []graphNode `json:"nodes"`
	Branches []struct {
		Condition string      `json:"condition"`
		Nodes     []graphNode `json:"nodes"`
	} `json:"branches"`
	Try     *graphNode `json:"try_block"`
	Catch   *graphNode `json:"catch_block"`
	Finally *graphNode `json:"finally_block"`
}

// reading makes Nodes of an answer's.
type reading struct {
	functions map[string]graphNode
	// told are the functions whose steps are in the graph already. Telling them at every call could make it as large as calls of calls multiply, or never end.
	told map[string]bool
}

func (r *reading) nodes(in []graphNode) []Node {
	var out []Node
	for _, n := range in {
		switch n.Type {
		case "":
			continue
		case "block", "start":
			// These only group what is in them.
			out = append(out, r.nodes(n.Nodes)...)
			continue
		}
		out = append(out, r.node(n))
	}
	return out
}

func (r *reading) node(n graphNode) Node {
	out := Node{Type: n.Type, Name: n.Name, Duration: words(n.Duration), Until: n.Timestamp, Kind: n.Kind}
	if n.Config != nil {
		out.Retry = &Retry{Limit: int(n.Config.Retries.Limit), Delay: words(n.Config.Retries.Delay), Timeout: words(n.Config.Timeout), Backoff: n.Config.Retries.Backoff}
	}
	if n.Options != nil {
		out.Event, out.Command = n.Options.Event, n.Options.Command
		if n.Type == NodeWait {
			out.Duration = words(n.Options.Timeout)
		}
	}
	switch n.Type {
	case NodeIf, NodeSwitch:
		if n.Type == NodeSwitch {
			out.Name = n.Discriminant
		}
		for _, b := range n.Branches {
			out.Nodes = append(out.Nodes, Node{Type: NodeBranch, Condition: b.Condition, Nodes: r.nodes(b.Nodes)})
		}
	case NodeTry:
		if n.Try != nil {
			out.Nodes = r.nodes(n.Try.Nodes)
		}
		if n.Catch != nil {
			out.Nodes = append(out.Nodes, Node{Type: NodeCatch, Nodes: r.nodes(n.Catch.Nodes)})
		}
		if n.Finally != nil {
			out.Nodes = append(out.Nodes, Node{Type: NodeFinally, Nodes: r.nodes(n.Finally.Nodes)})
		}
	case NodeCall:
		if f, ok := r.functions[n.Name]; ok && !r.told[n.Name] {
			r.told[n.Name] = true
			out.Nodes = r.nodes(f.Nodes)
		}
	default:
		out.Nodes = r.nodes(n.Nodes)
	}
	return out
}

// Graph returns what the code of a workflow's version does, as Cloudflare read it: none when it did not, as for Python. The steps of a function are in its first call.
func (c *Client) Graph(ctx context.Context, account, workflow, version string) ([]Node, error) {
	var got struct {
		Graph *struct {
			Workflow struct {
				Nodes     []graphNode          `json:"nodes"`
				Functions map[string]graphNode `json:"functions"`
			} `json:"workflow"`
		} `json:"graph"`
	}
	// The SDK leaves what nodes hold undecoded.
	if err := c.session.JSON(ctx, http.MethodGet, at(account, workflow, "versions", version, "graph"), nil, nil, &got); err != nil || got.Graph == nil {
		return nil, err
	}
	r := reading{functions: got.Graph.Workflow.Functions, told: map[string]bool{}}
	return r.nodes(got.Graph.Workflow.Nodes), nil
}

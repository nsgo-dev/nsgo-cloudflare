package tail_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/tail"
)

func TestPrintedParity(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`"simple text"`, `simple text`},
		{`"escaped \"quote\"\nline2"`, "escaped \"quote\"\nline2"},
		{`null`, `null`},
		{`true`, `true`},
		{`42`, `42`},
		{`{"a":1,"b":"hello world"}`, `{"a":1,"b":"hello world"}`},
		{` { "a" : 1 , "b" : [ 2 , 3 ] } `, `{"a":1,"b":[2,3]}`},
		{`not valid json`, `not valid json`},
	}
	for _, tc := range cases {
		if got := tail.Printed(json.RawMessage(tc.in)); got != tc.want {
			t.Errorf("Printed(%s) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseVariants(t *testing.T) {
	if _, ok := tail.Parse([]byte(`{"type":"ack"}`)); ok {
		t.Fatal("non-event parsed as event")
	}
	raw := []byte(`{
		"outcome": "exception",
		"entrypoint": "Billing",
		"eventTimestamp": 1764581400000,
		"cpuTime": 2.5,
		"wallTime": 12.0,
		"event": {"rpcMethod": "charge"},
		"logs": [
			{"timestamp": 1764581400001, "level": "info", "message": ["only one"]},
			{"timestamp": 1764581400002, "level": "warn", "message": ["user", { "id" : 7 }, null]}
		],
		"exceptions": [
			{"timestamp": 1764581400003, "name": "Error", "message": "boom\nnow", "stack": "at x:1"}
		]
	}`)
	e, ok := tail.Parse(raw)
	if !ok {
		t.Fatal("Parse failed")
	}
	if e.Trigger != tail.RPC || e.Subject != "Billing.charge" || e.CPU != 2500*time.Microsecond || e.Wall != 12*time.Millisecond {
		t.Fatalf("event header = %+v", e)
	}
	if len(e.Logs) != 2 || e.Logs[0].Text != "only one" || e.Logs[1].Text != `user {"id":7} null` {
		t.Fatalf("logs = %+v", e.Logs)
	}
	if len(e.Exceptions) != 1 || e.Exceptions[0].Message != "boom\nnow" {
		t.Fatalf("exceptions = %+v", e.Exceptions)
	}
}

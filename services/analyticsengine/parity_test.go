package analyticsengine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/analyticsengine"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestQueryParityEdgeCases(t *testing.T) {
	payload := []byte(`{
		"meta": [
			{"name":"s","type":"String"},
			{"name":"n","type":"UInt64"},
			{"name":"b","type":"Bool"},
			{"name":"missing","type":"Nullable(String)"},
			{"name":"nested","type":"Array(Int32)"}
		],
		"data": [
			{"s":"hello","n":12345678901234567890,"b":true,"nested":[1,2]},
			{"s":"","n":0,"b":false,"missing":null,"nested":{"k":1}},
			null
		]
	}`)
	s := session.New(session.Credentials{Token: "t"}, session.Config{
		HTTPClient: &http.Client{Transport: benchTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Request:    r,
			}, nil
		})},
	})
	c := analyticsengine.NewClient(s)
	got, err := c.Query(context.Background(), cftest.AccountID, "SELECT 1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	wantRows := [][]any{
		{"hello", json.Number("12345678901234567890"), true, nil, []any{json.Number("1"), json.Number("2")}},
		{"", json.Number("0"), false, nil, map[string]any{"k": json.Number("1")}},
		{nil, nil, nil, nil, nil},
	}
	if !reflect.DeepEqual(got.Rows, wantRows) {
		t.Fatalf("Rows mismatch:\ngot:  %#v\nwant: %#v", got.Rows, wantRows)
	}
	var csvBuf bytes.Buffer
	if err := got.WriteCSV(&csvBuf); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	wantCSV := "s,n,b,missing,nested\nhello,12345678901234567890,true,,\"[1,2]\"\n,0,false,,\"{\"\"k\"\":1}\"\n,,,,\n"
	if csvBuf.String() != wantCSV {
		t.Fatalf("CSV mismatch:\ngot:  %q\nwant: %q", csvBuf.String(), wantCSV)
	}
}

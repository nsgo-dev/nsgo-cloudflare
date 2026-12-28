package d1_test

import (
	"bytes"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
)

func TestRawValueAndDecodeParity(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/d1/database/{db}/raw", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":[{"success":true,"meta":{"rows_read":2,"duration":1.5},"results":{"columns":["id","flag","note","score","raw","empty_raw","nil_raw"],"rows":[
			[1,true,"line1\n\"<tag>&\"日本語",1.25e2,[0,127,255],[],null],
			[9007199254740993,false,null,-0.5,[ 1 , 2 , 3 ],null,null]
		]}}]}`))
	})
	res, err := d1.NewClient(s.Session()).Query(t.Context(), account, prod, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("rows = %d", len(res.Rows))
	}
	if res.Rows[0][1].Kind != d1.Integer || res.Rows[0][1].Text != "1" || res.Rows[1][1].Text != "0" {
		t.Fatalf("bool cells = %+v, %+v", res.Rows[0][1], res.Rows[1][1])
	}
	if res.Rows[0][3].Kind != d1.Real || res.Rows[0][3].Text != "1.25e2" {
		t.Fatalf("real cell = %+v", res.Rows[0][3])
	}
	if !res.Rows[1][0].Rounded || res.Rows[0][0].Rounded {
		t.Fatalf("rounded flags = %v, %v", res.Rows[0][0].Rounded, res.Rows[1][0].Rounded)
	}
	if !bytes.Equal(res.Rows[0][4].Bytes, []byte{0, 127, 255}) || len(res.Rows[0][5].Bytes) != 0 || res.Rows[0][5].Bytes == nil || !bytes.Equal(res.Rows[1][4].Bytes, []byte{1, 2, 3}) {
		t.Fatalf("blob cells = %+v, %+v, %+v", res.Rows[0][4], res.Rows[0][5], res.Rows[1][4])
	}

	var rows []struct {
		ID       int64   `json:"id"`
		Flag     int     `json:"flag"`
		Note     *string `json:"note"`
		Score    float64 `json:"score"`
		Raw      []byte  `json:"raw"`
		EmptyRaw []byte  `json:"empty_raw"`
		NilRaw   []byte  `json:"nil_raw"`
	}
	if err := res.Decode(&rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != 1 || rows[0].Flag != 1 || rows[0].Note == nil || *rows[0].Note != "line1\n\"<tag>&\"日本語" || rows[0].Score != 125 || !bytes.Equal(rows[0].Raw, []byte{0, 127, 255}) || rows[0].EmptyRaw == nil || len(rows[0].EmptyRaw) != 0 || rows[0].NilRaw != nil {
		t.Fatalf("decoded row 0 = %+v", rows[0])
	}
	if rows[1].ID != 9007199254740993 || rows[1].Flag != 0 || rows[1].Note != nil || rows[1].Score != -0.5 || !bytes.Equal(rows[1].Raw, []byte{1, 2, 3}) || rows[1].EmptyRaw != nil {
		t.Fatalf("decoded row 1 = %+v", rows[1])
	}
}

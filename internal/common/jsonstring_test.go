package common

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestJSONEqual(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{`{"a":1,"b":[1,2]}`, "{\n  \"b\": [1, 2],\n  \"a\": 1.0\n}", true},
		{`{"a":10}`, `{"a":1e1}`, true},
		{`{"a":[1,2]}`, `{"a":[2,1]}`, false},
		{`{"a":true}`, `{"a":"true"}`, false},
		{`not json`, `not json`, true},
		{`not json`, `{}`, false},
		{`{} {}`, `{}`, false},
		{`{"n":12345678901234567890123}`, `{"n":12345678901234567890123}`, true},
	} {
		if got := JSONEqual(tc.a, tc.b); got != tc.want {
			t.Errorf("JSONEqual(%s, %s) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestNormalizeJSON(t *testing.T) {
	if got := NormalizeJSON("{ \"b\": 1,\n \"a\": {\"d\": [true, null], \"c\": \"x\"} }"); got != `{"a":{"c":"x","d":[true,null]},"b":1}` {
		t.Fatalf("got %s", got)
	}
	if got := NormalizeJSON("{oops"); got != "{oops" {
		t.Fatalf("invalid JSON must stay as is, got %s", got)
	}
}

func TestJSONType(t *testing.T) {
	ctx := context.Background()
	typ := JSONType{}
	if !typ.Equal(JSONType{}) || typ.Equal(basetypes.StringType{}) || typ.String() == "" {
		t.Fatal("type equality")
	}
	if _, ok := typ.ValueType(ctx).(JSONValue); !ok {
		t.Fatal("value type")
	}
	v, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(tftypes.String, `{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	jv := v.(JSONValue)
	if !jv.Equal(NewJSONValue(`{"a":1}`)) || jv.Equal(NewJSONValue(`{"a": 1}`)) || jv.Equal(basetypes.NewStringValue(`{"a":1}`)) {
		t.Fatal("value equality is exact")
	}
	if _, ok := jv.Type(ctx).(JSONType); !ok {
		t.Fatal("value type")
	}
	if eq, d := jv.StringSemanticEquals(ctx, NewJSONValue(`{ "a" : 1 }`)); !eq || d.HasError() {
		t.Fatal("semantic equality")
	}
	if _, d := jv.StringSemanticEquals(ctx, basetypes.NewStringValue("x")); !d.HasError() {
		t.Fatal("foreign value type must be an error")
	}
	sv, d := typ.ValueFromString(ctx, basetypes.NewStringValue("{}"))
	if d.HasError() || sv.(JSONValue).ValueString() != "{}" {
		t.Fatal("from string")
	}
	if !NewJSONNull().IsNull() {
		t.Fatal("null")
	}
	if _, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(tftypes.Number, 1)); err == nil {
		t.Fatal("number must not convert")
	}
}

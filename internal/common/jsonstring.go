package common

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// JSONType is a string attribute holding a JSON document. Two values are
// semantically equal when they decode to the same JSON value, so key order,
// whitespace and number spelling (jsonencode vs heredoc vs the API answer)
// never show a diff. Same semantics as jsontypes.Normalized, without the extra
// module.
type JSONType struct{ basetypes.StringType }

var (
	_ basetypes.StringTypable                    = JSONType{}
	_ basetypes.StringValuableWithSemanticEquals = JSONValue{}
)

func (t JSONType) Equal(o attr.Type) bool {
	other, ok := o.(JSONType)
	return ok && t.StringType.Equal(other.StringType)
}

func (t JSONType) String() string { return "common.JSONType" }

func (t JSONType) ValueType(context.Context) attr.Value { return JSONValue{} }

func (t JSONType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return JSONValue{StringValue: in}, nil
}

func (t JSONType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	s, ok := v.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	return JSONValue{StringValue: s}, nil
}

// JSONValue is a value of JSONType.
type JSONValue struct{ basetypes.StringValue }

// NewJSONValue wraps a JSON string.
func NewJSONValue(s string) JSONValue { return JSONValue{StringValue: basetypes.NewStringValue(s)} }

// NewJSONNull is a null JSON value.
func NewJSONNull() JSONValue { return JSONValue{StringValue: basetypes.NewStringNull()} }

func (v JSONValue) Type(context.Context) attr.Type { return JSONType{} }

func (v JSONValue) Equal(o attr.Value) bool {
	other, ok := o.(JSONValue)
	return ok && v.StringValue.Equal(other.StringValue)
}

func (v JSONValue) StringSemanticEquals(_ context.Context, nv basetypes.StringValuable) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	n, ok := nv.(JSONValue)
	if !ok {
		diags.AddError("Semantic equality check error", fmt.Sprintf("unexpected value type %T", nv))
		return false, diags
	}
	return JSONEqual(v.ValueString(), n.ValueString()), diags
}

// JSONEqual reports whether a and b are the same JSON value. Invalid JSON is
// equal only to the identical string.
func JSONEqual(a, b string) bool {
	if a == b {
		return true
	}
	va, errA := decodeJSON(a)
	vb, errB := decodeJSON(b)
	if errA != nil || errB != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

// NormalizeJSON returns the compact form with sorted object keys (what
// jsonencode produces); invalid JSON is returned unchanged.
func NormalizeJSON(s string) string {
	v, err := decodeJSON(s)
	if err != nil {
		return s
	}
	out, err := json.Marshal(v)
	if err != nil {
		return s
	}
	return string(out)
}

// decodeJSON decodes exactly one JSON value.
func decodeJSON(s string) (any, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data after the JSON value")
	}
	return normalizeNumbers(v), nil
}

// normalizeNumbers turns json.Number into float64, so 10, 10.0 and 1e1 compare
// equal; a number out of the float64 range keeps its text.
func normalizeNumbers(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = normalizeNumbers(e)
		}
	case []any:
		for i, e := range x {
			x[i] = normalizeNumbers(e)
		}
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	}
	return v
}

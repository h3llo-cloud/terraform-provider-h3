package alb

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// oneOf: the value must be one of the allowed strings (exact case).
func oneOf(allowed ...string) validator.String { return oneOfValidator(allowed) }

type oneOfValidator []string

func (v oneOfValidator) Description(context.Context) string {
	return "value must be one of: " + strings.Join(v, ", ")
}
func (v oneOfValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v oneOfValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	s := req.ConfigValue.ValueString()
	for _, a := range v {
		if s == a {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", fmt.Sprintf("must be one of %s, got %q", strings.Join(v, ", "), s))
}

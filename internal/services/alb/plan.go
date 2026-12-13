package alb

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// keepStateWhenNoChange: the framework marks computed attributes unknown as soon as the
// configuration differs from the state, before attribute plan modifiers run. When the only
// difference was a condition_json spelling that conditionSuppress folded back to the state, the
// plan would still show an empty in-place update; this restores the state as the plan. Unknown
// values count as "no change" only where the configuration leaves the attribute unset (computed);
// an unknown configured value (e.g. the id of a replaced profile) is a real change.
func keepStateWhenNoChange(req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || resp.Plan.Raw.IsNull() {
		return
	}
	if sameExceptComputed(resp.Plan.Raw, req.State.Raw, req.Config.Raw) {
		resp.Plan.Raw = req.State.Raw.Copy()
	}
}

func sameExceptComputed(plan, state, config tftypes.Value) bool {
	if !plan.IsKnown() {
		return config.IsNull() && config.IsKnown()
	}
	if !state.IsKnown() || plan.IsNull() || state.IsNull() {
		return plan.Equal(state)
	}
	typ := plan.Type()
	switch {
	case typ.Is(tftypes.List{}), typ.Is(tftypes.Set{}), typ.Is(tftypes.Tuple{}):
		var p, s, c []tftypes.Value
		if plan.As(&p) != nil || state.As(&s) != nil || len(p) != len(s) {
			return false
		}
		if !config.IsNull() && config.IsKnown() {
			if config.As(&c) != nil {
				return false
			}
		}
		for i := range p {
			ci := tftypes.NewValue(p[i].Type(), nil)
			if i < len(c) {
				ci = c[i]
			} else if !config.IsKnown() {
				return false
			}
			if !sameExceptComputed(p[i], s[i], ci) {
				return false
			}
		}
		return true
	case typ.Is(tftypes.Object{}), typ.Is(tftypes.Map{}):
		var p, s, c map[string]tftypes.Value
		if plan.As(&p) != nil || state.As(&s) != nil || len(p) != len(s) {
			return false
		}
		if !config.IsKnown() {
			return false
		}
		if !config.IsNull() && config.As(&c) != nil {
			return false
		}
		for k, pv := range p {
			sv, ok := s[k]
			if !ok {
				return false
			}
			cv, ok := c[k]
			if !ok {
				cv = tftypes.NewValue(pv.Type(), nil)
			}
			if !sameExceptComputed(pv, sv, cv) {
				return false
			}
		}
		return true
	}
	return plan.Equal(state)
}

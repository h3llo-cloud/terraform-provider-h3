package alb

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestKeepCIDRs(t *testing.T) {
	if got := keepCIDRs([]string{"203.0.113.7", "10.1.2.3/8"}, []string{"203.0.113.7/32", "10.0.0.0/8"}); !reflect.DeepEqual(got, []string{"203.0.113.7", "10.1.2.3/8"}) {
		t.Errorf("equivalent list must be kept, got %v", got)
	}
	if got := keepCIDRs([]string{"203.0.113.7"}, []string{"203.0.113.8/32"}); got[0] != "203.0.113.8/32" {
		t.Errorf("drift must show, got %v", got)
	}
}

func TestKeepIDs(t *testing.T) {
	if got := keepIDs([]int64{942190, 942100}, []int64{942100, 942190}); got[0] != 942190 {
		t.Errorf("configured order must be kept, got %v", got)
	}
	if got := keepIDs([]int64{942190}, []int64{942100}); got[0] != 942100 {
		t.Errorf("drift must show, got %v", got)
	}
}

func TestUpdateRequestProtection(t *testing.T) {
	ctx := context.Background()
	var d diag.Diagnostics
	plain := ALBModel{Size: types.StringValue("S"), SourceRanges: types.ListNull(types.StringType)}
	b, _ := json.Marshal(plain.updateRequest(ctx, &ALBModel{}, &d))
	for _, k := range []string{`"waf"`, `"accessRules"`, `"rateLimits"`} {
		if strings.Contains(string(b), k) {
			t.Errorf("%s sent without protection in plan and state: %s", k, b)
		}
	}
	prior := ALBModel{WAF: []WAFModel{{Mode: types.StringValue("blocking")}}, RateLimits: []RateLimitModel{{Name: types.StringValue("x")}}}
	b, _ = json.Marshal(plain.updateRequest(ctx, &prior, &d))
	if !strings.Contains(string(b), `"waf":{"mode":"off"}`) || !strings.Contains(string(b), `"rateLimits":[]`) || strings.Contains(string(b), `"accessRules"`) {
		t.Errorf("removal must send waf off and [] for removed lists only: %s", b)
	}
	if d.HasError() {
		t.Fatal(d)
	}
}

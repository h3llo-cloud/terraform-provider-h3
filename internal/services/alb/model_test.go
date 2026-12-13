package alb

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func sl(vs ...string) types.List {
	var d diag.Diagnostics
	return strList(vs, &d)
}

func il(vs ...int64) types.List {
	var d diag.Diagnostics
	return int64List(vs, &d)
}

func protectedModel() ALBModel {
	return ALBModel{
		ProjectID: types.StringValue("p1"), Name: types.StringValue("web"), Size: types.StringValue("S"),
		EIPID: types.StringValue("eip-1"), WhiteIP: types.BoolNull(), SourceRanges: types.ListNull(types.StringType),
		Listeners: []ListenerModel{{Protocol: types.StringValue("http"), Port: types.Int64Value(80), DefaultPool: types.StringValue("app"),
			CertificateIDs: types.ListNull(types.StringType), Rules: []RuleModel{{PathPrefix: types.StringValue("/api"), Pool: types.StringValue("app")}}}},
		Pools: []PoolModel{{Name: types.StringValue("app"), Members: []MemberModel{{IP: types.StringValue("10.0.0.5"), Port: types.Int64Value(8080)}},
			HealthCheck: []HealthCheckModel{{Type: types.StringValue("http"), Path: types.StringValue("/healthz")}}}},
		WAF: []WAFModel{{Mode: types.StringValue("blocking"), Paranoia: types.Int64Value(1), InboundThreshold: types.Int64Value(5),
			FailClose: types.BoolValue(false), Exclusions: []ExclusionModel{{RuleIDs: il(942190, 942100), PathPrefix: types.StringValue("/api/search")}}}},
		AccessRules: []AccessRuleModel{{Name: types.StringValue("office"), Action: types.StringValue("allow"),
			SourceCIDRs: sl("203.0.113.7"), Countries: types.ListNull(types.StringType), PathPrefix: types.StringNull()}},
		RateLimits: []RateLimitModel{{Name: types.StringValue("login"), Requests: types.Int64Value(5), PeriodSeconds: types.Int64Value(10),
			By: types.StringValue("ip_path"), PathPrefix: types.StringValue("/login")}},
	}
}

func TestCreateRequestJSON(t *testing.T) {
	ctx := context.Background()
	var d diag.Diagnostics
	m := protectedModel()
	b, _ := json.Marshal(m.createRequest(ctx, &d))
	for _, want := range []string{`"waf":{"mode":"blocking","paranoia":1,"inboundThreshold":5,"exclusions":[{"ruleIds":[942190,942100],"pathPrefix":"/api/search"}]}`,
		`"accessRules":[{"name":"office","action":"allow","sourceCidrs":["203.0.113.7"]}]`,
		`"rateLimits":[{"name":"login","requests":5,"periodSeconds":10,"by":"ip_path","pathPrefix":"/login"}]`, `"eipId":"eip-1"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("create lacks %s:\n%s", want, b)
		}
	}
	m.WhiteIP = types.BoolValue(false)
	m.WAF, m.AccessRules, m.RateLimits = nil, nil, nil
	b, _ = json.Marshal(m.createRequest(ctx, &d))
	if !strings.Contains(string(b), `"whiteIp":false`) || strings.Contains(string(b), "eipId") || strings.Contains(string(b), "waf") {
		t.Errorf("internal plain ALB: %s", b)
	}
	if d.HasError() {
		t.Fatal(d)
	}
}

func TestApplyAPIRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := protectedModel()
	api := &apiLB{ID: "lb1", ProjectID: "p1", Name: "web", Size: "S", EipID: "eip-1", Status: "RUNNING", Endpoint: "198.51.100.7",
		Listeners: []apiListener{{Protocol: "http", Port: 80, DefaultPool: "app", Rules: []apiRule{{PathPrefix: "/api", Pool: "app"}}}},
		Pools: []apiPool{{Name: "app", Algorithm: "round_robin", Protocol: "http", Members: []apiMember{{IP: "10.0.0.5", Port: 8080, Weight: 100}},
			HealthCheck: &apiHealthCheck{Type: "http", Path: "/healthz", ExpectedStatus: "200-399", Interval: 5, Timeout: 2, Rise: 2, Fall: 3}}},
		WAF:         &apiWAF{Mode: "blocking", Paranoia: 1, InboundThreshold: 5, Exclusions: []apiExclusion{{RuleIDs: []int64{942100, 942190}, PathPrefix: "/api/search"}}},
		AccessRules: []apiAccessRule{{Name: "office", Action: "allow", SourceCIDRs: []string{"203.0.113.7/32"}}},
		RateLimits:  []apiRateLimit{{Name: "login", Requests: 5, PeriodSeconds: 10, By: "ip_path", PathPrefix: "/login"}},
	}
	if d := m.applyAPI(ctx, api); d.HasError() {
		t.Fatal(d)
	}
	var d diag.Diagnostics
	if got := int64s(ctx, m.WAF[0].Exclusions[0].RuleIDs, &d); got[0] != 942190 {
		t.Errorf("configured rule id order must be kept: %v", got)
	}
	if got := strs(ctx, m.AccessRules[0].SourceCIDRs, &d); got[0] != "203.0.113.7" {
		t.Errorf("configured CIDR spelling must be kept: %v", got)
	}
	if m.ID.ValueString() != "lb1" || m.Endpoint.ValueString() != "198.51.100.7" || len(m.RateLimits) != 1 || !m.WhiteIP.ValueBool() {
		t.Errorf("model: %+v", m)
	}
	// WAF switched off: h3lb drops it, the configured off block stays; import fills defaults
	m.WAF = []WAFModel{{Mode: types.StringValue("off")}}
	api.WAF, api.AccessRules, api.RateLimits, api.Internal, api.EipID, api.VpcIP = nil, nil, nil, true, "", "10.0.0.253"
	m.ReleaseEIP = types.BoolNull()
	if d := m.applyAPI(ctx, api); d.HasError() {
		t.Fatal(d)
	}
	if len(m.WAF) != 1 || m.AccessRules != nil || m.WhiteIP.ValueBool() || !m.EIPID.IsNull() || m.ReleaseEIP.ValueBool() {
		t.Errorf("after off: %+v", m)
	}
}

func TestOneOf(t *testing.T) {
	ctx := context.Background()
	v := oneOf("ip", "ip_path")
	if v.Description(ctx) == "" || v.MarkdownDescription(ctx) == "" {
		t.Error("description")
	}
	for val, bad := range map[string]bool{"ip": false, "cookie": true} {
		resp := &validator.StringResponse{}
		v.ValidateString(ctx, validator.StringRequest{Path: path.Root("by"), ConfigValue: types.StringValue(val)}, resp)
		if resp.Diagnostics.HasError() != bad {
			t.Errorf("%s: %v", val, resp.Diagnostics)
		}
	}
	resp := &validator.StringResponse{}
	v.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringNull()}, resp)
	if resp.Diagnostics.HasError() {
		t.Error("null must pass")
	}
}

func TestSchemaAndMetadata(t *testing.T) {
	ctx := context.Background()
	r := NewALBResource()
	mresp := &resource.MetadataResponse{}
	r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "h3"}, mresp)
	if mresp.TypeName != "h3_alb" {
		t.Errorf("type name %q", mresp.TypeName)
	}
	sresp := &resource.SchemaResponse{}
	r.Schema(ctx, resource.SchemaRequest{}, sresp)
	if sresp.Diagnostics.HasError() {
		t.Fatal(sresp.Diagnostics)
	}
	for _, b := range []string{"waf", "access_rule", "rate_limit", "listener", "pool"} {
		if _, ok := sresp.Schema.Blocks[b]; !ok {
			t.Errorf("schema lacks block %s", b)
		}
	}
	if d := sresp.Schema.ValidateImplementation(ctx); d.HasError() {
		t.Fatal(d)
	}
}

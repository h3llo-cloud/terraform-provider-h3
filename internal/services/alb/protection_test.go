package alb

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const condCfg = `{"and": [{"field": "country", "values": ["ru", " by"]}, {"not": {"field": "ip", "list": "office"}},
  {"field": "path", "values": ["/admin"]}, {"field": "asn", "values": ["AS13238"]}]}`

func w1Model() ProtectionModel {
	return ProtectionModel{
		WAF: []WAFModel{{Mode: types.StringValue("blocking"), Paranoia: types.Int64Value(1), InboundThreshold: types.Int64Value(5),
			FailClose: types.BoolValue(false), RulesetVersion: types.StringValue("4.25"),
			ManagedGroups: []ManagedGroupModel{{Group: types.StringValue("sqli"), Action: types.StringValue("count")}}}},
		CustomRules: []CustomRuleModel{
			{Name: types.StringValue("geo-admin"), Action: types.StringValue("block"), ConditionJSON: common.NewJSONValue(condCfg),
				Labels: types.ListNull(types.StringType)},
			{Name: types.StringValue("tag-bots"), Action: types.StringValue("count"),
				ConditionJSON: common.NewJSONValue(`{"field":"header","name":"User-Agent","op":"contains","values":["bot"],"ignoreCase":true}`),
				Labels:        sl("bot"), AddHeaders: []HeaderModel{{Name: types.StringValue("X-Bot"), Value: types.StringValue("1")}}},
			{Name: types.StringValue("teapot"), Action: types.StringValue("block"), ConditionJSON: common.NewJSONValue(`{"field":"method","values":["brew"]}`),
				Labels: types.ListNull(types.StringType), Response: []RuleResponseModel{{Status: types.Int64Value(418),
					ContentType: types.StringValue("application/json"), Body: types.StringValue(`{"error":"teapot"}`)}}},
		},
		RateLimits: []RateLimitModel{
			{Name: types.StringValue("api"), Requests: types.Int64Value(100), PeriodSeconds: types.Int64Value(60), By: types.StringValue("ip"),
				ConditionJSON: common.NewJSONValue(`{"field":"path","op":"prefix","values":["/api"]}`), Action: types.StringValue("block"),
				Status: types.Int64Value(403), BanSeconds: types.Int64Value(600),
				Keys: []RateKeyModel{{Type: types.StringValue("ip"), Name: types.StringNull()}, {Type: types.StringValue("header"), Name: types.StringValue("X-Api-Key")}}},
			{Name: types.StringValue("plain"), Requests: types.Int64Value(5), PeriodSeconds: types.Int64Value(1), By: types.StringValue("ip"),
				ConditionJSON: common.NewJSONNull(), Action: types.StringValue("block"), Status: types.Int64Value(429), BanSeconds: types.Int64Value(0)},
		},
		Lists: []ListModel{{Name: types.StringValue("office"), Type: types.StringValue("ip"), Values: sl("203.0.113.7", "10.1.2.3/8")},
			{Name: types.StringValue("nets"), Type: types.StringValue("asn"), Values: sl("AS13238")}},
	}
}

// serverNormalized is what h3lb answers for w1Model (normalize + validate).
func serverNormalized() apiProtection {
	return apiProtection{
		WAF: &apiWAF{Mode: "blocking", Paranoia: 1, InboundThreshold: 5, RulesetVersion: "4.25",
			ManagedGroups: []apiManagedGroup{{Group: "sqli", Action: "count"}}},
		CustomRules: []apiCustomRule{
			{Name: "geo-admin", Action: "block", Condition: apiCondition{And: []apiCondition{
				{Field: "country", Op: "in", Values: []string{"RU", "BY"}}, {Not: &apiCondition{Field: "ip", Op: "in", List: "office"}},
				{Field: "path", Op: "prefix", Values: []string{"/admin"}}, {Field: "asn", Op: "in", Values: []string{"13238"}}}},
				Response: &apiRuleResponse{Status: 403, ContentType: defaultContentType}},
			{Name: "tag-bots", Action: "count", Condition: apiCondition{Field: "header", Name: "User-Agent", Op: "contains", Values: []string{"bot"}, IgnoreCase: true},
				Labels: []string{"bot"}, AddHeaders: []apiHeader{{Name: "X-Bot", Value: "1"}}},
			{Name: "teapot", Action: "block", Condition: apiCondition{Field: "method", Op: "in", Values: []string{"BREW"}},
				Response: &apiRuleResponse{Status: 418, ContentType: "application/json", Body: `{"error":"teapot"}`}},
		},
		RateLimits: []apiRateLimit{
			{Name: "api", Requests: 100, PeriodSeconds: 60, By: "ip", Condition: &apiCondition{Field: "path", Op: "prefix", Values: []string{"/api"}},
				Action: "block", Status: 403, BanSeconds: 600, Keys: []apiRateKey{{Type: "ip"}, {Type: "header", Name: "X-Api-Key"}}},
			{Name: "plain", Requests: 5, PeriodSeconds: 1, By: "ip", Action: "block", Status: 429},
		},
		Lists: []apiList{{Name: "office", Type: "ip", Values: []string{"203.0.113.7/32", "10.0.0.0/8"}}, {Name: "nets", Type: "asn", Values: []string{"13238"}}},
	}
}

func TestProtectionExpandJSON(t *testing.T) {
	ctx := context.Background()
	var d diag.Diagnostics
	p := w1Model()
	b, _ := json.Marshal(p.expand(ctx, &d))
	if d.HasError() {
		t.Fatal(d)
	}
	s := string(b)
	for _, want := range []string{
		`"rulesetVersion":"4.25","managedGroups":[{"group":"sqli","action":"count"}]`,
		`"condition":{"and":[{"field":"country","values":["ru"," by"]},{"not":{"field":"ip","list":"office"}}`,
		`"addHeaders":[{"name":"X-Bot","value":"1"}],"labels":["bot"]`,
		`"response":{"status":418,"contentType":"application/json","body":"{\"error\":\"teapot\"}"}`,
		`"keys":[{"type":"ip"},{"type":"header","name":"X-Api-Key"}],"condition":{"field":"path","op":"prefix","values":["/api"]},"status":403,"banSeconds":600`,
		`{"name":"plain","requests":5,"periodSeconds":1,"by":"ip"}`,
		`"lists":[{"name":"office","type":"ip","values":["203.0.113.7","10.1.2.3/8"]}`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("expand lacks %s:\n%s", want, s)
		}
	}
	// defaults are left out for an h3lb without W1
	p.WAF[0].RulesetVersion = types.StringValue("default")
	p.WAF[0].ManagedGroups = nil
	b, _ = json.Marshal(p.expand(ctx, &d))
	if strings.Contains(string(b), "rulesetVersion") || strings.Contains(string(b), "managedGroups") || strings.Contains(string(b), `"action":"block","status":429`) {
		t.Errorf("defaults sent: %s", b)
	}
}

func TestProtectionFlattenKeepsConfiguredSpelling(t *testing.T) {
	ctx := context.Background()
	var d diag.Diagnostics
	prior := w1Model()
	var got ProtectionModel
	got.flatten(ctx, prior, serverNormalized(), &d)
	if d.HasError() {
		t.Fatal(d)
	}
	if got.CustomRules[0].ConditionJSON.ValueString() != condCfg {
		t.Errorf("equivalent condition must keep the configured JSON, got %s", got.CustomRules[0].ConditionJSON.ValueString())
	}
	if len(got.CustomRules[0].Response) != 0 {
		t.Errorf("implicit 403 response of a block rule must not appear: %+v", got.CustomRules[0].Response)
	}
	if r := got.CustomRules[2].Response; len(r) != 1 || r[0].Status.ValueInt64() != 418 || r[0].Body.ValueString() != `{"error":"teapot"}` {
		t.Errorf("explicit response: %+v", r)
	}
	if got.CustomRules[2].ConditionJSON.ValueString() != `{"field":"method","values":["brew"]}` {
		t.Errorf("method spelling: %s", got.CustomRules[2].ConditionJSON.ValueString())
	}
	if v := strs(ctx, got.Lists[0].Values, &d); v[0] != "203.0.113.7" || v[1] != "10.1.2.3/8" {
		t.Errorf("list values spelling: %v", v)
	}
	if v := strs(ctx, got.Lists[1].Values, &d); v[0] != "AS13238" {
		t.Errorf("asn spelling: %v", v)
	}
	rl := got.RateLimits[0]
	if rl.Status.ValueInt64() != 403 || rl.BanSeconds.ValueInt64() != 600 || len(rl.Keys) != 2 || !rl.Keys[0].Name.IsNull() ||
		rl.ConditionJSON.ValueString() != prior.RateLimits[0].ConditionJSON.ValueString() {
		t.Errorf("rate limit: %+v", rl)
	}
	if !got.RateLimits[1].ConditionJSON.IsNull() || got.RateLimits[1].Action.ValueString() != "block" {
		t.Errorf("plain rate limit: %+v", got.RateLimits[1])
	}
	w := got.WAF[0]
	if w.RulesetVersion.ValueString() != "4.25" || len(w.ManagedGroups) != 1 || w.ManagedGroups[0].Action.ValueString() != "count" {
		t.Errorf("waf: %+v", w)
	}

	// drift: the API condition is shown; an older h3lb (no action/status/ruleset) fills the defaults
	api := serverNormalized()
	api.CustomRules[0].Condition = apiCondition{Field: "ip", Op: "in", Values: []string{"198.51.100.0/24"}}
	api.RateLimits[1].Action, api.RateLimits[1].Status, api.RateLimits[1].By = "", 0, ""
	api.WAF.RulesetVersion = ""
	got.flatten(ctx, prior, api, &d)
	if s := got.CustomRules[0].ConditionJSON.ValueString(); s != `{"field":"ip","op":"in","values":["198.51.100.0/24"]}` {
		t.Errorf("drift must show the API condition, got %s", s)
	}
	if r := got.RateLimits[1]; r.Action.ValueString() != "block" || r.Status.ValueInt64() != 429 || r.By.ValueString() != "ip" {
		t.Errorf("older h3lb defaults: %+v", r)
	}
	if got.WAF[0].RulesetVersion.ValueString() != "default" {
		t.Errorf("ruleset default: %v", got.WAF[0].RulesetVersion)
	}
	// import: no prior — the stored condition, the default response stays implicit, the explicit one shows
	got.flatten(ctx, ProtectionModel{}, serverNormalized(), &d)
	if len(got.CustomRules[0].Response) != 0 || len(got.CustomRules[2].Response) != 1 || !strings.Contains(got.CustomRules[0].ConditionJSON.ValueString(), `"RU"`) {
		t.Errorf("import: %+v", got.CustomRules)
	}
}

func TestConditionCheck(t *testing.T) {
	lists := map[string]string{"office": "ip"}
	deep := `{"not":{"not":{"not":{"not":{"field":"ip","values":["1.2.3.4"]}}}}}`
	many := `{"or":[` + strings.TrimSuffix(strings.Repeat(`{"field":"path","values":["/a"]},`, 21), ",") + `]}`
	for s, want := range map[string]string{
		condCfg:                                   "",
		`{"field":"ip","list":"office"}`:          "",
		`{"field":"ip"`:                           "condition_json",
		`{"field":"ip","values":["1"]} {}`:        "trailing",
		`{"field":"ip","value":["1"]}`:            "unknown field",
		`{"and":[{"field":"ip"}],"field":"path"}`: "exactly one",
		`{}`:                              "exactly one",
		deep:                              "nest at most",
		many:                              "at most 20",
		`{"field":"user","values":["x"]}`: "unknown field \"user\"",
		`{"field":"path","op":"glob","values":["x"]}`:         "unknown op",
		`{"field":"ip","list":"vpn"}`:                         "no list named",
		`{"field":"country","list":"office"}`:                 "of type ip",
		`{"field":"ip","list":"office","values":["1.2.3.4"]}`: "exclusive",
	} {
		c, err := parseCondition(s)
		if err == nil {
			n := 0
			err = checkCondition(c, lists, 1, &n)
		}
		switch {
		case want == "" && err != nil:
			t.Errorf("%s: unexpected %v", s, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: want %q, got %v", s, want, err)
		}
	}
}

func TestProtectionValidate(t *testing.T) {
	ctx := context.Background()
	var d diag.Diagnostics
	p := w1Model()
	p.validate(ctx, "S", &d)
	if d.HasError() {
		t.Fatalf("valid model: %v", d)
	}
	p.CustomRules[0].Response = []RuleResponseModel{{}}
	p.CustomRules[0].Name = types.StringValue("tag-bots")
	p.CustomRules[1].AddHeaders = append(p.CustomRules[1].AddHeaders, make([]HeaderModel, 5)...)
	p.CustomRules[2].Response = append(p.CustomRules[2].Response, RuleResponseModel{})
	p.CustomRules[2].Action = types.StringValue("allow")
	p.CustomRules[1].ConditionJSON = common.NewJSONNull()
	p.RateLimits[0].Keys = append(p.RateLimits[0].Keys, RateKeyModel{Type: types.StringValue("cookie")},
		RateKeyModel{Type: types.StringValue("ip"), Name: types.StringValue("x")}, RateKeyModel{Type: types.StringValue("ip")},
		RateKeyModel{Type: types.StringValue("path")})
	p.RateLimits[0].Status = types.Int64Value(500)
	p.RateLimits[0].BanSeconds = types.Int64Value(-1)
	p.Lists = append(p.Lists, ListModel{Name: types.StringValue("office"), Type: types.StringValue("ip"), Values: types.ListNull(types.StringType)})
	p.WAF[0].ManagedGroups = append(p.WAF[0].ManagedGroups, p.WAF[0].ManagedGroups[0])
	p.WAF = append(p.WAF, p.WAF[0])
	p.validate(ctx, "dev", &d)
	text := ""
	for _, e := range d.Errors() {
		text += e.Summary() + "; "
	}
	for _, want := range []string{"Duplicate rule name", "Too many response blocks", "response is only for block", "Too many headers",
		"Missing condition", "Missing key name", "Unexpected key name", "Duplicate key", "Too many keys", "Invalid status", "Invalid ban",
		"Duplicate list", "Invalid list", "Duplicate managed group", "Too many waf blocks", "WAF needs size S or larger"} {
		if !strings.Contains(text, want) {
			t.Errorf("validation lacks %q: %s", want, text)
		}
	}
}

func TestALBRequestsW1(t *testing.T) {
	ctx := context.Background()
	var d diag.Diagnostics
	m := protectedModel()
	p := w1Model()
	m.CustomRules, m.Lists = p.CustomRules, p.Lists
	b, _ := json.Marshal(m.createRequest(ctx, &d))
	if !strings.Contains(string(b), `"customRules":[{"name":"geo-admin"`) || !strings.Contains(string(b), `"lists":[`) || strings.Contains(string(b), "wafProfileId") {
		t.Errorf("create: %s", b)
	}
	// attach a profile: inline fields of the prior state are cleared, the id is sent
	plan := ALBModel{Size: types.StringValue("S"), SourceRanges: types.ListNull(types.StringType), WAFProfileID: types.StringValue("pid")}
	b, _ = json.Marshal(plan.updateRequest(ctx, &m, &d))
	for _, want := range []string{`"wafProfileId":"pid"`, `"customRules":[]`, `"lists":[]`, `"waf":{"mode":"off"}`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("attach lacks %s: %s", want, b)
		}
	}
	// detach: "" is sent once, nothing when neither side has a profile
	b, _ = json.Marshal((&ALBModel{Size: types.StringValue("S")}).updateRequest(ctx, &plan, &d))
	if !strings.Contains(string(b), `"wafProfileId":""`) {
		t.Errorf("detach: %s", b)
	}
	b, _ = json.Marshal((&ALBModel{Size: types.StringValue("S")}).updateRequest(ctx, &ALBModel{}, &d))
	if strings.Contains(string(b), "wafProfileId") || strings.Contains(string(b), "customRules") || strings.Contains(string(b), "lists") {
		t.Errorf("plain update: %s", b)
	}
	// flatten of an ALB with a profile
	m2 := ALBModel{}
	if dd := m2.applyAPI(ctx, &apiLB{ID: "lb", Name: "web", Size: "S", Status: "RUNNING", WAFProfileID: "pid"}); dd.HasError() {
		t.Fatal(dd)
	}
	if m2.WAFProfileID.ValueString() != "pid" || m2.WAF != nil || m2.CustomRules != nil {
		t.Errorf("profile ALB: %+v", m2)
	}
	if d.HasError() {
		t.Fatal(d)
	}
}

func TestWAFProfileModel(t *testing.T) {
	ctx := context.Background()
	var d diag.Diagnostics
	p := w1Model()
	m := WAFProfileModel{ProjectID: types.StringValue("p1"), Name: types.StringValue("prod"), Description: types.StringValue("основной"),
		WAF: p.WAF, CustomRules: p.CustomRules, RateLimits: p.RateLimits, Lists: p.Lists}
	b, _ := json.Marshal(m.request(ctx, true, &d))
	if !strings.HasPrefix(string(b), `{"projectId":"p1","name":"prod","description":"основной","waf":{`) || !strings.Contains(string(b), `"customRules"`) {
		t.Errorf("create: %s", b)
	}
	b, _ = json.Marshal(m.request(ctx, false, &d))
	if strings.Contains(string(b), "projectId") {
		t.Errorf("PUT must not send projectId: %s", b)
	}
	// 202 answer of PUT and a plain profile decode into profileUpdateAnswer
	var ans profileUpdateAnswer
	raw := `{"profile":{"id":"x","projectId":"p1","name":"prod","usedBy":["lb1"]},"error":"re-apply failed for lb1"}`
	if err := json.Unmarshal([]byte(raw), &ans); err != nil || ans.Profile == nil || ans.Profile.UsedBy[0] != "lb1" || ans.Error == "" {
		t.Fatalf("202 answer: %+v %v", ans, err)
	}
	ans = profileUpdateAnswer{}
	if err := json.Unmarshal([]byte(`{"id":"x","name":"prod","customRules":[{"name":"a","action":"count","condition":{"field":"ip","op":"in","values":["1.2.3.4/32"]}}]}`), &ans); err != nil || ans.Profile != nil || ans.ID != "x" || len(ans.CustomRules) != 1 {
		t.Fatalf("200 answer: %+v %v", ans, err)
	}
	api := serverNormalized()
	if dd := m.applyAPI(ctx, &apiProfile{ID: "x", ProjectID: "p1", Name: "prod", Description: "основной", apiProtection: api}); dd.HasError() {
		t.Fatal(dd)
	}
	if m.ID.ValueString() != "x" || m.UsedBy.IsNull() || len(m.UsedBy.Elements()) != 0 || m.CustomRules[0].ConditionJSON.ValueString() != condCfg {
		t.Errorf("profile model: %+v", m)
	}
	if d.HasError() {
		t.Fatal(d)
	}
}

func TestWAFProfileAndCatalogSchemas(t *testing.T) {
	ctx := context.Background()
	r := NewWAFProfileResource()
	mresp := &resource.MetadataResponse{}
	r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "h3"}, mresp)
	sresp := &resource.SchemaResponse{}
	r.Schema(ctx, resource.SchemaRequest{}, sresp)
	if mresp.TypeName != "h3_waf_profile" || sresp.Diagnostics.HasError() {
		t.Fatal(mresp.TypeName, sresp.Diagnostics)
	}
	if d := sresp.Schema.ValidateImplementation(ctx); d.HasError() {
		t.Fatal(d)
	}
	for _, b := range []string{"waf", "access_rule", "custom_rule", "rate_limit", "list"} {
		if _, ok := sresp.Schema.Blocks[b]; !ok {
			t.Errorf("profile schema lacks %s", b)
		}
	}
	ds := NewWAFCatalogDataSource()
	dm := &datasource.MetadataResponse{}
	ds.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "h3"}, dm)
	dsr := &datasource.SchemaResponse{}
	ds.Schema(ctx, datasource.SchemaRequest{}, dsr)
	if dm.TypeName != "h3_waf_catalog" || dsr.Diagnostics.HasError() {
		t.Fatal(dm.TypeName, dsr.Diagnostics)
	}
	var c apiCatalog
	_ = json.Unmarshal([]byte(`{"versions":[{"version":"4.25","default":true},{"version":"4.26"}],"groups":[{"id":"sqli","title":"SQL","ruleRange":"942000-942999"}],"actions":["block","count","off"]}`), &c)
	var cm WAFCatalogModel
	cm.fromAPI(&c)
	if cm.DefaultVersion.ValueString() != "4.25" || len(cm.Versions) != 2 || cm.Groups[0].RuleRange.ValueString() != "942000-942999" || len(cm.Actions.Elements()) != 3 {
		t.Errorf("catalog: %+v", cm)
	}
}

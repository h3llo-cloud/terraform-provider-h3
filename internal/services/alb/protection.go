package alb

// L7 protection shared by h3_alb and h3_waf_profile: WAF (OWASP CRS, managed groups, ruleset
// version), access rules, JSON-DSL custom rules, named lists and rate limits (h3lb
// internal/advanced/{waf,wafrules,wafratelimit,wafmanaged}.go, wave W1).

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// GeoAttribution is the DB-IP licence notice for country and AS number matching (CC BY 4.0).
const GeoAttribution = "IP Geolocation by DB-IP (https://db-ip.com), CC BY 4.0"

const (
	rulesetDefault     = "default"
	defaultContentType = "text/plain; charset=utf-8"
	defaultBlockStatus = 403
	defaultRateStatus  = 429
	actionBlock        = "block"
)

// ---- API ----

type apiManagedGroup struct {
	Group  string `json:"group"`
	Action string `json:"action"`
}

// apiCondition is a node of the condition tree: exactly one of And, Or, Not or a field match.
type apiCondition struct {
	And        []apiCondition `json:"and,omitempty"`
	Or         []apiCondition `json:"or,omitempty"`
	Not        *apiCondition  `json:"not,omitempty"`
	Field      string         `json:"field,omitempty"`
	Name       string         `json:"name,omitempty"`
	Op         string         `json:"op,omitempty"`
	Values     []string       `json:"values,omitempty"`
	List       string         `json:"list,omitempty"`
	IgnoreCase bool           `json:"ignoreCase,omitempty"`
}

type apiRuleResponse struct {
	Status      int64  `json:"status,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	Body        string `json:"body,omitempty"`
}

type apiHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type apiCustomRule struct {
	Name       string           `json:"name"`
	Action     string           `json:"action"`
	Condition  apiCondition     `json:"condition"`
	Response   *apiRuleResponse `json:"response,omitempty"`
	AddHeaders []apiHeader      `json:"addHeaders,omitempty"`
	Labels     []string         `json:"labels,omitempty"`
}

type apiList struct {
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	Values []string `json:"values"`
}

type apiRateKey struct {
	Type string `json:"type"`
	Name string `json:"name,omitempty"`
}

// apiProtection is the protection part of an ALB or a WAF profile. Empty fields are left out,
// so an h3lb without W1 (strict JSON decoding) keeps accepting the older fields.
type apiProtection struct {
	WAF         *apiWAF         `json:"waf,omitempty"`
	AccessRules []apiAccessRule `json:"accessRules,omitempty"`
	CustomRules []apiCustomRule `json:"customRules,omitempty"`
	RateLimits  []apiRateLimit  `json:"rateLimits,omitempty"`
	Lists       []apiList       `json:"lists,omitempty"`
}

// ---- Terraform model ----

type ManagedGroupModel struct {
	Group  types.String `tfsdk:"group"`
	Action types.String `tfsdk:"action"`
}

type RuleResponseModel struct {
	Status      types.Int64  `tfsdk:"status"`
	ContentType types.String `tfsdk:"content_type"`
	Body        types.String `tfsdk:"body"`
}

type HeaderModel struct {
	Name  types.String `tfsdk:"name"`
	Value types.String `tfsdk:"value"`
}

type CustomRuleModel struct {
	Name          types.String        `tfsdk:"name"`
	Action        types.String        `tfsdk:"action"`
	ConditionJSON common.JSONValue    `tfsdk:"condition_json"`
	Labels        types.List          `tfsdk:"labels"`
	Response      []RuleResponseModel `tfsdk:"response"`
	AddHeaders    []HeaderModel       `tfsdk:"add_header"`
}

type ListModel struct {
	Name   types.String `tfsdk:"name"`
	Type   types.String `tfsdk:"type"`
	Values types.List   `tfsdk:"values"`
}

type RateKeyModel struct {
	Type types.String `tfsdk:"type"`
	Name types.String `tfsdk:"name"`
}

// ProtectionModel groups the protection blocks of h3_alb and h3_waf_profile.
type ProtectionModel struct {
	WAF         []WAFModel
	AccessRules []AccessRuleModel
	CustomRules []CustomRuleModel
	RateLimits  []RateLimitModel
	Lists       []ListModel
}

func (p *ProtectionModel) empty() bool {
	return len(p.WAF) == 0 && len(p.AccessRules) == 0 && len(p.CustomRules) == 0 && len(p.RateLimits) == 0 && len(p.Lists) == 0
}

// ---- conditions ----

// parseCondition decodes condition_json strictly (unknown keys are errors, as in h3lb).
func parseCondition(s string) (*apiCondition, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	var c apiCondition
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("condition_json: %v", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("condition_json: trailing data after the JSON object")
	}
	return &c, nil
}

func marshalCondition(c *apiCondition) string {
	b, _ := json.Marshal(c)
	return string(b)
}

var asnRe = regexp.MustCompile(`^(?i:AS)?([0-9]{1,10})$`)

// normValue is how h3lb stores a value of a field (or list type).
func normValue(field, v string) string {
	switch field {
	case "country", "method":
		return strings.ToUpper(strings.TrimSpace(v))
	case "host":
		return strings.ToLower(v)
	case "asn":
		if m := asnRe.FindStringSubmatch(strings.TrimSpace(v)); m != nil {
			return m[1]
		}
	case "ja4":
		return strings.ToLower(strings.TrimSpace(v))
	case "ip":
		return canonCIDR(v)
	}
	return v
}

// normalize mirrors h3lb Condition.normalize (default op per field, value spelling).
func (c *apiCondition) normalize() {
	for i := range c.And {
		c.And[i].normalize()
	}
	for i := range c.Or {
		c.Or[i].normalize()
	}
	if c.Not != nil {
		c.Not.normalize()
	}
	if c.Field == "" {
		return
	}
	if c.Op == "" {
		switch c.Field {
		case "ip", "country", "asn", "method", "ja4", "label":
			c.Op = "in"
		case "path":
			c.Op = "prefix"
		default:
			c.Op = "exact"
		}
	}
	for i, v := range c.Values {
		c.Values[i] = normValue(c.Field, v)
	}
}

// keepCondition returns the configured JSON when it means what the API stores, otherwise the
// API condition as compact JSON (drift).
func keepCondition(prior common.JSONValue, api *apiCondition) common.JSONValue {
	if api == nil {
		return common.NewJSONNull()
	}
	apiJSON := marshalCondition(api)
	if !prior.IsNull() && !prior.IsUnknown() {
		if c, err := parseCondition(prior.ValueString()); err == nil {
			c.normalize()
			if marshalCondition(c) == apiJSON {
				return prior
			}
		}
	}
	return common.NewJSONValue(apiJSON)
}

func expandCondition(v common.JSONValue, d *diag.Diagnostics) *apiCondition {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	c, err := parseCondition(v.ValueString())
	if err != nil {
		d.AddError("Invalid condition_json", err.Error())
		return nil
	}
	return c
}

var (
	condFields = map[string]bool{"ip": true, "country": true, "asn": true, "method": true, "host": true, "path": true,
		"query": true, "queryParam": true, "header": true, "cookie": true, "body": true, "ja4": true, "label": true}
	condOps = map[string]bool{"in": true, "exact": true, "prefix": true, "suffix": true, "contains": true, "regex": true, "present": true}
)

const (
	maxCondDepth  = 4
	maxCondLeaves = 20
)

// checkCondition is the offline part of the h3lb check: shape, depth, number of leaves,
// fields and ops, list references. Values are checked by the platform.
func checkCondition(c *apiCondition, lists map[string]string, depth int, leaves *int) error {
	if depth > maxCondDepth {
		return fmt.Errorf("conditions nest at most %d levels", maxCondDepth)
	}
	kinds := 0
	for _, set := range []bool{len(c.And) > 0, len(c.Or) > 0, c.Not != nil, c.Field != ""} {
		if set {
			kinds++
		}
	}
	if kinds != 1 {
		return fmt.Errorf("every condition is exactly one of and, or, not or a field match")
	}
	for _, sub := range [][]apiCondition{c.And, c.Or} {
		for i := range sub {
			if err := checkCondition(&sub[i], lists, depth+1, leaves); err != nil {
				return err
			}
		}
	}
	if c.Not != nil {
		return checkCondition(c.Not, lists, depth+1, leaves)
	}
	if c.Field == "" {
		return nil
	}
	*leaves++
	if *leaves > maxCondLeaves {
		return fmt.Errorf("at most %d conditions", maxCondLeaves)
	}
	if !condFields[c.Field] {
		return fmt.Errorf("unknown field %q (ip, country, asn, method, host, path, query, queryParam, header, cookie, body, ja4, label)", c.Field)
	}
	if c.Op != "" && !condOps[c.Op] {
		return fmt.Errorf("unknown op %q", c.Op)
	}
	if c.List != "" {
		if len(c.Values) > 0 {
			return fmt.Errorf("values and list are exclusive")
		}
		if lists != nil {
			t, ok := lists[c.List]
			if !ok {
				return fmt.Errorf("no list named %q", c.List)
			}
			if t != "" && t != c.Field {
				return fmt.Errorf("list %q is of type %s, the field is %s", c.List, t, c.Field)
			}
		}
	}
	return nil
}

// ---- helpers ----

// keepNorm returns the prior (configured) values when each one is stored by the API as the
// corresponding API value, so a spelling the platform rewrites does not show a diff.
func keepNorm(prior, api []string, norm func(string) string) []string {
	if len(prior) != len(api) {
		return api
	}
	for i := range api {
		if norm(prior[i]) != api[i] {
			return api
		}
	}
	return prior
}

// ---- expand (model -> API) ----

func expandManagedGroups(gs []ManagedGroupModel) []apiManagedGroup {
	var out []apiManagedGroup
	for _, g := range gs {
		out = append(out, apiManagedGroup{Group: str(g.Group), Action: str(g.Action)})
	}
	return out
}

func expandCustomRules(ctx context.Context, rs []CustomRuleModel, d *diag.Diagnostics) []apiCustomRule {
	out := make([]apiCustomRule, 0, len(rs))
	for _, r := range rs {
		ar := apiCustomRule{Name: str(r.Name), Action: str(r.Action), Labels: strs(ctx, r.Labels, d)}
		if c := expandCondition(r.ConditionJSON, d); c != nil {
			ar.Condition = *c
		}
		if len(r.Response) > 0 {
			x := r.Response[0]
			ar.Response = &apiRuleResponse{Status: i64(x.Status), ContentType: str(x.ContentType), Body: str(x.Body)}
		}
		for _, h := range r.AddHeaders {
			ar.AddHeaders = append(ar.AddHeaders, apiHeader{Name: str(h.Name), Value: str(h.Value)})
		}
		out = append(out, ar)
	}
	return out
}

func expandLists(ctx context.Context, ls []ListModel, d *diag.Diagnostics) []apiList {
	out := make([]apiList, 0, len(ls))
	for _, l := range ls {
		out = append(out, apiList{Name: str(l.Name), Type: str(l.Type), Values: strs(ctx, l.Values, d)})
	}
	return out
}

func (p *ProtectionModel) expand(ctx context.Context, d *diag.Diagnostics) apiProtection {
	var out apiProtection
	out.WAF = expandWAF(ctx, p.WAF, d)
	if len(p.AccessRules) > 0 {
		out.AccessRules = expandAccessRules(ctx, p.AccessRules, d)
	}
	if len(p.CustomRules) > 0 {
		out.CustomRules = expandCustomRules(ctx, p.CustomRules, d)
	}
	if len(p.RateLimits) > 0 {
		out.RateLimits = expandRateLimits(p.RateLimits, d)
	}
	if len(p.Lists) > 0 {
		out.Lists = expandLists(ctx, p.Lists, d)
	}
	return out
}

// ---- flatten (API -> model) ----

func flattenWAF(ctx context.Context, prior []WAFModel, w *apiWAF, d *diag.Diagnostics) []WAFModel {
	if w == nil {
		if len(prior) > 0 && str(prior[0].Mode) == "off" {
			return prior // h3lb drops a WAF that is off: keep the configured block
		}
		return nil
	}
	rv := w.RulesetVersion
	if rv == "" {
		rv = rulesetDefault
	}
	m := WAFModel{Mode: types.StringValue(w.Mode), Paranoia: types.Int64Value(w.Paranoia),
		InboundThreshold: types.Int64Value(w.InboundThreshold), FailClose: types.BoolValue(w.FailClose),
		RulesetVersion: types.StringValue(rv)}
	var priorEx []ExclusionModel
	if len(prior) > 0 {
		priorEx = prior[0].Exclusions
	}
	for i, e := range w.Exclusions {
		ids := e.RuleIDs
		if i < len(priorEx) {
			ids = keepIDs(int64s(ctx, priorEx[i].RuleIDs, d), ids)
		}
		m.Exclusions = append(m.Exclusions, ExclusionModel{RuleIDs: int64List(ids, d), PathPrefix: optStr(e.PathPrefix)})
	}
	for _, g := range w.ManagedGroups {
		m.ManagedGroups = append(m.ManagedGroups, ManagedGroupModel{Group: types.StringValue(g.Group), Action: types.StringValue(g.Action)})
	}
	return []WAFModel{m}
}

func flattenCustomRules(ctx context.Context, prior []CustomRuleModel, rs []apiCustomRule, d *diag.Diagnostics) []CustomRuleModel {
	var out []CustomRuleModel
	for i, r := range rs {
		var pr CustomRuleModel
		if i < len(prior) {
			pr = prior[i]
		}
		c := r.Condition
		m := CustomRuleModel{Name: types.StringValue(r.Name), Action: types.StringValue(r.Action),
			ConditionJSON: keepCondition(pr.ConditionJSON, &c), Labels: strList(r.Labels, d)}
		if x := r.Response; x != nil {
			implicit := len(pr.Response) == 0 && r.Action == actionBlock && x.Status == defaultBlockStatus &&
				x.ContentType == defaultContentType && x.Body == ""
			if !implicit {
				m.Response = []RuleResponseModel{{Status: types.Int64Value(x.Status), ContentType: types.StringValue(x.ContentType), Body: optStr(x.Body)}}
			}
		}
		for _, h := range r.AddHeaders {
			m.AddHeaders = append(m.AddHeaders, HeaderModel{Name: types.StringValue(h.Name), Value: types.StringValue(h.Value)})
		}
		out = append(out, m)
	}
	return out
}

func flattenLists(ctx context.Context, prior []ListModel, ls []apiList, d *diag.Diagnostics) []ListModel {
	var out []ListModel
	for i, l := range ls {
		vals := l.Values
		if i < len(prior) {
			typ := l.Type
			vals = keepNorm(strs(ctx, prior[i].Values, d), l.Values, func(v string) string { return normValue(typ, v) })
		}
		out = append(out, ListModel{Name: types.StringValue(l.Name), Type: types.StringValue(l.Type), Values: strList(vals, d)})
	}
	return out
}

func flattenRateLimits(prior []RateLimitModel, rs []apiRateLimit) []RateLimitModel {
	var out []RateLimitModel
	for i, r := range rs {
		var pr RateLimitModel
		if i < len(prior) {
			pr = prior[i]
		}
		action, status := r.Action, r.Status
		if action == "" {
			action = actionBlock
		}
		if status == 0 {
			status = defaultRateStatus
		}
		m := RateLimitModel{
			Name: types.StringValue(r.Name), Requests: types.Int64Value(r.Requests), PeriodSeconds: types.Int64Value(r.PeriodSeconds),
			By: types.StringValue(r.By), PathPrefix: optStr(r.PathPrefix), ConditionJSON: keepCondition(pr.ConditionJSON, r.Condition),
			Action: types.StringValue(action), Status: types.Int64Value(status), BanSeconds: types.Int64Value(r.BanSeconds),
		}
		if m.By.ValueString() == "" {
			m.By = types.StringValue("ip")
		}
		for _, k := range r.Keys {
			m.Keys = append(m.Keys, RateKeyModel{Type: types.StringValue(k.Type), Name: optStr(k.Name)})
		}
		out = append(out, m)
	}
	return out
}

// flatten fills the protection from the API answer; prior is what the values came from.
func (p *ProtectionModel) flatten(ctx context.Context, prior ProtectionModel, api apiProtection, d *diag.Diagnostics) {
	p.WAF = flattenWAF(ctx, prior.WAF, api.WAF, d)
	p.AccessRules = nil
	for i, r := range api.AccessRules {
		var priorCIDRs []string
		if i < len(prior.AccessRules) {
			priorCIDRs = strs(ctx, prior.AccessRules[i].SourceCIDRs, d)
		}
		p.AccessRules = append(p.AccessRules, AccessRuleModel{
			Name: types.StringValue(r.Name), Action: types.StringValue(r.Action),
			SourceCIDRs: strList(keepCIDRs(priorCIDRs, r.SourceCIDRs), d), Countries: strList(r.Countries, d),
			PathPrefix: optStr(r.PathPrefix),
		})
	}
	p.CustomRules = flattenCustomRules(ctx, prior.CustomRules, api.CustomRules, d)
	p.RateLimits = flattenRateLimits(prior.RateLimits, api.RateLimits)
	p.Lists = flattenLists(ctx, prior.Lists, api.Lists, d)
}

// ---- offline validation ----

var (
	countryRe = regexp.MustCompile(`^[A-Z]{2}$`)
	keyNamed  = map[string]bool{"header": true, "cookie": true, "queryParam": true}
)

// validate mirrors the h3lb checks that are known at plan time. size is the ALB size ("" for a
// profile, the platform checks the ALBs using it).
func (p *ProtectionModel) validate(ctx context.Context, size string, d *diag.Diagnostics) {
	if len(p.WAF) > 1 {
		d.AddAttributeError(path.Root("waf"), "Too many waf blocks", "at most one waf block")
	}
	for _, w := range p.WAF {
		if v := w.Paranoia; !v.IsNull() && !v.IsUnknown() && (v.ValueInt64() < 1 || v.ValueInt64() > 2) {
			d.AddAttributeError(path.Root("waf").AtListIndex(0).AtName("paranoia"), "Invalid paranoia", "must be 1 or 2")
		}
		if t := w.InboundThreshold; !t.IsNull() && !t.IsUnknown() && (t.ValueInt64() < 3 || t.ValueInt64() > 100) {
			d.AddAttributeError(path.Root("waf").AtListIndex(0).AtName("inbound_threshold"), "Invalid threshold", "must be 3-100")
		}
		if str(w.Mode) != "off" && size == "dev" {
			d.AddAttributeError(path.Root("waf"), "WAF needs size S or larger", "size dev has no WAF; set size = \"S\" or larger")
		}
		for j, e := range w.Exclusions {
			for _, id := range int64s(ctx, e.RuleIDs, d) {
				if id < 900000 || id > 999999 {
					d.AddAttributeError(path.Root("waf").AtListIndex(0).AtName("exclusion").AtListIndex(j).AtName("rule_ids"),
						"Not an OWASP CRS rule", fmt.Sprintf("rule id %d is outside 900000-999999", id))
				}
			}
		}
		seen := map[string]bool{}
		for j, g := range w.ManagedGroups {
			if n := str(g.Group); n != "" && seen[n] {
				d.AddAttributeError(path.Root("waf").AtListIndex(0).AtName("managed_group").AtListIndex(j), "Duplicate managed group",
					fmt.Sprintf("group %q is given twice", n))
			} else {
				seen[n] = true
			}
		}
	}
	if len(p.AccessRules) > 50 {
		d.AddAttributeError(path.Root("access_rule"), "Too many access rules", "at most 50")
	}
	names := map[string]bool{}
	for i, a := range p.AccessRules {
		at := path.Root("access_rule").AtListIndex(i)
		if a.SourceCIDRs.IsNull() && a.Countries.IsNull() && a.PathPrefix.IsNull() {
			d.AddAttributeError(at, "Empty access rule", "set source_cidrs, countries and/or path_prefix")
		}
		for _, c := range strs(ctx, a.Countries, d) {
			if !countryRe.MatchString(c) {
				d.AddAttributeError(at.AtName("countries"), "Invalid country", fmt.Sprintf("%q is not an upper-case ISO 3166-1 alpha-2 code", c))
			}
		}
		if n := common.KnownString(a.Name); n != "" {
			names[n] = true
		}
	}
	if len(p.Lists) > 20 {
		d.AddAttributeError(path.Root("list"), "Too many lists", "at most 20")
	}
	lists := map[string]string{}
	listsKnown := true
	for i, l := range p.Lists {
		n := common.KnownString(l.Name)
		if l.Name.IsUnknown() || l.Type.IsUnknown() {
			listsKnown = false
		}
		if n != "" && lists[n] != "" {
			d.AddAttributeError(path.Root("list").AtListIndex(i).AtName("name"), "Duplicate list", fmt.Sprintf("list %q is defined twice", n))
		}
		lists[n] = common.KnownString(l.Type)
		if vs := strs(ctx, l.Values, d); !l.Values.IsUnknown() && (len(vs) == 0 || len(vs) > 10000) {
			d.AddAttributeError(path.Root("list").AtListIndex(i).AtName("values"), "Invalid list", "1 to 10000 values")
		}
	}
	if !listsKnown {
		lists = nil // references are checked by the platform
	}
	if len(p.CustomRules) > 100 {
		d.AddAttributeError(path.Root("custom_rule"), "Too many custom rules", "at most 100")
	}
	for i, r := range p.CustomRules {
		at := path.Root("custom_rule").AtListIndex(i)
		if n := common.KnownString(r.Name); n != "" {
			if names[n] {
				d.AddAttributeError(at.AtName("name"), "Duplicate rule name", fmt.Sprintf("%q is used by another custom_rule or access_rule", n))
			}
			names[n] = true
		}
		action := common.KnownString(r.Action)
		if len(r.Response) > 1 {
			d.AddAttributeError(at.AtName("response"), "Too many response blocks", "at most one response block")
		}
		if len(r.Response) > 0 && action != "" && action != actionBlock {
			d.AddAttributeError(at.AtName("response"), "response is only for block", "a custom response is sent by action = \"block\" only")
		}
		if len(r.AddHeaders) > 0 && action == actionBlock {
			d.AddAttributeError(at.AtName("add_header"), "add_header is for allow and count", "a blocked request goes nowhere")
		}
		if len(r.AddHeaders) > 5 {
			d.AddAttributeError(at.AtName("add_header"), "Too many headers", "at most 5")
		}
		if ls := strs(ctx, r.Labels, d); len(ls) > 5 {
			d.AddAttributeError(at.AtName("labels"), "Too many labels", "at most 5")
		}
		checkConditionAttr(r.ConditionJSON, lists, at.AtName("condition_json"), true, d)
	}
	if len(p.RateLimits) > 8 {
		d.AddAttributeError(path.Root("rate_limit"), "Too many rate limits", "at most 8")
	}
	for i, l := range p.RateLimits {
		at := path.Root("rate_limit").AtListIndex(i)
		if v := l.Requests; !v.IsNull() && !v.IsUnknown() && (v.ValueInt64() < 1 || v.ValueInt64() > 1000000) {
			d.AddAttributeError(at.AtName("requests"), "Invalid requests", "must be 1-1000000")
		}
		if v := l.PeriodSeconds; !v.IsNull() && !v.IsUnknown() && (v.ValueInt64() < 1 || v.ValueInt64() > 3600) {
			d.AddAttributeError(at.AtName("period_seconds"), "Invalid period", "must be 1-3600")
		}
		if v := l.BanSeconds; !v.IsNull() && !v.IsUnknown() && (v.ValueInt64() < 0 || v.ValueInt64() > 86400) {
			d.AddAttributeError(at.AtName("ban_seconds"), "Invalid ban", "must be 0-86400")
		}
		if v := l.Status; !v.IsNull() && !v.IsUnknown() && v.ValueInt64() != 429 && v.ValueInt64() != 403 {
			d.AddAttributeError(at.AtName("status"), "Invalid status", "must be 429 or 403")
		}
		if len(l.Keys) > 5 {
			d.AddAttributeError(at.AtName("key"), "Too many keys", "at most 5")
		}
		seen := map[string]bool{}
		for j, k := range l.Keys {
			t, n := common.KnownString(k.Type), common.KnownString(k.Name)
			if t == "" {
				continue
			}
			if keyNamed[t] && n == "" && !k.Name.IsUnknown() {
				d.AddAttributeError(at.AtName("key").AtListIndex(j).AtName("name"), "Missing key name", fmt.Sprintf("key %s needs a name", t))
			}
			if !keyNamed[t] && n != "" {
				d.AddAttributeError(at.AtName("key").AtListIndex(j).AtName("name"), "Unexpected key name", fmt.Sprintf("key %s takes no name", t))
			}
			if seen[t+"/"+n] {
				d.AddAttributeError(at.AtName("key").AtListIndex(j), "Duplicate key", fmt.Sprintf("key %s given twice", t))
			}
			seen[t+"/"+n] = true
		}
		checkConditionAttr(l.ConditionJSON, lists, at.AtName("condition_json"), false, d)
	}
}

func checkConditionAttr(v common.JSONValue, lists map[string]string, at path.Path, required bool, d *diag.Diagnostics) {
	if v.IsUnknown() {
		return
	}
	if v.IsNull() {
		if required {
			d.AddAttributeError(at, "Missing condition", "condition_json is required")
		}
		return
	}
	c, err := parseCondition(v.ValueString())
	if err == nil {
		leaves := 0
		err = checkCondition(c, lists, 1, &leaves)
	}
	if err != nil {
		d.AddAttributeError(at, "Invalid condition", err.Error())
	}
}

// conditionEquivalent: two condition_json values mean the same condition for h3lb (JSON key
// order, whitespace and the spelling the platform normalizes do not matter).
func conditionEquivalent(a, b string) bool {
	if a == b {
		return true
	}
	ca, errA := parseCondition(a)
	cb, errB := parseCondition(b)
	if errA != nil || errB != nil {
		return false
	}
	ca.normalize()
	cb.normalize()
	return marshalCondition(ca) == marshalCondition(cb)
}

// conditionSuppress keeps the state value of condition_json in the plan when the configuration
// means the same condition (the DiffSuppressFunc of SDKv2).
type conditionSuppress struct{}

func (conditionSuppress) Description(context.Context) string {
	return "no diff when the condition JSON means the same condition"
}

func (m conditionSuppress) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (conditionSuppress) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() || req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if conditionEquivalent(req.StateValue.ValueString(), req.ConfigValue.ValueString()) {
		resp.PlanValue = req.StateValue
	}
}

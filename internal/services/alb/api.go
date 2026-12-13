// Package alb implements h3_alb: LB Advanced (L7, HAProxy) of h3lb
// (/api/loadbalancers/v1/advanced, camelCase) with listeners, pools and the L7
// protection of the ALB (WAF on OWASP CRS, access rules, rate limits).
package alb

import (
	"context"
	"net/netip"
	"sort"

	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const apiBase = "/api/loadbalancers/v1/advanced"

// ---- API (h3lb internal/advanced/model.go) ----

type apiRule struct {
	Host       string `json:"host,omitempty"`
	PathPrefix string `json:"pathPrefix,omitempty"`
	Pool       string `json:"pool"`
}

type apiListener struct {
	Protocol        string    `json:"protocol"`
	Port            int64     `json:"port"`
	DefaultPool     string    `json:"defaultPool,omitempty"`
	CertificateIDs  []string  `json:"certificateIds,omitempty"`
	RedirectToHTTPS bool      `json:"redirectToHttps,omitempty"`
	Rules           []apiRule `json:"rules,omitempty"`
	ClientTimeout   int64     `json:"clientTimeout,omitempty"`
}

type apiMember struct {
	IP     string `json:"ip"`
	Port   int64  `json:"port"`
	Weight int64  `json:"weight,omitempty"`
}

type apiHealthCheck struct {
	Type           string `json:"type"`
	Path           string `json:"path,omitempty"`
	ExpectedStatus string `json:"expectedStatus,omitempty"`
	Interval       int64  `json:"interval,omitempty"`
	Timeout        int64  `json:"timeout,omitempty"`
	Rise           int64  `json:"rise,omitempty"`
	Fall           int64  `json:"fall,omitempty"`
}

type apiPool struct {
	Name           string          `json:"name"`
	Algorithm      string          `json:"algorithm,omitempty"`
	Protocol       string          `json:"protocol,omitempty"`
	Members        []apiMember     `json:"members"`
	HealthCheck    *apiHealthCheck `json:"healthCheck,omitempty"`
	ProxyProtocol  string          `json:"proxyProtocol,omitempty"`
	StickyCookie   string          `json:"stickyCookie,omitempty"`
	ConnectTimeout int64           `json:"connectTimeout,omitempty"`
	ServerTimeout  int64           `json:"serverTimeout,omitempty"`
}

type apiExclusion struct {
	RuleIDs    []int64 `json:"ruleIds"`
	PathPrefix string  `json:"pathPrefix,omitempty"`
}

type apiWAF struct {
	Mode             string         `json:"mode"`
	Paranoia         int64          `json:"paranoia,omitempty"`
	InboundThreshold int64          `json:"inboundThreshold,omitempty"`
	Exclusions       []apiExclusion `json:"exclusions,omitempty"`
	FailClose        bool           `json:"failClose,omitempty"`
	// W1: pinned managed ruleset ("default" = the platform default, left out) and group overrides.
	RulesetVersion string            `json:"rulesetVersion,omitempty"`
	ManagedGroups  []apiManagedGroup `json:"managedGroups,omitempty"`
}

type apiAccessRule struct {
	Name        string   `json:"name"`
	Action      string   `json:"action"`
	SourceCIDRs []string `json:"sourceCidrs,omitempty"`
	Countries   []string `json:"countries,omitempty"`
	PathPrefix  string   `json:"pathPrefix,omitempty"`
}

type apiRateLimit struct {
	Name          string `json:"name"`
	Requests      int64  `json:"requests"`
	PeriodSeconds int64  `json:"periodSeconds"`
	By            string `json:"by,omitempty"`
	PathPrefix    string `json:"pathPrefix,omitempty"`
	// W1; defaults (action block, status 429, no ban) are left out for an h3lb without W1.
	Keys       []apiRateKey  `json:"keys,omitempty"`
	Condition  *apiCondition `json:"condition,omitempty"`
	Action     string        `json:"action,omitempty"`
	Status     int64         `json:"status,omitempty"`
	BanSeconds int64         `json:"banSeconds,omitempty"`
}

// apiLB is the h3lb response.
type apiLB struct {
	ID            string          `json:"id"`
	ProjectID     string          `json:"projectId"`
	Name          string          `json:"name"`
	Size          string          `json:"size"`
	EipID         string          `json:"eipId,omitempty"`
	Listeners     []apiListener   `json:"listeners"`
	Pools         []apiPool       `json:"pools"`
	Internal      bool            `json:"internal,omitempty"`
	VpcIP         string          `json:"vpcIp,omitempty"`
	SourceRanges  []string        `json:"sourceRanges,omitempty"`
	WAF           *apiWAF         `json:"waf,omitempty"`
	AccessRules   []apiAccessRule `json:"accessRules,omitempty"`
	RateLimits    []apiRateLimit  `json:"rateLimits,omitempty"`
	CustomRules   []apiCustomRule `json:"customRules,omitempty"`
	Lists         []apiList       `json:"lists,omitempty"`
	WAFProfileID  string          `json:"wafProfileId,omitempty"`
	Status        string          `json:"status"`
	StatusMessage string          `json:"statusMessage,omitempty"`
	ErrorCode     string          `json:"errorCode,omitempty"`
	Endpoint      string          `json:"endpoint,omitempty"`
}

// createRequest is POST /advanced. Protection fields are omitted when empty, so an h3lb
// without them (strict JSON decoding) keeps accepting plain ALBs.
type createRequest struct {
	ProjectID    string          `json:"projectId"`
	Name         string          `json:"name"`
	Size         string          `json:"size"`
	EipID        string          `json:"eipId,omitempty"`
	Listeners    []apiListener   `json:"listeners"`
	Pools        []apiPool       `json:"pools"`
	WhiteIP      *bool           `json:"whiteIp,omitempty"`
	SourceRanges []string        `json:"sourceRanges,omitempty"`
	WAF          *apiWAF         `json:"waf,omitempty"`
	AccessRules  []apiAccessRule `json:"accessRules,omitempty"`
	RateLimits   []apiRateLimit  `json:"rateLimits,omitempty"`
	CustomRules  []apiCustomRule `json:"customRules,omitempty"`
	Lists        []apiList       `json:"lists,omitempty"`
	WAFProfileID string          `json:"wafProfileId,omitempty"`
}

// updateRequest is PUT /advanced/{id}: nil pointer = keep, [] = clear, waf {"mode":"off"} = remove.
type updateRequest struct {
	Size         string           `json:"size"`
	Listeners    []apiListener    `json:"listeners"`
	Pools        []apiPool        `json:"pools"`
	SourceRanges *[]string        `json:"sourceRanges,omitempty"`
	WAF          *apiWAF          `json:"waf,omitempty"`
	AccessRules  *[]apiAccessRule `json:"accessRules,omitempty"`
	RateLimits   *[]apiRateLimit  `json:"rateLimits,omitempty"`
	CustomRules  *[]apiCustomRule `json:"customRules,omitempty"`
	Lists        *[]apiList       `json:"lists,omitempty"`
	// WAFProfileID: nil keeps it, "" detaches the profile, an id attaches it (h3lb drops the inline fields).
	WAFProfileID *string `json:"wafProfileId,omitempty"`
}

// ---- Terraform model ----

type RuleModel struct {
	Host       types.String `tfsdk:"host"`
	PathPrefix types.String `tfsdk:"path_prefix"`
	Pool       types.String `tfsdk:"pool"`
}

type ListenerModel struct {
	Protocol        types.String `tfsdk:"protocol"`
	Port            types.Int64  `tfsdk:"port"`
	DefaultPool     types.String `tfsdk:"default_pool"`
	CertificateIDs  types.List   `tfsdk:"certificate_ids"`
	RedirectToHTTPS types.Bool   `tfsdk:"redirect_to_https"`
	ClientTimeout   types.Int64  `tfsdk:"client_timeout"`
	Rules           []RuleModel  `tfsdk:"rule"`
}

type MemberModel struct {
	IP     types.String `tfsdk:"ip"`
	Port   types.Int64  `tfsdk:"port"`
	Weight types.Int64  `tfsdk:"weight"`
}

type HealthCheckModel struct {
	Type           types.String `tfsdk:"type"`
	Path           types.String `tfsdk:"path"`
	ExpectedStatus types.String `tfsdk:"expected_status"`
	Interval       types.Int64  `tfsdk:"interval"`
	Timeout        types.Int64  `tfsdk:"timeout"`
	Rise           types.Int64  `tfsdk:"rise"`
	Fall           types.Int64  `tfsdk:"fall"`
}

type PoolModel struct {
	Name           types.String       `tfsdk:"name"`
	Algorithm      types.String       `tfsdk:"algorithm"`
	Protocol       types.String       `tfsdk:"protocol"`
	ProxyProtocol  types.String       `tfsdk:"proxy_protocol"`
	StickyCookie   types.String       `tfsdk:"sticky_cookie"`
	ConnectTimeout types.Int64        `tfsdk:"connect_timeout"`
	ServerTimeout  types.Int64        `tfsdk:"server_timeout"`
	Members        []MemberModel      `tfsdk:"member"`
	HealthCheck    []HealthCheckModel `tfsdk:"health_check"`
}

type ExclusionModel struct {
	RuleIDs    types.List   `tfsdk:"rule_ids"`
	PathPrefix types.String `tfsdk:"path_prefix"`
}

type WAFModel struct {
	Mode             types.String        `tfsdk:"mode"`
	Paranoia         types.Int64         `tfsdk:"paranoia"`
	InboundThreshold types.Int64         `tfsdk:"inbound_threshold"`
	FailClose        types.Bool          `tfsdk:"fail_close"`
	RulesetVersion   types.String        `tfsdk:"ruleset_version"`
	Exclusions       []ExclusionModel    `tfsdk:"exclusion"`
	ManagedGroups    []ManagedGroupModel `tfsdk:"managed_group"`
}

type AccessRuleModel struct {
	Name        types.String `tfsdk:"name"`
	Action      types.String `tfsdk:"action"`
	SourceCIDRs types.List   `tfsdk:"source_cidrs"`
	Countries   types.List   `tfsdk:"countries"`
	PathPrefix  types.String `tfsdk:"path_prefix"`
}

type RateLimitModel struct {
	Name          types.String     `tfsdk:"name"`
	Requests      types.Int64      `tfsdk:"requests"`
	PeriodSeconds types.Int64      `tfsdk:"period_seconds"`
	By            types.String     `tfsdk:"by"`
	PathPrefix    types.String     `tfsdk:"path_prefix"`
	ConditionJSON common.JSONValue `tfsdk:"condition_json"`
	Action        types.String     `tfsdk:"action"`
	Status        types.Int64      `tfsdk:"status"`
	BanSeconds    types.Int64      `tfsdk:"ban_seconds"`
	Keys          []RateKeyModel   `tfsdk:"key"`
}

type ALBModel struct {
	ID           types.String      `tfsdk:"id"`
	ProjectID    types.String      `tfsdk:"project_id"`
	Name         types.String      `tfsdk:"name"`
	Size         types.String      `tfsdk:"size"`
	EIPID        types.String      `tfsdk:"eip_id"`
	WhiteIP      types.Bool        `tfsdk:"white_ip"`
	ReleaseEIP   types.Bool        `tfsdk:"release_eip_on_destroy"`
	SourceRanges types.List        `tfsdk:"source_ranges"`
	Status       types.String      `tfsdk:"status"`
	Endpoint     types.String      `tfsdk:"endpoint"`
	VpcIP        types.String      `tfsdk:"vpc_ip"`
	Listeners    []ListenerModel   `tfsdk:"listener"`
	Pools        []PoolModel       `tfsdk:"pool"`
	WAF          []WAFModel        `tfsdk:"waf"`
	AccessRules  []AccessRuleModel `tfsdk:"access_rule"`
	RateLimits   []RateLimitModel  `tfsdk:"rate_limit"`
	CustomRules  []CustomRuleModel `tfsdk:"custom_rule"`
	Lists        []ListModel       `tfsdk:"list"`
	WAFProfileID types.String      `tfsdk:"waf_profile_id"`
}

func (m *ALBModel) protection() ProtectionModel {
	return ProtectionModel{WAF: m.WAF, AccessRules: m.AccessRules, CustomRules: m.CustomRules, RateLimits: m.RateLimits, Lists: m.Lists}
}

func (m *ALBModel) setProtection(p ProtectionModel) {
	m.WAF, m.AccessRules, m.CustomRules, m.RateLimits, m.Lists = p.WAF, p.AccessRules, p.CustomRules, p.RateLimits, p.Lists
}

// ---- helpers ----

func str(v types.String) string {
	if v.IsNull() || v.IsUnknown() {
		return ""
	}
	return v.ValueString()
}

func i64(v types.Int64) int64 {
	if v.IsNull() || v.IsUnknown() {
		return 0
	}
	return v.ValueInt64()
}

func optStr(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

func strs(ctx context.Context, l types.List, d *diag.Diagnostics) []string {
	if l.IsNull() || l.IsUnknown() {
		return nil
	}
	var out []string
	d.Append(l.ElementsAs(ctx, &out, false)...)
	return out
}

func int64s(ctx context.Context, l types.List, d *diag.Diagnostics) []int64 {
	if l.IsNull() || l.IsUnknown() {
		return nil
	}
	var out []int64
	d.Append(l.ElementsAs(ctx, &out, false)...)
	return out
}

func strList(vs []string, d *diag.Diagnostics) types.List {
	if len(vs) == 0 {
		return types.ListNull(types.StringType)
	}
	l, dd := types.ListValueFrom(context.Background(), types.StringType, vs)
	d.Append(dd...)
	return l
}

func int64List(vs []int64, d *diag.Diagnostics) types.List {
	l, dd := types.ListValueFrom(context.Background(), types.Int64Type, vs)
	d.Append(dd...)
	return l
}

// canonCIDR is how h3lb stores an address list entry: masked prefix, a bare IP as /32.
func canonCIDR(s string) string {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked().String()
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()).String()
	}
	return s
}

// keepCIDRs returns the prior (configured) list when it means the same as the API one,
// so "203.0.113.7" in the configuration does not diff against "203.0.113.7/32".
func keepCIDRs(prior, api []string) []string {
	if len(prior) != len(api) {
		return api
	}
	for i := range api {
		if canonCIDR(prior[i]) != api[i] {
			return api
		}
	}
	return prior
}

// keepIDs: h3lb sorts the rule ids of an exclusion; the configured order is kept when the set matches.
func keepIDs(prior, api []int64) []int64 {
	if len(prior) != len(api) {
		return api
	}
	a := append([]int64(nil), prior...)
	b := append([]int64(nil), api...)
	sort.Slice(a, func(i, j int) bool { return a[i] < a[j] })
	sort.Slice(b, func(i, j int) bool { return b[i] < b[j] })
	for i := range a {
		if a[i] != b[i] {
			return api
		}
	}
	return prior
}

// ---- expand (model -> API) ----

func expandListeners(ctx context.Context, ls []ListenerModel, d *diag.Diagnostics) []apiListener {
	out := make([]apiListener, 0, len(ls))
	for _, l := range ls {
		al := apiListener{
			Protocol: str(l.Protocol), Port: i64(l.Port), DefaultPool: str(l.DefaultPool),
			CertificateIDs: strs(ctx, l.CertificateIDs, d), RedirectToHTTPS: l.RedirectToHTTPS.ValueBool(),
			ClientTimeout: i64(l.ClientTimeout),
		}
		for _, r := range l.Rules {
			al.Rules = append(al.Rules, apiRule{Host: str(r.Host), PathPrefix: str(r.PathPrefix), Pool: str(r.Pool)})
		}
		out = append(out, al)
	}
	return out
}

func expandPools(ps []PoolModel) []apiPool {
	out := make([]apiPool, 0, len(ps))
	for _, p := range ps {
		ap := apiPool{
			Name: str(p.Name), Algorithm: str(p.Algorithm), Protocol: str(p.Protocol), ProxyProtocol: str(p.ProxyProtocol),
			StickyCookie: str(p.StickyCookie), ConnectTimeout: i64(p.ConnectTimeout), ServerTimeout: i64(p.ServerTimeout),
		}
		for _, m := range p.Members {
			ap.Members = append(ap.Members, apiMember{IP: str(m.IP), Port: i64(m.Port), Weight: i64(m.Weight)})
		}
		if len(p.HealthCheck) > 0 {
			h := p.HealthCheck[0]
			ap.HealthCheck = &apiHealthCheck{Type: str(h.Type), Path: str(h.Path), ExpectedStatus: str(h.ExpectedStatus),
				Interval: i64(h.Interval), Timeout: i64(h.Timeout), Rise: i64(h.Rise), Fall: i64(h.Fall)}
		}
		out = append(out, ap)
	}
	return out
}

func expandWAF(ctx context.Context, ws []WAFModel, d *diag.Diagnostics) *apiWAF {
	if len(ws) == 0 {
		return nil
	}
	w := ws[0]
	aw := &apiWAF{Mode: str(w.Mode), Paranoia: i64(w.Paranoia), InboundThreshold: i64(w.InboundThreshold), FailClose: w.FailClose.ValueBool(),
		ManagedGroups: expandManagedGroups(w.ManagedGroups)}
	if rv := str(w.RulesetVersion); rv != rulesetDefault {
		aw.RulesetVersion = rv
	}
	for _, e := range w.Exclusions {
		aw.Exclusions = append(aw.Exclusions, apiExclusion{RuleIDs: int64s(ctx, e.RuleIDs, d), PathPrefix: str(e.PathPrefix)})
	}
	return aw
}

func expandAccessRules(ctx context.Context, rs []AccessRuleModel, d *diag.Diagnostics) []apiAccessRule {
	out := make([]apiAccessRule, 0, len(rs))
	for _, r := range rs {
		out = append(out, apiAccessRule{Name: str(r.Name), Action: str(r.Action), SourceCIDRs: strs(ctx, r.SourceCIDRs, d),
			Countries: strs(ctx, r.Countries, d), PathPrefix: str(r.PathPrefix)})
	}
	return out
}

func expandRateLimits(rs []RateLimitModel, d *diag.Diagnostics) []apiRateLimit {
	out := make([]apiRateLimit, 0, len(rs))
	for _, r := range rs {
		ar := apiRateLimit{Name: str(r.Name), Requests: i64(r.Requests), PeriodSeconds: i64(r.PeriodSeconds),
			By: str(r.By), PathPrefix: str(r.PathPrefix), Condition: expandCondition(r.ConditionJSON, d), BanSeconds: i64(r.BanSeconds)}
		if a := str(r.Action); a != actionBlock {
			ar.Action = a
		}
		if st := i64(r.Status); st != defaultRateStatus {
			ar.Status = st
		}
		for _, k := range r.Keys {
			ar.Keys = append(ar.Keys, apiRateKey{Type: str(k.Type), Name: str(k.Name)})
		}
		out = append(out, ar)
	}
	return out
}

func (m *ALBModel) createRequest(ctx context.Context, d *diag.Diagnostics) createRequest {
	req := createRequest{
		ProjectID: str(m.ProjectID), Name: str(m.Name), Size: str(m.Size), EipID: str(m.EIPID),
		Listeners: expandListeners(ctx, m.Listeners, d), Pools: expandPools(m.Pools),
		SourceRanges: strs(ctx, m.SourceRanges, d), WAFProfileID: str(m.WAFProfileID),
	}
	p := m.protection()
	prot := p.expand(ctx, d)
	req.WAF, req.AccessRules, req.CustomRules, req.RateLimits, req.Lists = prot.WAF, prot.AccessRules, prot.CustomRules, prot.RateLimits, prot.Lists
	if !m.WhiteIP.IsNull() && !m.WhiteIP.IsUnknown() && !m.WhiteIP.ValueBool() {
		off := false
		req.WhiteIP, req.EipID = &off, ""
	}
	return req
}

// updateRequest sends the full spec. Protection fields that are empty in both the plan and the
// prior state are left out (an older h3lb rejects unknown fields); a removed waf block turns
// the WAF off, removed rules and limits are cleared with [].
func (m *ALBModel) updateRequest(ctx context.Context, prior *ALBModel, d *diag.Diagnostics) updateRequest {
	req := updateRequest{Size: str(m.Size), Listeners: expandListeners(ctx, m.Listeners, d), Pools: expandPools(m.Pools)}
	sr := strs(ctx, m.SourceRanges, d)
	if sr == nil {
		sr = []string{}
	}
	req.SourceRanges = &sr
	switch {
	case len(m.WAF) > 0:
		req.WAF = expandWAF(ctx, m.WAF, d)
	case len(prior.WAF) > 0:
		req.WAF = &apiWAF{Mode: "off"}
	}
	if len(m.AccessRules) > 0 || len(prior.AccessRules) > 0 {
		ar := expandAccessRules(ctx, m.AccessRules, d)
		req.AccessRules = &ar
	}
	if len(m.RateLimits) > 0 || len(prior.RateLimits) > 0 {
		rl := expandRateLimits(m.RateLimits, d)
		req.RateLimits = &rl
	}
	if len(m.CustomRules) > 0 || len(prior.CustomRules) > 0 {
		cr := expandCustomRules(ctx, m.CustomRules, d)
		req.CustomRules = &cr
	}
	if len(m.Lists) > 0 || len(prior.Lists) > 0 {
		ls := expandLists(ctx, m.Lists, d)
		req.Lists = &ls
	}
	switch id := str(m.WAFProfileID); {
	case id != "":
		req.WAFProfileID = &id
	case str(prior.WAFProfileID) != "":
		req.WAFProfileID = &id // "" detaches the profile
	}
	return req
}

// ---- flatten (API -> model) ----

// applyAPI fills the model from the API answer. prior is the configuration/state the values
// came from; equivalent forms (CIDR spelling, rule id order, a WAF switched off) are kept as
// configured so a refresh does not show a diff.
func (m *ALBModel) applyAPI(ctx context.Context, lb *apiLB) (d diag.Diagnostics) {
	prior := *m
	m.ID = types.StringValue(lb.ID)
	if lb.ProjectID != "" {
		m.ProjectID = types.StringValue(lb.ProjectID)
	}
	m.Name = types.StringValue(lb.Name)
	m.Size = types.StringValue(lb.Size)
	switch {
	case lb.EipID != "":
		m.EIPID = types.StringValue(lb.EipID)
	case m.EIPID.IsUnknown(), lb.Internal:
		m.EIPID = types.StringNull()
	}
	m.WhiteIP = types.BoolValue(!lb.Internal)
	if m.ReleaseEIP.IsNull() || m.ReleaseEIP.IsUnknown() {
		m.ReleaseEIP = types.BoolValue(false) // import
	}
	m.Status = types.StringValue(lb.Status)
	m.Endpoint = optStr(lb.Endpoint)
	m.VpcIP = optStr(lb.VpcIP)
	m.SourceRanges = strList(keepCIDRs(strs(ctx, prior.SourceRanges, &d), lb.SourceRanges), &d)

	m.Listeners = make([]ListenerModel, 0, len(lb.Listeners))
	for _, l := range lb.Listeners {
		lm := ListenerModel{
			Protocol: types.StringValue(l.Protocol), Port: types.Int64Value(l.Port), DefaultPool: optStr(l.DefaultPool),
			CertificateIDs: strList(l.CertificateIDs, &d), RedirectToHTTPS: types.BoolValue(l.RedirectToHTTPS),
			ClientTimeout: types.Int64Value(l.ClientTimeout),
		}
		for _, r := range l.Rules {
			lm.Rules = append(lm.Rules, RuleModel{Host: optStr(r.Host), PathPrefix: optStr(r.PathPrefix), Pool: types.StringValue(r.Pool)})
		}
		m.Listeners = append(m.Listeners, lm)
	}
	m.Pools = make([]PoolModel, 0, len(lb.Pools))
	for _, p := range lb.Pools {
		pm := PoolModel{
			Name: types.StringValue(p.Name), Algorithm: types.StringValue(p.Algorithm), Protocol: types.StringValue(p.Protocol),
			ProxyProtocol: optStr(p.ProxyProtocol), StickyCookie: optStr(p.StickyCookie),
			ConnectTimeout: types.Int64Value(p.ConnectTimeout), ServerTimeout: types.Int64Value(p.ServerTimeout),
		}
		for _, mb := range p.Members {
			pm.Members = append(pm.Members, MemberModel{IP: types.StringValue(mb.IP), Port: types.Int64Value(mb.Port), Weight: types.Int64Value(mb.Weight)})
		}
		if h := p.HealthCheck; h != nil {
			pm.HealthCheck = []HealthCheckModel{{
				Type: types.StringValue(h.Type), Path: optStr(h.Path), ExpectedStatus: optStr(h.ExpectedStatus),
				Interval: types.Int64Value(h.Interval), Timeout: types.Int64Value(h.Timeout), Rise: types.Int64Value(h.Rise), Fall: types.Int64Value(h.Fall),
			}}
		}
		m.Pools = append(m.Pools, pm)
	}

	m.WAFProfileID = optStr(lb.WAFProfileID)
	var p ProtectionModel
	p.flatten(ctx, prior.protection(), apiProtection{WAF: lb.WAF, AccessRules: lb.AccessRules, CustomRules: lb.CustomRules,
		RateLimits: lb.RateLimits, Lists: lb.Lists}, &d)
	m.setProtection(p)
	return d
}

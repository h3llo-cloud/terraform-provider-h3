package acctest

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"sort"
	"strings"
)

// ---- h3lb LB Advanced (/api/loadbalancers/v1/advanced). Normalizes like h3lb
// (internal/advanced/model.go Normalize/Validate): size S, pool algorithm round_robin and
// protocol http, member weight 100, health-check defaults, WAF mode detection / paranoia 1 /
// threshold 5 with sorted rule ids, rate limit by ip, CIDRs masked (a bare IP as /32). PUT
// keeps nil fields, {"mode":"off"} without exclusions removes the WAF. The last PUT body is
// stored in collection "alb-put" under the LB id. ----

func init() {
	register("/api/loadbalancers/v1/advanced", (*Fake).albs)
}

type fAlbHC struct {
	Type           string `json:"type"`
	Path           string `json:"path,omitempty"`
	ExpectedStatus string `json:"expectedStatus,omitempty"`
	Interval       int    `json:"interval,omitempty"`
	Timeout        int    `json:"timeout,omitempty"`
	Rise           int    `json:"rise,omitempty"`
	Fall           int    `json:"fall,omitempty"`
}

type fAlbPool struct {
	Name           string  `json:"name"`
	Algorithm      string  `json:"algorithm,omitempty"`
	Protocol       string  `json:"protocol,omitempty"`
	Members        []Obj   `json:"members"`
	HealthCheck    *fAlbHC `json:"healthCheck,omitempty"`
	ProxyProtocol  string  `json:"proxyProtocol,omitempty"`
	StickyCookie   string  `json:"stickyCookie,omitempty"`
	ConnectTimeout int     `json:"connectTimeout,omitempty"`
	ServerTimeout  int     `json:"serverTimeout,omitempty"`
}

type fAlbExcl struct {
	RuleIDs    []int  `json:"ruleIds"`
	PathPrefix string `json:"pathPrefix,omitempty"`
}

type fAlbWAF struct {
	Mode             string     `json:"mode"`
	Paranoia         int        `json:"paranoia,omitempty"`
	InboundThreshold int        `json:"inboundThreshold,omitempty"`
	Exclusions       []fAlbExcl `json:"exclusions,omitempty"`
	FailClose        bool       `json:"failClose,omitempty"`
	RulesetVersion   string     `json:"rulesetVersion,omitempty"`
	ManagedGroups    []Obj      `json:"managedGroups,omitempty"`
}

type fAlbRule struct {
	Name        string   `json:"name"`
	Action      string   `json:"action"`
	SourceCIDRs []string `json:"sourceCidrs,omitempty"`
	Countries   []string `json:"countries,omitempty"`
	PathPrefix  string   `json:"pathPrefix,omitempty"`
}

type fAlbLimit struct {
	Name          string `json:"name"`
	Requests      int    `json:"requests"`
	PeriodSeconds int    `json:"periodSeconds"`
	By            string `json:"by,omitempty"`
	PathPrefix    string `json:"pathPrefix,omitempty"`
	Keys          []Obj  `json:"keys,omitempty"`
	Condition     Obj    `json:"condition,omitempty"`
	Action        string `json:"action,omitempty"`
	Status        int    `json:"status,omitempty"`
	BanSeconds    int    `json:"banSeconds,omitempty"`
}

type fAlbSpec struct {
	ProjectID    string       `json:"projectId,omitempty"`
	Name         string       `json:"name,omitempty"`
	Size         string       `json:"size"`
	EipID        string       `json:"eipId,omitempty"`
	WhiteIP      *bool        `json:"whiteIp,omitempty"`
	Listeners    []Obj        `json:"listeners"`
	Pools        []fAlbPool   `json:"pools"`
	SourceRanges *[]string    `json:"sourceRanges,omitempty"`
	WAF          *fAlbWAF     `json:"waf,omitempty"`
	AccessRules  *[]fAlbRule  `json:"accessRules,omitempty"`
	RateLimits   *[]fAlbLimit `json:"rateLimits,omitempty"`
	CustomRules  *[]Obj       `json:"customRules,omitempty"`
	Lists        *[]Obj       `json:"lists,omitempty"`
	WAFProfileID *string      `json:"wafProfileId,omitempty"`
}

// fCondNormalize: default op per field, countries and methods in upper case (h3lb Condition.normalize).
func fCondNormalize(c Obj) {
	for _, k := range []string{"and", "or"} {
		if l, ok := c[k].([]any); ok {
			for _, e := range l {
				if o, ok := e.(map[string]any); ok {
					fCondNormalize(o)
				}
			}
		}
	}
	if o, ok := c["not"].(map[string]any); ok {
		fCondNormalize(o)
	}
	f, _ := c["field"].(string)
	if f == "" {
		return
	}
	if c["op"] == nil {
		switch f {
		case "ip", "country", "asn", "method", "ja4", "label":
			c["op"] = "in"
		case "path":
			c["op"] = "prefix"
		default:
			c["op"] = "exact"
		}
	}
	if vs, ok := c["values"].([]any); ok && (f == "country" || f == "method") {
		for i, v := range vs {
			vs[i] = strings.ToUpper(strings.TrimSpace(v.(string)))
		}
	}
}

// fProtNormalize normalizes the W1 fields like h3lb: a block rule gets the default response.
func fProtNormalize(waf *fAlbWAF, limits *[]fAlbLimit, rules *[]Obj) {
	if waf != nil && waf.RulesetVersion == "" {
		waf.RulesetVersion = "default"
	}
	if limits != nil {
		for i := range *limits {
			l := &(*limits)[i]
			if l.By == "" {
				l.By = "ip"
			}
			if l.Action == "" {
				l.Action = "block"
			}
			if l.Status == 0 {
				l.Status = 429
			}
			if l.Condition != nil {
				fCondNormalize(l.Condition)
			}
		}
	}
	if rules != nil {
		for _, r := range *rules {
			if c, ok := r["condition"].(map[string]any); ok {
				fCondNormalize(c)
			}
			if r["action"] == "block" {
				resp, _ := r["response"].(map[string]any)
				if resp == nil {
					resp = Obj{}
				}
				if resp["status"] == nil {
					resp["status"] = 403
				}
				if resp["contentType"] == nil {
					resp["contentType"] = "text/plain; charset=utf-8"
				}
				r["response"] = resp
			}
		}
	}
}

func fCanonCIDR(s string) string {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked().String()
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()).String()
	}
	return s
}

func (s *fAlbSpec) normalize() {
	if s.Size == "" {
		s.Size = "S"
	}
	for i := range s.Pools {
		p := &s.Pools[i]
		if p.Algorithm == "" {
			p.Algorithm = "round_robin"
		}
		if p.Protocol == "" {
			p.Protocol = "http"
		}
		for _, m := range p.Members {
			if w, ok := m["weight"].(float64); !ok || w == 0 {
				m["weight"] = 100
			}
		}
		if h := p.HealthCheck; h != nil {
			if h.Type == "" {
				h.Type = "tcp"
			}
			if h.Type == "http" {
				if h.Path == "" {
					h.Path = "/"
				}
				if h.ExpectedStatus == "" {
					h.ExpectedStatus = "200-399"
				}
			}
			if h.Interval == 0 {
				h.Interval = 5
			}
			if h.Timeout == 0 {
				h.Timeout = 2
			}
			if h.Rise == 0 {
				h.Rise = 2
			}
			if h.Fall == 0 {
				h.Fall = 3
			}
		}
	}
	if s.SourceRanges != nil {
		for i, c := range *s.SourceRanges {
			(*s.SourceRanges)[i] = fCanonCIDR(c)
		}
	}
	if w := s.WAF; w != nil {
		if w.Mode == "" {
			w.Mode = "detection"
		}
		if w.Paranoia == 0 {
			w.Paranoia = 1
		}
		if w.InboundThreshold == 0 {
			w.InboundThreshold = 5
		}
		for i := range w.Exclusions {
			sort.Ints(w.Exclusions[i].RuleIDs)
		}
	}
	if s.AccessRules != nil {
		for i := range *s.AccessRules {
			r := &(*s.AccessRules)[i]
			for j, c := range r.SourceCIDRs {
				r.SourceCIDRs[j] = fCanonCIDR(c)
			}
		}
	}
	fProtNormalize(s.WAF, s.RateLimits, s.CustomRules)
}

func toObj(v any) Obj {
	b, _ := json.Marshal(v)
	var o Obj
	_ = json.Unmarshal(b, &o)
	return o
}

func (f *Fake) albs(w http.ResponseWriter, q *Req) {
	m, p := q.R.Method, q.Parts
	switch {
	case m == "POST" && len(p) == 0:
		var s fAlbSpec
		if err := json.Unmarshal(q.Body, &s); err != nil {
			lbValidation(w, "body", err.Error())
			return
		}
		if s.ProjectID != Project {
			lbValidation(w, "projectId", "invalid project")
			return
		}
		if len(s.Listeners) == 0 || len(s.Pools) == 0 {
			lbValidation(w, "listeners", "listeners and pools required")
			return
		}
		if s.WAF != nil && s.WAF.Mode != "off" && s.Size == "dev" {
			lbValidation(w, "waf", "WAF needs size S or larger")
			return
		}
		s.normalize()
		id := f.newID()
		o := toObj(s)
		delete(o, "whiteIp")
		o["id"], o["status"], o["engine"] = id, "CREATING", "haproxy"
		if s.WhiteIP != nil && !*s.WhiteIP {
			o["internal"], o["vpcIp"] = true, "10.0.0.252"
		} else if s.EipID == "" {
			o["eipId"] = "eip-" + id
		}
		f.put("albs", id, o)
		WriteJSON(w, 201, o)
	case m == "GET" && len(p) == 2 && p[0] == "waf" && p[1] == "catalog":
		WriteJSON(w, 200, Obj{"versions": []Obj{{"version": "4.25", "default": true}, {"version": "4.26", "default": false}},
			"groups":  []Obj{{"id": "sqli", "title": "SQL-инъекции", "description": "SQLi", "ruleRange": "942000-942999"}},
			"actions": []string{"block", "count", "off"}})
	case len(p) == 1:
		o := f.get("albs", p[0])
		if o == nil {
			WriteJSON(w, 404, Obj{"error": "not found"})
			return
		}
		switch m {
		case "GET":
			if o["status"] == "CREATING" || o["status"] == "UPDATING" {
				o["status"] = "RUNNING"
				o["endpoint"] = "203.0.113.20"
				if o["internal"] == true {
					o["endpoint"] = o["vpcIp"]
				}
			}
			WriteJSON(w, 200, o)
		case "PUT":
			f.put("alb-put", p[0], toObj(json.RawMessage(q.Body)))
			var s fAlbSpec
			if err := json.Unmarshal(q.Body, &s); err != nil {
				lbValidation(w, "body", err.Error())
				return
			}
			s.normalize()
			n := toObj(s)
			o["size"], o["listeners"], o["pools"] = n["size"], n["listeners"], n["pools"]
			if s.SourceRanges != nil {
				o["sourceRanges"] = n["sourceRanges"]
				if len(*s.SourceRanges) == 0 {
					delete(o, "sourceRanges")
				}
			}
			if s.WAF != nil {
				if s.WAF.Mode == "off" && len(s.WAF.Exclusions) == 0 {
					delete(o, "waf")
				} else {
					o["waf"] = n["waf"]
				}
			}
			for _, k := range []string{"accessRules", "rateLimits", "customRules", "lists"} {
				if v, ok := n[k]; ok {
					if l, _ := v.([]any); len(l) == 0 {
						delete(o, k)
					} else {
						o[k] = v
					}
				}
			}
			if s.WAFProfileID != nil {
				delete(o, "wafProfileId")
				if *s.WAFProfileID != "" {
					o["wafProfileId"] = *s.WAFProfileID
					for _, k := range []string{"waf", "accessRules", "rateLimits", "customRules", "lists"} {
						delete(o, k)
					}
				}
			}
			o["status"] = "UPDATING"
			WriteJSON(w, 200, o)
		case "DELETE":
			f.remove("albs", p[0])
			w.WriteHeader(http.StatusAccepted)
		}
	default:
		WriteJSON(w, 404, Obj{"error": "no route"})
	}
}

// ---- WAF profiles (/api/loadbalancers/v1/waf-profiles, h3lb wafprofile.go): PUT replaces the
// protection, usedBy lists the ALBs with the profile id, DELETE of a used profile answers 409.
// A profile named "partial" answers PUT with 202 {profile, error}. ----

func init() {
	register("/api/loadbalancers/v1/waf-profiles", (*Fake).wafProfiles)
}

type fProfile struct {
	ProjectID   string       `json:"projectId,omitempty"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	WAF         *fAlbWAF     `json:"waf,omitempty"`
	AccessRules *[]fAlbRule  `json:"accessRules,omitempty"`
	RateLimits  *[]fAlbLimit `json:"rateLimits,omitempty"`
	CustomRules *[]Obj       `json:"customRules,omitempty"`
	Lists       *[]Obj       `json:"lists,omitempty"`
}

func (f *Fake) profileView(id string) Obj {
	o := clone(f.get("waf-profiles", id))
	used := []string{}
	for aid, a := range f.store["albs"] {
		if a["wafProfileId"] == id {
			used = append(used, aid)
		}
	}
	sort.Strings(used)
	o["usedBy"] = used
	return o
}

func (f *Fake) wafProfiles(w http.ResponseWriter, q *Req) {
	m, p := q.R.Method, q.Parts
	decode := func() (Obj, bool) {
		var s fProfile
		if err := json.Unmarshal(q.Body, &s); err != nil || s.Name == "" {
			lbValidation(w, "name", "name required")
			return nil, false
		}
		if s.WAF != nil && s.WAF.Mode == "" {
			s.WAF.Mode = "detection"
		}
		fProtNormalize(s.WAF, s.RateLimits, s.CustomRules)
		return toObj(s), true
	}
	switch {
	case m == "POST" && len(p) == 0:
		o, ok := decode()
		if !ok {
			return
		}
		if o["projectId"] != Project {
			lbValidation(w, "projectId", "invalid project")
			return
		}
		id := f.newID()
		o["id"] = id
		f.put("waf-profiles", id, o)
		WriteJSON(w, 201, f.profileView(id))
	case len(p) == 1:
		cur := f.get("waf-profiles", p[0])
		if cur == nil {
			WriteJSON(w, 404, Obj{"error": "not found"})
			return
		}
		switch m {
		case "GET":
			WriteJSON(w, 200, f.profileView(p[0]))
		case "PUT":
			o, ok := decode()
			if !ok {
				return
			}
			o["id"], o["projectId"] = p[0], cur["projectId"]
			f.put("waf-profiles", p[0], o)
			if o["name"] == "partial" {
				WriteJSON(w, 202, Obj{"profile": f.profileView(p[0]), "error": "profile saved, re-apply failed for lb-x"})
				return
			}
			WriteJSON(w, 200, f.profileView(p[0]))
		case "DELETE":
			if used := f.profileView(p[0])["usedBy"].([]string); len(used) > 0 {
				WriteJSON(w, 409, Obj{"error": "the WAF profile is used by " + strings.Join(used, ", ")})
				return
			}
			f.remove("waf-profiles", p[0])
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		WriteJSON(w, 404, Obj{"error": "no route"})
	}
}

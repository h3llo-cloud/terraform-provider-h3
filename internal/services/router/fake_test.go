package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
)

const project = "00000000-0000-0000-0000-0000000000aa"

// fakeOVN is the h3ovn routers API (internal/router/api.go of h3ovn !95) in memory: snake_case,
// ?projectId=, errors {"code","message"}, PSK/BGP passwords kept aside and never returned.
type fakeOVN struct {
	mu       sync.Mutex
	seq      int
	routers  map[string]*Router
	polls    map[string]int // GETs left before CREATING -> READY / DELETING -> gone
	deleting map[string]bool
	psk      map[string]string
	bgpPw    map[string]string
	calls    []string
	disabled bool
}

func newFakeOVN() *fakeOVN {
	return &fakeOVN{routers: map[string]*Router{}, polls: map[string]int{}, deleting: map[string]bool{},
		psk: map[string]string{}, bgpPw: map[string]string{}}
}

func (f *fakeOVN) id(prefix string) string {
	f.seq++
	return fmt.Sprintf("%s-%04d", prefix, f.seq)
}

func (f *fakeOVN) view(rt *Router) Router {
	c := *rt
	st := &Status{Phase: "READY", AppliedRevision: rt.Revision, ActiveNode: "rtr-x-0",
		Nodes: []NodeStatus{{Name: "rtr-x-0", HAState: "MASTER", AppliedRevision: rt.Revision, Reachable: true}}}
	if f.polls[rt.ID] > 0 {
		st.Phase = "CREATING"
	}
	if f.deleting[rt.ID] {
		st.Phase = "DELETING"
	}
	for _, v := range rt.VPN {
		st.Tunnels = append(st.Tunnels, TunnelView{ID: v.ID, Kind: v.Type, State: "up", BytesIn: 1024, BytesOut: 2048})
	}
	for _, b := range rt.BGP {
		st.BGP = append(st.BGP, BgpView{ID: b.ID, State: "Established", Received: b.AcceptPrefixes})
	}
	c.Status = st
	return c
}

func (f *fakeOVN) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	out := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if v != nil {
			_ = json.NewEncoder(w).Encode(v)
		}
	}
	fail := func(code int, c, msg string) { out(code, map[string]string{"code": c, "message": msg}) }
	if r.Header.Get("X-H3-Signature") == "" {
		fail(401, "UNSIGNED", "unsigned")
		return
	}
	if r.URL.Query().Get("projectId") != project {
		fail(403, "FORBIDDEN", "project")
		return
	}
	if f.disabled {
		fail(404, "ROUTERS_DISABLED", "routers are not enabled for the project")
		return
	}
	p := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/ovn/v1/routers"), "/"), "/")
	if p[0] == "" {
		p = nil
	}
	decode := func(v any) bool {
		if err := json.NewDecoder(r.Body).Decode(v); err != nil {
			fail(400, "ROUTER_INVALID", err.Error())
			return false
		}
		return true
	}
	switch {
	case len(p) == 0 && r.Method == "GET":
		ids := make([]string, 0, len(f.routers))
		for id := range f.routers {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		list := []Router{}
		for _, id := range ids {
			list = append(list, f.view(f.routers[id]))
		}
		out(200, map[string]any{"routers": list})
		return
	case len(p) == 0 && r.Method == "POST":
		var req struct {
			createRequest
			HA *bool `json:"ha"`
		}
		if !decode(&req) {
			return
		}
		rt := req.Router
		rt.HA = defaultHA(rt.Size)
		if req.HA != nil {
			rt.HA = *req.HA
		}
		if rt.Name == "" || rt.EIPID == "" || sizes[rt.Size] == "" {
			fail(400, "ROUTER_INVALID", "name, eip_id and size are required")
			return
		}
		if rt.EIPName != "" {
			fail(400, "ROUTER_INVALID", "eip_name is deprecated, the provider sends eip_id")
			return
		}
		// h3ovn resolves the OvnEip of the project by its id.
		if rt.EIPID == "missing" {
			fail(404, "EIP_NOT_FOUND", "elastic IP not found in the project")
			return
		}
		rt.EIPName = "eip-" + rt.EIPID
		for _, x := range f.routers {
			if x.VPCID == rt.VPCID {
				fail(400, "ROUTER_INVALID", "one router per VPC")
				return
			}
		}
		rt.ID, rt.ProjectID, rt.PublicIP, rt.Revision, rt.CreatedAt = f.id("rtr"), project, "198.51.100.20", 1, "2026-12-05T10:00:00Z"
		f.routers[rt.ID] = &rt
		f.polls[rt.ID] = 1
		c := rt
		c.Status = &Status{Phase: "CREATING"}
		out(201, c)
		return
	}
	rt := f.routers[p[0]]
	if rt == nil {
		fail(404, "ROUTER_NOT_FOUND", "router not found")
		return
	}
	bump := func() { rt.Revision++ }
	switch {
	case len(p) == 1 && r.Method == "GET":
		v := f.view(rt)
		if f.deleting[rt.ID] {
			delete(f.routers, rt.ID)
		}
		if f.polls[rt.ID] > 0 {
			f.polls[rt.ID]--
		}
		out(200, v)
	case len(p) == 1 && r.Method == "DELETE":
		f.deleting[rt.ID] = true
		w.WriteHeader(204)
	case len(p) == 2 && p[1] == "vpn-connections" && r.Method == "POST":
		var v VpnConnection
		if !decode(&v) {
			return
		}
		if v.Type != "ipsec" && v.Type != "wireguard" {
			fail(400, "ROUTER_INVALID", "type")
			return
		}
		v.ID = f.id("vpn")
		if v.Type == "ipsec" {
			v.IfID = 1 // next free if_id, as h3ovn assigns it
			for _, x := range rt.VPN {
				if x.IfID >= v.IfID {
					v.IfID = x.IfID + 1
				}
			}
			f.psk[v.ID] = v.PSK
		} else {
			v.LocalPublicKey = "cm91dGVyLXB1YmxpYy1rZXktZm9yLXRlc3RzLTAwMDA="
		}
		v.PSK = ""
		rt.VPN = append(rt.VPN, v)
		bump()
		out(201, v)
	case len(p) == 3 && p[1] == "vpn-connections" && r.Method == "PUT":
		var n VpnConnection
		if !decode(&n) {
			return
		}
		v := findByID(rt.VPN, p[2], func(x *VpnConnection) string { return x.ID })
		if v == nil {
			fail(400, "ROUTER_INVALID", "vpn "+p[2]+" not found")
			return
		}
		if n.Type != "" && n.Type != v.Type {
			fail(400, "ROUTER_INVALID", "type cannot be changed")
			return
		}
		if n.PSK != "" {
			f.psk[v.ID] = n.PSK
		}
		v.Name = orDefault(n.Name, v.Name)
		v.RemoteAddress, v.RemoteID, v.RemotePrefixes = n.RemoteAddress, n.RemoteID, n.RemotePrefixes
		v.Profile, v.StartAction, v.InsideLocal, v.InsideRemote = n.Profile, n.StartAction, n.InsideLocal, n.InsideRemote
		v.RemotePublicKey, v.RemotePort = n.RemotePublicKey, n.RemotePort
		if n.ListenPort != 0 {
			v.ListenPort = n.ListenPort
		}
		bump()
		out(200, *v)
	case len(p) == 3 && p[1] == "vpn-connections" && r.Method == "DELETE":
		for _, b := range rt.BGP {
			if b.VpnConnectionID == p[2] {
				fail(400, "ROUTER_INVALID", "BGP peer "+b.ID+" uses "+p[2]+"; delete it first")
				return
			}
		}
		if !f.remove(rt, "vpn", p[2]) {
			fail(400, "ROUTER_INVALID", p[2]+" not found")
			return
		}
		bump()
		w.WriteHeader(204)
	case len(p) == 2 && p[1] == "bgp-peers" && r.Method == "POST":
		var b BgpPeer
		if !decode(&b) {
			return
		}
		if rt.Size == "s" {
			fail(400, "ROUTER_INVALID", "BGP is available on sizes m and l (size s)")
			return
		}
		v := findByID(rt.VPN, b.VpnConnectionID, func(x *VpnConnection) string { return x.ID })
		if v == nil {
			fail(400, "ROUTER_INVALID", "vpn connection not found")
			return
		}
		b.ID, b.Address, b.PasswordSet = f.id("bgp"), v.InsideRemote, b.Password != ""
		f.bgpPw[b.ID], b.Password = b.Password, ""
		rt.BGP = append(rt.BGP, b)
		bump()
		out(201, b)
	case len(p) == 2 && p[1] == "routes" && r.Method == "POST":
		var x Route
		if !decode(&x) {
			return
		}
		x.ID = f.id("rt")
		rt.Routes = append(rt.Routes, x)
		bump()
		out(201, x)
	case len(p) == 2 && p[1] == "nat-rules" && r.Method == "POST":
		var x NatRule
		if !decode(&x) {
			return
		}
		x.ID = f.id("nat")
		rt.NAT = append(rt.NAT, x)
		bump()
		out(201, x)
	case len(p) == 3 && r.Method == "DELETE":
		if !f.remove(rt, p[1], p[2]) {
			fail(400, "ROUTER_INVALID", p[2]+" not found")
			return
		}
		bump()
		w.WriteHeader(204)
	default:
		fail(404, "NOT_FOUND", "no route "+r.Method+" "+r.URL.Path)
	}
}

func (f *fakeOVN) remove(rt *Router, coll, id string) bool {
	n := 0
	switch coll {
	case "vpn":
		n = len(rt.VPN)
		rt.VPN = filter(rt.VPN, func(x VpnConnection) bool { return x.ID != id })
		return len(rt.VPN) < n
	case "bgp-peers":
		n = len(rt.BGP)
		rt.BGP = filter(rt.BGP, func(x BgpPeer) bool { return x.ID != id })
		return len(rt.BGP) < n
	case "routes":
		n = len(rt.Routes)
		rt.Routes = filter(rt.Routes, func(x Route) bool { return x.ID != id })
		return len(rt.Routes) < n
	case "nat-rules":
		n = len(rt.NAT)
		rt.NAT = filter(rt.NAT, func(x NatRule) bool { return x.ID != id })
		return len(rt.NAT) < n
	}
	return false
}

func filter[T any](in []T, keep func(T) bool) []T {
	var out []T
	for _, x := range in {
		if keep(x) {
			out = append(out, x)
		}
	}
	return out
}

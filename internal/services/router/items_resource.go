package router

import (
	"context"
	"fmt"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// item is the shared lifecycle of the router items that have no update endpoint (BGP peers,
// routes, NAT rules): POST …/{coll}, read through GET /routers/{id}, DELETE …/{coll}/{id};
// every argument replaces the item.
type item[M any, A any] struct {
	client *client.Client
	typ    string // h3_router_<typ>
	coll   string // bgp-peers | routes | nat-rules
	what   string // human name for errors
	schema schema.Schema
	// ids returns project, router and item id of a model.
	ids func(m *M) (project, router, id string)
	// body builds the POST body from the plan.
	body func(ctx context.Context, m *M, resp *resource.CreateResponse) any
	// find returns the item in the router, nil when absent.
	find func(rt *Router, id string) *A
	// apply copies the API object into the model.
	apply func(m *M, a *A)
}

func (r *item[M, A]) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_router_" + r.typ
}

func (r *item[M, A]) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = r.schema
}

func (r *item[M, A]) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *item[M, A]) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	common.DefaultProjectID(ctx, r.client, req, resp)
}

func (r *item[M, A]) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := r.body(ctx, &plan, resp)
	if resp.Diagnostics.HasError() {
		return
	}
	project, routerID, _ := r.ids(&plan)
	var created A
	if err := r.client.Do(ctx, "POST", routerPath(routerID)+"/"+r.coll, q(project), body, &created); err != nil {
		resp.Diagnostics.AddError("Error creating router "+r.what, apiError(err))
		return
	}
	r.apply(&plan, &created)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *item[M, A]) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, routerID, id := r.ids(&state)
	rt, err := readRouter(ctx, r.client, project, routerID)
	if err != nil {
		resp.Diagnostics.AddError("Error reading router", apiError(err))
		return
	}
	var a *A
	if rt != nil {
		a = r.find(rt, id)
	}
	if a == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	r.apply(&state, a)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never called with a change: every argument replaces the item.
func (r *item[M, A]) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *item[M, A]) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state M
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, routerID, id := r.ids(&state)
	err := r.client.Do(ctx, "DELETE", routerPath(routerID)+"/"+r.coll+"/"+id, q(project), nil, nil)
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Error deleting router "+r.what, apiError(err))
	}
}

func (r *item[M, A]) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importChild(ctx, r.client, req, resp, "<"+r.typ+"_id>")
}

func childAttrs(what string, extra map[string]schema.Attribute) map[string]schema.Attribute {
	a := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			MarkdownDescription: what + " ID.", Computed: true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"project_id": common.ProjectIDAttribute(what),
		"router_id":  reqString("Router ID."),
	}
	for k, v := range extra {
		a[k] = v
	}
	return a
}

func reqString(desc string) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: desc, Required: true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}}
}

func optString(desc string) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: desc, Optional: true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}}
}

func optInt(desc string) schema.Int64Attribute {
	return schema.Int64Attribute{MarkdownDescription: desc, Optional: true,
		PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()}}
}

// ---- h3_router_bgp_peer ----

// BGPModel is the state of h3_router_bgp_peer.
type BGPModel struct {
	ID              types.String `tfsdk:"id"`
	ProjectID       types.String `tfsdk:"project_id"`
	RouterID        types.String `tfsdk:"router_id"`
	VpnConnectionID types.String `tfsdk:"vpn_connection_id"`
	RemoteASN       types.Int64  `tfsdk:"remote_asn"`
	AcceptPrefixes  types.List   `tfsdk:"accept_prefixes"`
	MaxPrefixes     types.Int64  `tfsdk:"max_prefixes"`
	BFD             types.Bool   `tfsdk:"bfd"`
	Password        types.String `tfsdk:"password"`
	Address         types.String `tfsdk:"address"`
	PasswordSet     types.Bool   `tfsdk:"password_set"`
}

type bgpResource struct{ *item[BGPModel, BgpPeer] }

func (r bgpResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg BGPModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if a := common.KnownInt64(cfg.RemoteASN); !cfg.RemoteASN.IsUnknown() && (a < 1 || a > 4294967294) {
		resp.Diagnostics.AddAttributeError(path.Root("remote_asn"), "Invalid remote_asn", fmt.Sprintf("remote_asn %d is out of range", a))
	}
	if m := common.KnownInt64(cfg.MaxPrefixes); !cfg.MaxPrefixes.IsNull() && !cfg.MaxPrefixes.IsUnknown() && (m < 1 || m > 1000) {
		resp.Diagnostics.AddAttributeError(path.Root("max_prefixes"), "Invalid max_prefixes", "max_prefixes must be between 1 and 1000")
	}
}

// NewBGPPeerResource is h3_router_bgp_peer.
func NewBGPPeerResource() resource.Resource {
	return bgpResource{&item[BGPModel, BgpPeer]{
		typ: "bgp_peer", coll: "bgp-peers", what: "BGP peer",
		schema: schema.Schema{
			MarkdownDescription: "**PREVIEW.** An eBGP session of an `h3_router` over a tunnel (sizes `m` and `l` only; the router " +
				"needs `asn`). The neighbour is `inside_remote` of the tunnel. Only prefixes inside `accept_prefixes` are taken " +
				"and written into the VPC route table. Up to 16 peers per router. Every argument change replaces the peer.",
			Attributes: childAttrs("BGP peer", map[string]schema.Attribute{
				"vpn_connection_id": reqString("Tunnel ID (`h3_router_vpn_connection.<name>.id`) with `inside_local`/`inside_remote`."),
				"remote_asn": schema.Int64Attribute{MarkdownDescription: "ASN of the remote site; must differ from the router `asn` (eBGP).",
					Required: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()}},
				"accept_prefixes": schema.ListAttribute{
					MarkdownDescription: "Accept list: IPv4 CIDRs the router takes from this peer (and more specific prefixes inside them).",
					ElementType:         types.StringType, Required: true,
					PlanModifiers: []planmodifier.List{listplanmodifier.RequiresReplace()},
				},
				"max_prefixes": optInt("Session limit of received prefixes, 1–1000 (platform default 100)."),
				"bfd": schema.BoolAttribute{MarkdownDescription: "BFD for fast failure detection. Default `false`.",
					Optional: true, Computed: true, Default: booldefault.StaticBool(false),
					PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()}},
				"password": schema.StringAttribute{
					MarkdownDescription: "TCP MD5 password of the session. Never returned by the API (kept in the state as configured, sensitive).",
					Optional:            true, Sensitive: true,
					PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				},
				"address": schema.StringAttribute{MarkdownDescription: "Neighbour address (`inside_remote` of the tunnel).", Computed: true,
					PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
				"password_set": schema.BoolAttribute{MarkdownDescription: "True when the session has a password.", Computed: true,
					PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}},
			}),
		},
		ids: func(m *BGPModel) (string, string, string) {
			return m.ProjectID.ValueString(), m.RouterID.ValueString(), m.ID.ValueString()
		},
		body: func(ctx context.Context, m *BGPModel, resp *resource.CreateResponse) any {
			return BgpPeer{
				VpnConnectionID: m.VpnConnectionID.ValueString(),
				RemoteASN:       m.RemoteASN.ValueInt64(),
				AcceptPrefixes:  toStrings(ctx, m.AcceptPrefixes, &resp.Diagnostics),
				MaxPrefixes:     common.KnownInt64(m.MaxPrefixes),
				BFD:             m.BFD.ValueBool(),
				Password:        common.KnownString(m.Password),
			}
		},
		find: func(rt *Router, id string) *BgpPeer {
			return findByID(rt.BGP, id, func(x *BgpPeer) string { return x.ID })
		},
		apply: func(m *BGPModel, a *BgpPeer) {
			m.ID = types.StringValue(a.ID)
			m.VpnConnectionID = types.StringValue(a.VpnConnectionID)
			m.RemoteASN = types.Int64Value(a.RemoteASN)
			m.AcceptPrefixes = fromStrings(m.AcceptPrefixes, a.AcceptPrefixes)
			m.MaxPrefixes = optInt64(m.MaxPrefixes, a.MaxPrefixes)
			m.BFD = types.BoolValue(a.BFD)
			m.Address = types.StringValue(a.Address)
			m.PasswordSet = types.BoolValue(a.PasswordSet || common.KnownString(m.Password) != "")
		},
	}}
}

// ---- h3_router_route ----

// RouteModel is the state of h3_router_route.
type RouteModel struct {
	ID              types.String `tfsdk:"id"`
	ProjectID       types.String `tfsdk:"project_id"`
	RouterID        types.String `tfsdk:"router_id"`
	Destination     types.String `tfsdk:"destination"`
	VpnConnectionID types.String `tfsdk:"vpn_connection_id"`
}

// NewRouteResource is h3_router_route.
func NewRouteResource() resource.Resource {
	return &item[RouteModel, Route]{
		typ: "route", coll: "routes", what: "route",
		schema: schema.Schema{
			MarkdownDescription: "**PREVIEW.** A static route of an `h3_router` into a tunnel (in addition to `remote_prefixes` " +
				"of the tunnel). The platform also writes `destination → router` into the VPC route table; such rows are " +
				"managed by the router and cannot be deleted in the VPC. Every argument change replaces the route.",
			Attributes: childAttrs("route", map[string]schema.Attribute{
				"destination":       reqString("Destination IPv4 CIDR; must not overlap the VPC or platform ranges."),
				"vpn_connection_id": reqString("Tunnel ID the traffic goes into."),
			}),
		},
		ids: func(m *RouteModel) (string, string, string) {
			return m.ProjectID.ValueString(), m.RouterID.ValueString(), m.ID.ValueString()
		},
		body: func(_ context.Context, m *RouteModel, _ *resource.CreateResponse) any {
			return Route{Destination: m.Destination.ValueString(), VpnConnectionID: m.VpnConnectionID.ValueString()}
		},
		find: func(rt *Router, id string) *Route {
			return findByID(rt.Routes, id, func(x *Route) string { return x.ID })
		},
		apply: func(m *RouteModel, a *Route) {
			m.ID = types.StringValue(a.ID)
			m.Destination = types.StringValue(a.Destination)
			m.VpnConnectionID = types.StringValue(a.VpnConnectionID)
		},
	}
}

// ---- h3_router_nat_rule ----

// NATModel is the state of h3_router_nat_rule.
type NATModel struct {
	ID               types.String `tfsdk:"id"`
	ProjectID        types.String `tfsdk:"project_id"`
	RouterID         types.String `tfsdk:"router_id"`
	Kind             types.String `tfsdk:"kind"`
	Protocol         types.String `tfsdk:"protocol"`
	MatchSource      types.String `tfsdk:"match_source"`
	MatchDestination types.String `tfsdk:"match_destination"`
	MatchPort        types.Int64  `tfsdk:"match_port"`
	TranslateAddress types.String `tfsdk:"translate_address"`
	TranslatePort    types.Int64  `tfsdk:"translate_port"`
	VpnConnectionID  types.String `tfsdk:"vpn_connection_id"`
}

type natResource struct{ *item[NATModel, NatRule] }

func (r natResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg NATModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if k := common.KnownString(cfg.Kind); k != "" && k != "snat" && k != "dnat" {
		resp.Diagnostics.AddAttributeError(path.Root("kind"), "Invalid kind", fmt.Sprintf("expected snat or dnat, got %q", k))
	}
	if p := common.KnownString(cfg.Protocol); p != "" && p != "tcp" && p != "udp" {
		resp.Diagnostics.AddAttributeError(path.Root("protocol"), "Invalid protocol", fmt.Sprintf("expected tcp or udp, got %q", p))
	}
	for name, v := range map[string]types.Int64{"match_port": cfg.MatchPort, "translate_port": cfg.TranslatePort} {
		if !v.IsNull() && !v.IsUnknown() {
			if p := v.ValueInt64(); p < 1 || p > 65535 {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid "+name, name+" must be between 1 and 65535")
			} else if common.KnownString(cfg.Protocol) == "" && !cfg.Protocol.IsUnknown() {
				resp.Diagnostics.AddAttributeError(path.Root("protocol"), "Missing protocol", name+" needs protocol tcp or udp")
			}
		}
	}
}

// NewNATRuleResource is h3_router_nat_rule.
func NewNATRuleResource() resource.Resource {
	return natResource{&item[NATModel, NatRule]{
		typ: "nat_rule", coll: "nat-rules", what: "NAT rule",
		schema: schema.Schema{
			MarkdownDescription: "**PREVIEW.** A NAT rule of an `h3_router`: `snat` rewrites the source of matching traffic (e.g. hide " +
				"the VPC behind one address towards a partner network that overlaps), `dnat` the destination. Up to 64 rules " +
				"per router. Every argument change replaces the rule.",
			Attributes: childAttrs("NAT rule", map[string]schema.Attribute{
				"kind":              reqString("`snat` or `dnat`."),
				"protocol":          optString("`tcp` or `udp`; all protocols when omitted (needed with ports)."),
				"match_source":      optString("Source CIDR to match."),
				"match_destination": optString("Destination CIDR to match."),
				"match_port":        optInt("Destination port to match (with `protocol`)."),
				"translate_address": reqString("Address (or CIDR) to translate to."),
				"translate_port":    optInt("Port to translate to (`dnat`, with `protocol`)."),
				"vpn_connection_id": optString("Apply only to traffic of this tunnel."),
			}),
		},
		ids: func(m *NATModel) (string, string, string) {
			return m.ProjectID.ValueString(), m.RouterID.ValueString(), m.ID.ValueString()
		},
		body: func(_ context.Context, m *NATModel, _ *resource.CreateResponse) any {
			return NatRule{
				Kind:             m.Kind.ValueString(),
				Protocol:         common.KnownString(m.Protocol),
				MatchSource:      common.KnownString(m.MatchSource),
				MatchDestination: common.KnownString(m.MatchDestination),
				MatchPort:        common.KnownInt64(m.MatchPort),
				TranslateAddress: m.TranslateAddress.ValueString(),
				TranslatePort:    common.KnownInt64(m.TranslatePort),
				VpnConnectionID:  common.KnownString(m.VpnConnectionID),
			}
		},
		find: func(rt *Router, id string) *NatRule {
			return findByID(rt.NAT, id, func(x *NatRule) string { return x.ID })
		},
		apply: func(m *NATModel, a *NatRule) {
			m.ID = types.StringValue(a.ID)
			m.Kind = types.StringValue(a.Kind)
			m.Protocol = common.OptString(a.Protocol)
			m.MatchSource = common.OptString(a.MatchSource)
			m.MatchDestination = common.OptString(a.MatchDestination)
			m.MatchPort = optInt64(m.MatchPort, a.MatchPort)
			m.TranslateAddress = types.StringValue(a.TranslateAddress)
			m.TranslatePort = optInt64(m.TranslatePort, a.TranslatePort)
			m.VpnConnectionID = common.OptString(a.VpnConnectionID)
		},
	}}
}

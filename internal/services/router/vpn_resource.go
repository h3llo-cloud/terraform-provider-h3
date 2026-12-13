package router

import (
	"context"
	"fmt"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &VPNResource{}
	_ resource.ResourceWithConfigure      = &VPNResource{}
	_ resource.ResourceWithImportState    = &VPNResource{}
	_ resource.ResourceWithModifyPlan     = &VPNResource{}
	_ resource.ResourceWithValidateConfig = &VPNResource{}
)

// NewVPNResource is h3_router_vpn_connection.
func NewVPNResource() resource.Resource { return &VPNResource{} }

// VPNResource manages a tunnel of a router (POST|PUT|DELETE /routers/{id}/vpn-connections[/{vid}]).
type VPNResource struct{ client *client.Client }

// VPNModel is the state of h3_router_vpn_connection.
type VPNModel struct {
	ID              types.String `tfsdk:"id"`
	ProjectID       types.String `tfsdk:"project_id"`
	RouterID        types.String `tfsdk:"router_id"`
	Name            types.String `tfsdk:"name"`
	Type            types.String `tfsdk:"type"`
	RemoteAddress   types.String `tfsdk:"remote_address"`
	RemoteID        types.String `tfsdk:"remote_id"`
	RemotePrefixes  types.List   `tfsdk:"remote_prefixes"`
	Profile         types.String `tfsdk:"profile"`
	StartAction     types.String `tfsdk:"start_action"`
	InsideLocal     types.String `tfsdk:"inside_local"`
	InsideRemote    types.String `tfsdk:"inside_remote"`
	ListenPort      types.Int64  `tfsdk:"listen_port"`
	RemotePublicKey types.String `tfsdk:"remote_public_key"`
	RemotePort      types.Int64  `tfsdk:"remote_port"`
	PSK             types.String `tfsdk:"psk"`
	IfID            types.Int64  `tfsdk:"if_id"`
	LocalPublicKey  types.String `tfsdk:"local_public_key"`
}

func (r *VPNResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_router_vpn_connection"
}

func (r *VPNResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	opt := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Optional: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "**PREVIEW.** A site-to-site tunnel of an `h3_router`: route-based IPsec (IKEv2, NAT-T) or WireGuard. " +
			"The remote side (address, id, prefixes, keys, inside addresses, `psk`) is changed in place; `type` and the router " +
			"replace the tunnel. Tunnels per router: 10 (`s`), 50 (`m`), 200 (`l`); up to 32 `remote_prefixes`. " +
			"The configuration of the remote site (strongSwan, MikroTik, Cisco IOS XE, FortiGate, WireGuard) is given by " +
			"`h3 router vpn site-config` or the console. A tunnel that carries a BGP peer cannot be deleted before the peer.",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{MarkdownDescription: "Tunnel ID (`vpn-…`).", Computed: true, PlanModifiers: keep},
			"project_id": common.ProjectIDAttribute("tunnel"),
			"router_id":  schema.StringAttribute{MarkdownDescription: "Router ID.", Required: true, PlanModifiers: replace},
			"name":       opt("Display name."),
			"type": schema.StringAttribute{
				MarkdownDescription: "`ipsec` or `wireguard`.", Required: true, PlanModifiers: replace,
			},
			"remote_address": opt("Public IPv4 address of the remote site. Required for `ipsec`; for `wireguard` optional (the peer may connect from anywhere)."),
			"remote_id":      opt("`ipsec`: IKE identity of the remote site (default: `remote_address`)."),
			"remote_prefixes": schema.ListAttribute{
				MarkdownDescription: "Networks behind the remote site (IPv4 CIDRs, up to 32). They must not overlap the VPC, platform " +
					"ranges or prefixes of other tunnels; the platform routes them from the VPC to the router.",
				ElementType: types.StringType, Optional: true,
			},
			"profile":       opt("`ipsec`: `modern` (AES-GCM, ECP/Curve25519; default) or `compatible` (AES-CBC/SHA2, MODP groups for older devices)."),
			"start_action":  opt("`ipsec`: `initiate` (the router connects) or `respond` (waits for the remote site)."),
			"inside_local":  opt("Router address inside the tunnel, `169.254.x.y/30` (or /29). Required for `wireguard` and for BGP."),
			"inside_remote": opt("Remote address inside the tunnel (the other address of `inside_local`); the BGP neighbour."),
			"listen_port": schema.Int64Attribute{
				MarkdownDescription: "`wireguard`: UDP port of the router, 1024 or above, unique per router. Required for `wireguard`.",
				Optional:            true,
			},
			"remote_public_key": opt("`wireguard`: public key of the remote peer (base64, 44 characters)."),
			"remote_port":       schema.Int64Attribute{MarkdownDescription: "`wireguard`: UDP port of the remote peer.", Optional: true},
			"psk": schema.StringAttribute{
				MarkdownDescription: "`ipsec`: pre-shared key, at least 20 characters. Write-only on the API side: it is never " +
					"returned (Terraform keeps the configured value in the state, marked sensitive). When omitted, the platform " +
					"generates one; read it from the site configuration. A change is applied in place.",
				Optional: true, Sensitive: true,
			},
			"if_id": schema.Int64Attribute{
				MarkdownDescription: "`ipsec`: XFRM interface id of the tunnel on the router.",
				Computed:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"local_public_key": schema.StringAttribute{
				MarkdownDescription: "`wireguard`: public key of the router (the private key stays in the platform secret store).",
				Computed:            true, PlanModifiers: keep,
			},
		},
	}
}

func (r *VPNResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *VPNResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	common.DefaultProjectID(ctx, r.client, req, resp)
}

func (r *VPNResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg VPNModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	need := func(v attrValue, name, why string) {
		if v.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Missing "+name, why)
		}
	}
	switch t := common.KnownString(cfg.Type); t {
	case "":
	case "ipsec":
		need(cfg.RemoteAddress, "remote_address", "an ipsec tunnel needs the public address of the remote site")
		for name, v := range map[string]attrValue{"listen_port": cfg.ListenPort, "remote_public_key": cfg.RemotePublicKey, "remote_port": cfg.RemotePort} {
			if !v.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Not for ipsec", name+" is a wireguard argument")
			}
		}
	case "wireguard":
		need(cfg.ListenPort, "listen_port", "a wireguard tunnel needs the UDP port of the router")
		need(cfg.RemotePublicKey, "remote_public_key", "a wireguard tunnel needs the public key of the remote peer")
		need(cfg.InsideLocal, "inside_local", "a wireguard tunnel needs the router address inside the tunnel")
		for name, v := range map[string]attrValue{"psk": cfg.PSK, "profile": cfg.Profile, "start_action": cfg.StartAction, "remote_id": cfg.RemoteID} {
			if !v.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Not for wireguard", name+" is an ipsec argument")
			}
		}
	default:
		resp.Diagnostics.AddAttributeError(path.Root("type"), "Invalid type", fmt.Sprintf("expected ipsec or wireguard, got %q", t))
	}
	if p := common.KnownString(cfg.PSK); p != "" && len(p) < 20 {
		resp.Diagnostics.AddAttributeError(path.Root("psk"), "psk too short", "the pre-shared key must be at least 20 characters")
	}
	if p := common.KnownString(cfg.Profile); p != "" && p != "modern" && p != "compatible" {
		resp.Diagnostics.AddAttributeError(path.Root("profile"), "Invalid profile", fmt.Sprintf("expected modern or compatible, got %q", p))
	}
	if a := common.KnownString(cfg.StartAction); a != "" && a != "initiate" && a != "respond" {
		resp.Diagnostics.AddAttributeError(path.Root("start_action"), "Invalid start_action", fmt.Sprintf("expected initiate or respond, got %q", a))
	}
	if p := common.KnownInt64(cfg.ListenPort); !cfg.ListenPort.IsNull() && !cfg.ListenPort.IsUnknown() && (p < 1024 || p > 65535) {
		resp.Diagnostics.AddAttributeError(path.Root("listen_port"), "Invalid listen_port", "listen_port must be between 1024 and 65535")
	}
}

// attrValue is the part of an attribute value ValidateConfig needs.
type attrValue interface{ IsNull() bool }

func (m *VPNModel) body(ctx context.Context, diags *diag.Diagnostics) VpnConnection {
	return VpnConnection{
		Name:            common.KnownString(m.Name),
		Type:            m.Type.ValueString(),
		RemoteAddress:   common.KnownString(m.RemoteAddress),
		RemoteID:        common.KnownString(m.RemoteID),
		RemotePrefixes:  toStrings(ctx, m.RemotePrefixes, diags),
		Profile:         common.KnownString(m.Profile),
		StartAction:     common.KnownString(m.StartAction),
		InsideLocal:     common.KnownString(m.InsideLocal),
		InsideRemote:    common.KnownString(m.InsideRemote),
		ListenPort:      common.KnownInt64(m.ListenPort),
		RemotePublicKey: common.KnownString(m.RemotePublicKey),
		RemotePort:      common.KnownInt64(m.RemotePort),
	}
}

func vpnPath(routerID string) string { return routerPath(routerID) + "/vpn-connections" }

func (r *VPNResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan VPNModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := plan.body(ctx, &resp.Diagnostics)
	body.PSK = common.KnownString(plan.PSK)
	if resp.Diagnostics.HasError() {
		return
	}
	var created VpnConnection
	if err := r.client.Do(ctx, "POST", vpnPath(plan.RouterID.ValueString()), q(plan.ProjectID.ValueString()), body, &created); err != nil {
		resp.Diagnostics.AddError("Error creating router tunnel", apiError(err))
		return
	}
	plan.apply(&created)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func findByID[T any](list []T, id string, idOf func(*T) string) *T {
	for i := range list {
		if idOf(&list[i]) == id {
			return &list[i]
		}
	}
	return nil
}

// readRouter returns the router of a child resource; nil (and no error) when it is gone.
func readRouter(ctx context.Context, c *client.Client, project, id string) (*Router, error) {
	rt, err := getRouter(ctx, c, project, id)
	if client.IsNotFound(err) {
		return nil, nil
	}
	return rt, err
}

func (r *VPNResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state VPNModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rt, err := readRouter(ctx, r.client, state.ProjectID.ValueString(), state.RouterID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading router", apiError(err))
		return
	}
	var v *VpnConnection
	if rt != nil {
		v = findByID(rt.VPN, state.ID.ValueString(), func(x *VpnConnection) string { return x.ID })
	}
	if v == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.apply(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *VPNResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state VPNModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := plan.body(ctx, &resp.Diagnostics)
	if !plan.PSK.Equal(state.PSK) {
		body.PSK = common.KnownString(plan.PSK) // "" keeps the current key
	}
	if resp.Diagnostics.HasError() {
		return
	}
	var updated VpnConnection
	err := r.client.Do(ctx, "PUT", vpnPath(state.RouterID.ValueString())+"/"+state.ID.ValueString(), q(state.ProjectID.ValueString()), body, &updated)
	if err != nil {
		resp.Diagnostics.AddError("Error updating router tunnel", apiError(err))
		return
	}
	plan.ID, plan.IfID, plan.LocalPublicKey = state.ID, state.IfID, state.LocalPublicKey
	plan.apply(&updated)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *VPNResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state VPNModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, "DELETE", vpnPath(state.RouterID.ValueString())+"/"+state.ID.ValueString(), q(state.ProjectID.ValueString()), nil, nil)
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Error deleting router tunnel", apiError(err))
	}
}

// ImportState: "<project_id>/<router_id>/<vpn_id>" or "<router_id>/<vpn_id>". psk is not imported.
func (r *VPNResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importChild(ctx, r.client, req, resp, "<vpn_id>")
}

func importChild(ctx context.Context, c *client.Client, req resource.ImportStateRequest, resp *resource.ImportStateResponse, what string) {
	project, ids, err := importID(c, req.ID, 2)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error()+`: expected "<project_id>/<router_id>/`+what+`"`)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), project)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("router_id"), ids[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), ids[1])...)
}

func (m *VPNModel) apply(v *VpnConnection) {
	if v.ID != "" {
		m.ID = types.StringValue(v.ID)
	}
	m.Name = keepString(m.Name, v.Name)
	m.Type = types.StringValue(v.Type)
	m.RemoteAddress = common.OptString(v.RemoteAddress)
	m.RemoteID = common.OptString(v.RemoteID)
	m.RemotePrefixes = fromStrings(m.RemotePrefixes, v.RemotePrefixes)
	m.Profile = common.OptString(v.Profile)
	m.StartAction = common.OptString(v.StartAction)
	m.InsideLocal = common.OptString(v.InsideLocal)
	m.InsideRemote = common.OptString(v.InsideRemote)
	m.ListenPort = optInt64(m.ListenPort, v.ListenPort)
	m.RemotePublicKey = common.OptString(v.RemotePublicKey)
	m.RemotePort = optInt64(m.RemotePort, v.RemotePort)
	if v.IfID != 0 || m.IfID.IsUnknown() {
		m.IfID = optInt64(types.Int64Null(), v.IfID)
	}
	if v.LocalPublicKey != "" || m.LocalPublicKey.IsUnknown() {
		m.LocalPublicKey = common.OptString(v.LocalPublicKey)
	}
}

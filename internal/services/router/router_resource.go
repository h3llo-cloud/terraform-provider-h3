package router

import (
	"context"
	"fmt"
	"time"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	routerCreateTimeout = 20 * time.Minute
	routerDeleteTimeout = 15 * time.Minute
)

var (
	_ resource.Resource                   = &RouterResource{}
	_ resource.ResourceWithConfigure      = &RouterResource{}
	_ resource.ResourceWithImportState    = &RouterResource{}
	_ resource.ResourceWithModifyPlan     = &RouterResource{}
	_ resource.ResourceWithValidateConfig = &RouterResource{}
)

// NewRouterResource is h3_router.
func NewRouterResource() resource.Resource { return &RouterResource{} }

// RouterResource manages an Advanced Router (POST/GET/DELETE /api/ovn/v1/routers).
type RouterResource struct{ client *client.Client }

// RouterModel is the state of h3_router.
type RouterModel struct {
	ID            types.String   `tfsdk:"id"`
	ProjectID     types.String   `tfsdk:"project_id"`
	VPCID         types.String   `tfsdk:"vpc_id"`
	Name          types.String   `tfsdk:"name"`
	Size          types.String   `tfsdk:"size"`
	HA            types.Bool     `tfsdk:"ha"`
	EIPID         types.String   `tfsdk:"eip_id"`
	EIPName       types.String   `tfsdk:"eip_name"`
	SubnetCIDR    types.String   `tfsdk:"subnet_cidr"`
	ASN           types.Int64    `tfsdk:"asn"`
	FIPType       types.String   `tfsdk:"fip_type"`
	PublicIP      types.String   `tfsdk:"public_ip"`
	Status        types.String   `tfsdk:"status"`
	StatusMessage types.String   `tfsdk:"status_message"`
	ActiveNode    types.String   `tfsdk:"active_node"`
	CreatedAt     types.String   `tfsdk:"created_at"`
	Stopped       types.Bool     `tfsdk:"stopped"`
	StopReason    types.String   `tfsdk:"stop_reason"`
	Timeouts      timeouts.Value `tfsdk:"timeouts"`
}

func (r *RouterResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_router"
}

func (r *RouterResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "**PREVIEW.** Advanced Router: a managed router (one VM, or an active/standby pair with `ha = true`) in a VPC " +
			"with site-to-site IPsec (IKEv2) and WireGuard tunnels (`h3_router_vpn_connection`), eBGP over the tunnels " +
			"(`h3_router_bgp_peer`), static routes (`h3_router_route`) and NAT (`h3_router_nat_rule`). The public address is a " +
			"tenant Elastic IP; it stays with the project when the router is deleted. `subnet_cidr` (/28 or larger, outside " +
			"the existing VPC networks) becomes a new network of the VPC: .1 gateway, .4/.5 router nodes, .10 the router address. " +
			"Networks behind the router are written into the VPC route table by the platform. One router per VPC. " +
			"Every argument change replaces the router (size, HA and the subnet change only by re-creation). " +
			"Apply waits until the router is `READY` (up to 20 minutes, see `timeouts`).",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{MarkdownDescription: "Router ID.", Computed: true, PlanModifiers: keep},
			"project_id": common.ProjectIDAttribute("router"),
			"vpc_id":     schema.StringAttribute{MarkdownDescription: "VPC ID.", Required: true, PlanModifiers: replace},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name: lowercase letters, digits and `-`, up to 63 characters.",
				Required:            true, PlanModifiers: replace,
			},
			"size": schema.StringAttribute{
				MarkdownDescription: "`s` (1 vCPU / 1 GiB, up to 10 tunnels, no BGP), `m` (2 vCPU / 2 GiB, 50 tunnels, BGP) or " +
					"`l` (4 vCPU / 4 GiB, 200 tunnels, BGP).",
				Required: true, PlanModifiers: replace,
			},
			"ha": schema.BoolAttribute{
				MarkdownDescription: "Active/standby pair of router VMs (VRRP). Default: `true` for `m` and `l`, `false` for `s`.",
				Optional:            true, Computed: true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"eip_id": schema.StringAttribute{
				MarkdownDescription: "ID of a free Elastic IP of the project (`h3_eip.<name>.id`, `data.h3_eips.<x>.ids[n]`). " +
					"The platform checks that it belongs to the project and is not bound (409 `EIP_ALREADY_BOUND` otherwise).",
				Required: true, PlanModifiers: replace,
			},
			"eip_name": schema.StringAttribute{
				MarkdownDescription: "Platform name of the Elastic IP (informational, read from the platform).",
				Computed:            true, PlanModifiers: keep,
			},
			"subnet_cidr": schema.StringAttribute{
				MarkdownDescription: "IPv4 CIDR of the router network, /28 or larger, e.g. `10.0.250.0/28`; must not be inside an " +
					"existing network of the VPC nor overlap platform ranges.",
				Required: true, PlanModifiers: replace,
			},
			"asn": schema.Int64Attribute{
				MarkdownDescription: "Private ASN of the router (64512–65534 or 4200000000–4294967294); required for BGP peers.",
				Optional:            true,
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"fip_type": schema.StringAttribute{
				MarkdownDescription: "`centralized` (default: no MAC flap on failover) or `distributed`.",
				Optional:            true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()},
			},
			"public_ip": schema.StringAttribute{MarkdownDescription: "Public address of the router (the Elastic IP).", Computed: true, PlanModifiers: keep},
			"status": schema.StringAttribute{
				MarkdownDescription: "`CREATING`, `READY`, `UPDATING`, `DEGRADED`, `STOPPED`, `DELETING` or `ERROR`.",
				Computed:            true,
			},
			"status_message": schema.StringAttribute{MarkdownDescription: "Platform message about the status.", Computed: true},
			"active_node":    schema.StringAttribute{MarkdownDescription: "Router VM that holds the address now.", Computed: true},
			"created_at":     schema.StringAttribute{MarkdownDescription: "Creation time (RFC 3339).", Computed: true, PlanModifiers: keep},
			"stopped": schema.BoolAttribute{
				MarkdownDescription: "The router VMs are stopped (tunnels are down; the configuration and the public IP are kept).",
				Computed:            true,
			},
			"stop_reason": schema.StringAttribute{
				MarkdownDescription: "Why the router is stopped: `user` or `financial_block` (top up the balance, then start it). Empty while running.",
				Computed:            true,
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Delete: true}),
		},
	}
}

func (r *RouterResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *RouterResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	common.DefaultProjectID(ctx, r.client, req, resp)
	if req.Plan.Raw.IsNull() {
		return
	}
	// ha not configured: the platform default of the size (on for m and l, off for s), so that a
	// size change plans the right value instead of an unknown one.
	var ha types.Bool
	var size types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("ha"), &ha)...)
	resp.Diagnostics.Append(resp.Plan.GetAttribute(ctx, path.Root("size"), &size)...)
	if resp.Diagnostics.HasError() || !ha.IsNull() || size.IsUnknown() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("ha"), defaultHA(size.ValueString()))...)
}

// defaultHA is the platform default of ha for a size (h3ovn DefaultHA).
func defaultHA(size string) bool { return size == "m" || size == "l" }

func (r *RouterResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg RouterModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if s := common.KnownString(cfg.Size); s != "" && sizes[s] == "" {
		resp.Diagnostics.AddAttributeError(path.Root("size"), "Invalid size", fmt.Sprintf("expected s, m or l, got %q", s))
	}
	if f := common.KnownString(cfg.FIPType); f != "" && f != "centralized" && f != "distributed" {
		resp.Diagnostics.AddAttributeError(path.Root("fip_type"), "Invalid fip_type", fmt.Sprintf("expected centralized or distributed, got %q", f))
	}
	if a := common.KnownInt64(cfg.ASN); a != 0 && !privateASN(a) {
		resp.Diagnostics.AddAttributeError(path.Root("asn"), "Invalid asn", fmt.Sprintf("%d is not a private ASN (64512–65534 or 4200000000–4294967294)", a))
	}
}

func privateASN(a int64) bool {
	return (a >= 64512 && a <= 65534) || (a >= 4200000000 && a <= 4294967294)
}

func (r *RouterResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan RouterModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, routerCreateTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := plan.ProjectID.ValueString()
	body := createRequest{Router: Router{
		VPCID:      plan.VPCID.ValueString(),
		Name:       plan.Name.ValueString(),
		Size:       plan.Size.ValueString(),
		HA:         plan.HA.ValueBool(),
		EIPID:      plan.EIPID.ValueString(),
		SubnetCIDR: plan.SubnetCIDR.ValueString(),
		ASN:        common.KnownInt64(plan.ASN),
		FIPType:    common.KnownString(plan.FIPType),
	}}
	var created Router
	if err := r.client.Do(ctx, "POST", routersPath, q(project), body, &created); err != nil {
		resp.Diagnostics.AddError("Error creating router", apiError(err))
		return
	}
	plan.apply(&created)
	// Saved before waiting: a router that does not become READY is tainted, not lost.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var last *Router
	err := common.WaitFor(ctx, timeout, "router "+created.ID+" to become READY", func(ctx context.Context) (bool, error) {
		rt, err := getRouter(ctx, r.client, project, created.ID)
		if err != nil {
			return false, err
		}
		last = rt
		switch phase(rt) {
		case "READY", "DEGRADED":
			return true, nil
		case "ERROR":
			return false, fmt.Errorf("router %s is in ERROR: %s", created.ID, rt.Status.Message)
		}
		return false, nil
	})
	if last != nil {
		plan.apply(last)
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error waiting for router", apiError(err))
	}
}

func phase(rt *Router) string {
	if rt.Status == nil {
		return ""
	}
	return rt.Status.Phase
}

func (r *RouterResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state RouterModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rt, err := getRouter(ctx, r.client, state.ProjectID.ValueString(), state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading router", apiError(err))
		return
	}
	state.apply(rt)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only records timeouts: every argument replaces the router.
func (r *RouterResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan RouterModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *RouterResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state RouterModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, routerDeleteTimeout)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, id := state.ProjectID.ValueString(), state.ID.ValueString()
	if err := r.client.Do(ctx, "DELETE", routerPath(id), q(project), nil, nil); err != nil {
		if client.IsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error deleting router", apiError(err))
		return
	}
	err := common.WaitFor(ctx, timeout, "router "+id+" to be deleted", func(ctx context.Context) (bool, error) {
		_, err := getRouter(ctx, r.client, project, id)
		if client.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error waiting for router deletion", apiError(err))
	}
}

// ImportState: "<project_id>/<router_id>", or "<router_id>" with the provider default project.
func (r *RouterResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, ids, err := importID(r.client, req.ID, 1)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error()+`: expected "<project_id>/<router_id>"`)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), project)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), ids[0])...)
}

func (m *RouterModel) apply(rt *Router) {
	m.ID = types.StringValue(rt.ID)
	if rt.ProjectID != "" {
		m.ProjectID = types.StringValue(rt.ProjectID)
	}
	m.VPCID = types.StringValue(rt.VPCID)
	m.Name = types.StringValue(rt.Name)
	m.Size = types.StringValue(rt.Size)
	m.HA = types.BoolValue(rt.HA)
	if rt.EIPID != "" {
		m.EIPID = types.StringValue(rt.EIPID)
	}
	m.EIPName = types.StringValue(rt.EIPName)
	m.SubnetCIDR = types.StringValue(rt.SubnetCIDR)
	m.ASN = optInt64(m.ASN, rt.ASN)
	m.FIPType = types.StringValue(rt.FIPType)
	if rt.FIPType == "" {
		m.FIPType = types.StringValue("centralized")
	}
	m.PublicIP = types.StringValue(rt.PublicIP)
	m.CreatedAt = types.StringValue(rt.CreatedAt)
	m.Stopped = types.BoolValue(rt.Stopped)
	m.StopReason = types.StringValue(rt.StopReason)
	st := rt.Status
	if st == nil {
		st = &Status{}
	}
	m.Status = types.StringValue(st.Phase)
	m.StatusMessage = types.StringValue(st.Message)
	m.ActiveNode = types.StringValue(st.ActiveNode)
}

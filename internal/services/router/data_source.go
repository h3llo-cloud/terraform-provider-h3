package router

import (
	"context"
	"strings"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource              = &RouterDataSource{}
	_ datasource.DataSourceWithConfigure = &RouterDataSource{}
)

// NewRouterDataSource is data h3_router.
func NewRouterDataSource() datasource.DataSource { return &RouterDataSource{} }

// RouterDataSource reads a router with its items and observed status.
type RouterDataSource struct{ client *client.Client }

type tunnelModel struct {
	ID       types.String `tfsdk:"id"`
	Kind     types.String `tfsdk:"kind"`
	State    types.String `tfsdk:"state"`
	BytesIn  types.Int64  `tfsdk:"bytes_in"`
	BytesOut types.Int64  `tfsdk:"bytes_out"`
}

type bgpStateModel struct {
	ID       types.String   `tfsdk:"id"`
	State    types.String   `tfsdk:"state"`
	Received []types.String `tfsdk:"received"`
}

type nodeModel struct {
	Name            types.String `tfsdk:"name"`
	HAState         types.String `tfsdk:"ha_state"`
	AppliedRevision types.Int64  `tfsdk:"applied_revision"`
	Reachable       types.Bool   `tfsdk:"reachable"`
	Error           types.String `tfsdk:"error"`
}

type vpnDataModel struct {
	ID             types.String   `tfsdk:"id"`
	Name           types.String   `tfsdk:"name"`
	Type           types.String   `tfsdk:"type"`
	RemoteAddress  types.String   `tfsdk:"remote_address"`
	RemotePrefixes []types.String `tfsdk:"remote_prefixes"`
	InsideLocal    types.String   `tfsdk:"inside_local"`
	InsideRemote   types.String   `tfsdk:"inside_remote"`
	ListenPort     types.Int64    `tfsdk:"listen_port"`
	LocalPublicKey types.String   `tfsdk:"local_public_key"`
}

// RouterDataModel is the state of data h3_router.
type RouterDataModel struct {
	ID              types.String    `tfsdk:"id"`
	ProjectID       types.String    `tfsdk:"project_id"`
	Name            types.String    `tfsdk:"name"`
	VPCID           types.String    `tfsdk:"vpc_id"`
	Size            types.String    `tfsdk:"size"`
	HA              types.Bool      `tfsdk:"ha"`
	EIPID           types.String    `tfsdk:"eip_id"`
	EIPName         types.String    `tfsdk:"eip_name"`
	PublicIP        types.String    `tfsdk:"public_ip"`
	SubnetCIDR      types.String    `tfsdk:"subnet_cidr"`
	ASN             types.Int64     `tfsdk:"asn"`
	FIPType         types.String    `tfsdk:"fip_type"`
	Stopped         types.Bool      `tfsdk:"stopped"`
	StopReason      types.String    `tfsdk:"stop_reason"`
	Status          types.String    `tfsdk:"status"`
	StatusMessage   types.String    `tfsdk:"status_message"`
	ActiveNode      types.String    `tfsdk:"active_node"`
	Revision        types.Int64     `tfsdk:"revision"`
	AppliedRevision types.Int64     `tfsdk:"applied_revision"`
	ImageVersion    types.String    `tfsdk:"image_version"`
	Nodes           []nodeModel     `tfsdk:"nodes"`
	VPN             []vpnDataModel  `tfsdk:"vpn_connections"`
	Tunnels         []tunnelModel   `tfsdk:"tunnels"`
	BGP             []bgpStateModel `tfsdk:"bgp"`
}

func (d *RouterDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_router"
}

func (d *RouterDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	num := func(desc string) schema.Int64Attribute {
		return schema.Int64Attribute{MarkdownDescription: desc, Computed: true}
	}
	strs := func(desc string) schema.ListAttribute {
		return schema.ListAttribute{MarkdownDescription: desc, Computed: true, ElementType: types.StringType}
	}
	nested := func(desc string, attrs map[string]schema.Attribute) schema.ListNestedAttribute {
		return schema.ListNestedAttribute{MarkdownDescription: desc, Computed: true,
			NestedObject: schema.NestedAttributeObject{Attributes: attrs}}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "**PREVIEW.** Looks up an Advanced Router by `id`, or by `name` in the project, with its observed " +
			"state: phase, router VMs, tunnels with traffic counters and BGP sessions with the received prefixes.",
		Attributes: map[string]schema.Attribute{
			"id":               schema.StringAttribute{MarkdownDescription: "Router ID.", Optional: true, Computed: true},
			"project_id":       schema.StringAttribute{MarkdownDescription: "Project ID; the provider default when omitted.", Optional: true, Computed: true},
			"name":             schema.StringAttribute{MarkdownDescription: "Router name (lookup when `id` is not set).", Optional: true, Computed: true},
			"vpc_id":           str("VPC ID."),
			"size":             str("`s`, `m` or `l`."),
			"ha":               schema.BoolAttribute{MarkdownDescription: "Active/standby pair.", Computed: true},
			"eip_id":           str("ID of the Elastic IP (`h3_eip.<name>.id`)."),
			"eip_name":         str("Platform name of the Elastic IP."),
			"public_ip":        str("Public address."),
			"subnet_cidr":      str("Router network."),
			"asn":              num("Router ASN (0 without BGP)."),
			"fip_type":         str("`centralized` or `distributed`."),
			"stopped":          schema.BoolAttribute{MarkdownDescription: "The router VMs are stopped.", Computed: true},
			"stop_reason":      str("`user` or `financial_block` while stopped, empty otherwise."),
			"status":           str("`CREATING`, `READY`, `UPDATING`, `DEGRADED`, `STOPPED`, `DELETING` or `ERROR`."),
			"status_message":   str("Platform message about the status."),
			"active_node":      str("Router VM that holds the address now."),
			"revision":         num("Revision of the router configuration."),
			"applied_revision": num("Revision applied on the router VMs (equals `revision` when in sync)."),
			"image_version":    str("Router image version."),
			"nodes": nested("Router VMs.", map[string]schema.Attribute{
				"name":             str("VM name."),
				"ha_state":         str("`MASTER`, `BACKUP` or `FAULT`."),
				"applied_revision": num("Applied revision."),
				"reachable":        schema.BoolAttribute{MarkdownDescription: "The controller reaches the agent.", Computed: true},
				"error":            str("Last error of the node."),
			}),
			"vpn_connections": nested("Tunnels (secrets are never returned).", map[string]schema.Attribute{
				"id":               str("Tunnel ID."),
				"name":             str("Name."),
				"type":             str("`ipsec` or `wireguard`."),
				"remote_address":   str("Remote public address."),
				"remote_prefixes":  strs("Networks behind the remote site."),
				"inside_local":     str("Router address inside the tunnel."),
				"inside_remote":    str("Remote address inside the tunnel."),
				"listen_port":      num("WireGuard port of the router."),
				"local_public_key": str("WireGuard public key of the router."),
			}),
			"tunnels": nested("Observed tunnel state.", map[string]schema.Attribute{
				"id":        str("Tunnel ID."),
				"kind":      str("`ipsec` or `wireguard`."),
				"state":     str("`up`, `down` or `connecting`."),
				"bytes_in":  num("Bytes received from the remote site."),
				"bytes_out": num("Bytes sent to the remote site."),
			}),
			"bgp": nested("Observed BGP sessions.", map[string]schema.Attribute{
				"id":       str("BGP peer ID."),
				"state":    str("Session state (`Established`, `Active`, `Idle`, ...)."),
				"received": strs("Prefixes accepted from the peer."),
			}),
		},
	}
}

func (d *RouterDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *RouterDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg RouterDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, ok := common.DataSourceProjectID(d.client, cfg.ProjectID, resp)
	if !ok {
		return
	}
	id, name := common.KnownString(cfg.ID), common.KnownString(cfg.Name)
	var rt *Router
	switch {
	case id != "":
		r, err := getRouter(ctx, d.client, project, id)
		if err != nil {
			resp.Diagnostics.AddError("Error reading router", apiError(err))
			return
		}
		rt = r
	case name != "":
		list, err := listRouters(ctx, d.client, project)
		if err != nil {
			resp.Diagnostics.AddError("Error listing routers", apiError(err))
			return
		}
		for i := range list {
			if strings.EqualFold(list[i].Name, name) {
				rt = &list[i]
			}
		}
		if rt == nil {
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Router not found", "no router named "+name+" in project "+project)
			return
		}
	default:
		resp.Diagnostics.AddError("Missing router", "Set id or name.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, dataModel(project, rt))...)
}

func strList(v []string) []types.String {
	out := make([]types.String, 0, len(v))
	for _, s := range v {
		out = append(out, types.StringValue(s))
	}
	return out
}

func dataModel(project string, rt *Router) *RouterDataModel {
	st := rt.Status
	if st == nil {
		st = &Status{}
	}
	m := &RouterDataModel{
		ID: types.StringValue(rt.ID), ProjectID: types.StringValue(project), Name: types.StringValue(rt.Name),
		VPCID: types.StringValue(rt.VPCID), Size: types.StringValue(rt.Size), HA: types.BoolValue(rt.HA),
		EIPID: types.StringValue(rt.EIPID), EIPName: types.StringValue(rt.EIPName), PublicIP: types.StringValue(rt.PublicIP), SubnetCIDR: types.StringValue(rt.SubnetCIDR),
		ASN: types.Int64Value(rt.ASN), FIPType: types.StringValue(orDefault(rt.FIPType, "centralized")),
		Stopped: types.BoolValue(rt.Stopped), StopReason: types.StringValue(rt.StopReason),
		Status: types.StringValue(st.Phase), StatusMessage: types.StringValue(st.Message), ActiveNode: types.StringValue(st.ActiveNode),
		Revision: types.Int64Value(rt.Revision), AppliedRevision: types.Int64Value(st.AppliedRevision), ImageVersion: types.StringValue(st.ImageVersion),
		Nodes: []nodeModel{}, VPN: []vpnDataModel{}, Tunnels: []tunnelModel{}, BGP: []bgpStateModel{},
	}
	for _, n := range st.Nodes {
		m.Nodes = append(m.Nodes, nodeModel{Name: types.StringValue(n.Name), HAState: types.StringValue(n.HAState),
			AppliedRevision: types.Int64Value(n.AppliedRevision), Reachable: types.BoolValue(n.Reachable), Error: types.StringValue(n.Error)})
	}
	for _, v := range rt.VPN {
		m.VPN = append(m.VPN, vpnDataModel{ID: types.StringValue(v.ID), Name: types.StringValue(v.Name), Type: types.StringValue(v.Type),
			RemoteAddress: types.StringValue(v.RemoteAddress), RemotePrefixes: strList(v.RemotePrefixes),
			InsideLocal: types.StringValue(v.InsideLocal), InsideRemote: types.StringValue(v.InsideRemote),
			ListenPort: types.Int64Value(v.ListenPort), LocalPublicKey: types.StringValue(v.LocalPublicKey)})
	}
	for _, t := range st.Tunnels {
		m.Tunnels = append(m.Tunnels, tunnelModel{ID: types.StringValue(t.ID), Kind: types.StringValue(t.Kind), State: types.StringValue(t.State),
			BytesIn: types.Int64Value(t.BytesIn), BytesOut: types.Int64Value(t.BytesOut)})
	}
	for _, b := range st.BGP {
		m.BGP = append(m.BGP, bgpStateModel{ID: types.StringValue(b.ID), State: types.StringValue(b.State), Received: strList(b.Received)})
	}
	return m
}

func orDefault(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

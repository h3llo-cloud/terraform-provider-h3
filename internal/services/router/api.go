// Package router holds the Advanced Router resources (PREVIEW): h3_router, its tunnels, BGP peers,
// static routes, NAT rules and data h3_router. API: h3ovn /api/ovn/v1/routers (snake_case both ways,
// the project in ?projectId=, errors {"code","message"}), behind H3OVN_ROUTERS on the platform.
package router

import (
	"context"
	"fmt"
	"strings"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const routersPath = "/api/ovn/v1/routers"

// Sizes of the router VM (vCPU / GiB) and their tunnel limits; BGP on m and l only.
var sizes = map[string]string{"s": "1 vCPU / 1 GiB, 10 tunnels, no BGP", "m": "2 vCPU / 2 GiB, 50 tunnels, BGP", "l": "4 vCPU / 4 GiB, 200 tunnels, BGP"}

// Router is the router spec as h3ovn returns it (secrets are never returned).
type Router struct {
	ID         string          `json:"id"`
	ProjectID  string          `json:"project_id,omitempty"`
	VPCID      string          `json:"vpc_id"`
	Name       string          `json:"name"`
	Size       string          `json:"size"`
	HA         bool            `json:"ha"`
	EIPID      string          `json:"eip_id,omitempty"`   // h3ovn EIP id: the create input
	EIPName    string          `json:"eip_name,omitempty"` // platform name of the EIP, read-only
	PublicIP   string          `json:"public_ip,omitempty"`
	SubnetCIDR string          `json:"subnet_cidr"`
	ASN        int64           `json:"asn,omitempty"`
	FIPType    string          `json:"fip_type,omitempty"`
	VPN        []VpnConnection `json:"vpn_connections,omitempty"`
	BGP        []BgpPeer       `json:"bgp_peers,omitempty"`
	Routes     []Route         `json:"routes,omitempty"`
	NAT        []NatRule       `json:"nat_rules,omitempty"`
	Revision   int64           `json:"revision,omitempty"`
	CreatedAt  string          `json:"created_at,omitempty"`
	Stopped    bool            `json:"stopped,omitempty"`
	StopReason string          `json:"stop_reason,omitempty"` // "user" or "financial_block"
	Status     *Status         `json:"status,omitempty"`
}

// VpnConnection is an IPsec (IKEv2) or WireGuard tunnel. PSK is only sent, never returned.
type VpnConnection struct {
	ID              string   `json:"id,omitempty"`
	Name            string   `json:"name,omitempty"`
	Type            string   `json:"type"`
	RemoteAddress   string   `json:"remote_address,omitempty"`
	RemoteID        string   `json:"remote_id,omitempty"`
	RemotePrefixes  []string `json:"remote_prefixes,omitempty"`
	Profile         string   `json:"profile,omitempty"`
	StartAction     string   `json:"start_action,omitempty"`
	InsideLocal     string   `json:"inside_local,omitempty"`
	InsideRemote    string   `json:"inside_remote,omitempty"`
	IfID            int64    `json:"if_id,omitempty"`
	ListenPort      int64    `json:"listen_port,omitempty"`
	LocalPublicKey  string   `json:"local_public_key,omitempty"`
	RemotePublicKey string   `json:"remote_public_key,omitempty"`
	RemotePort      int64    `json:"remote_port,omitempty"`
	PSK             string   `json:"psk,omitempty"`
}

// BgpPeer is an eBGP session over a tunnel. Password is only sent.
type BgpPeer struct {
	ID              string   `json:"id,omitempty"`
	VpnConnectionID string   `json:"vpn_connection_id"`
	RemoteASN       int64    `json:"remote_asn"`
	Address         string   `json:"address,omitempty"`
	AcceptPrefixes  []string `json:"accept_prefixes,omitempty"`
	MaxPrefixes     int64    `json:"max_prefixes,omitempty"`
	BFD             bool     `json:"bfd,omitempty"`
	PasswordSet     bool     `json:"password_set,omitempty"`
	Password        string   `json:"password,omitempty"`
}

// Route is a static route into a tunnel.
type Route struct {
	ID              string `json:"id,omitempty"`
	Destination     string `json:"destination"`
	VpnConnectionID string `json:"vpn_connection_id"`
}

// NatRule is a SNAT or DNAT rule of the router.
type NatRule struct {
	ID               string `json:"id,omitempty"`
	Kind             string `json:"kind"`
	Protocol         string `json:"protocol,omitempty"`
	MatchSource      string `json:"match_source,omitempty"`
	MatchDestination string `json:"match_destination,omitempty"`
	MatchPort        int64  `json:"match_port,omitempty"`
	TranslateAddress string `json:"translate_address"`
	TranslatePort    int64  `json:"translate_port,omitempty"`
	VpnConnectionID  string `json:"vpn_connection_id,omitempty"`
}

// Status is the observed state of a router.
type Status struct {
	Phase           string       `json:"phase"`
	Message         string       `json:"message,omitempty"`
	ActiveNode      string       `json:"active_node,omitempty"`
	AppliedRevision int64        `json:"applied_revision"`
	ImageVersion    string       `json:"image_version,omitempty"`
	Nodes           []NodeStatus `json:"nodes,omitempty"`
	Tunnels         []TunnelView `json:"tunnels,omitempty"`
	BGP             []BgpView    `json:"bgp,omitempty"`
	UpdatedAt       string       `json:"updated_at,omitempty"`
}

// NodeStatus is one router VM.
type NodeStatus struct {
	Name            string `json:"name"`
	HAState         string `json:"ha_state"`
	AppliedRevision int64  `json:"applied_revision"`
	Reachable       bool   `json:"reachable"`
	Error           string `json:"error,omitempty"`
}

// TunnelView is the state of a tunnel with its counters.
type TunnelView struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	BytesIn  int64  `json:"bytes_in"`
	BytesOut int64  `json:"bytes_out"`
}

// BgpView is the state of a BGP session and the prefixes it accepted.
type BgpView struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Received []string `json:"received,omitempty"`
}

// createRequest is POST /routers: the router plus secrets of inline tunnels (not used by Terraform).
type createRequest struct {
	Router
	PSK map[string]string `json:"psk,omitempty"`
}

func q(projectID string) map[string]string { return map[string]string{"projectId": projectID} }

func routerPath(id string) string { return routersPath + "/" + id }

// getRouter returns the router with its status (404 ROUTER_NOT_FOUND is a client.IsNotFound error).
func getRouter(ctx context.Context, c *client.Client, projectID, id string) (*Router, error) {
	var r Router
	if err := c.Do(ctx, "GET", routerPath(id), q(projectID), nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func listRouters(ctx context.Context, c *client.Client, projectID string) ([]Router, error) {
	var out struct {
		Routers []Router `json:"routers"`
	}
	if err := c.Do(ctx, "GET", routersPath, q(projectID), nil, &out); err != nil {
		return nil, err
	}
	return out.Routers, nil
}

// apiError renders an API error with its code (ROUTER_INVALID, ROUTERS_DISABLED, ...) and message.
func apiError(err error) string {
	if h, ok := client.AsHTTPError(err); ok {
		code, detail := h.Code(), h.Detail()
		msg := detail
		if code != "" && !strings.Contains(detail, code) {
			msg = code + ": " + detail
		}
		if code == "ROUTERS_DISABLED" {
			msg += " (Advanced Router is a PREVIEW feature: ask support to enable it for the project)"
		}
		return fmt.Sprintf("HTTP %d: %s", h.StatusCode, msg)
	}
	return err.Error()
}

// importID parses "<project_id>/<router_id>[/<item_id>]" or the same without the project
// (then the provider default project).
func importID(c *client.Client, raw string, parts int) (project string, ids []string, err error) {
	s := strings.Split(raw, "/")
	switch {
	case len(s) == parts+1:
		project, ids = s[0], s[1:]
	case len(s) == parts && c != nil && c.ProjectID() != "":
		project, ids = c.ProjectID(), s
	default:
		return "", nil, fmt.Errorf("unexpected import id %q", raw)
	}
	for _, x := range append([]string{project}, ids...) {
		if x == "" {
			return "", nil, fmt.Errorf("unexpected import id %q", raw)
		}
	}
	return project, ids, nil
}

// toStrings returns the known elements of a list of strings (nil for null/unknown).
func toStrings(ctx context.Context, l types.List, diags *diag.Diagnostics) []string {
	if l.IsNull() || l.IsUnknown() {
		return nil
	}
	var out []string
	diags.Append(l.ElementsAs(ctx, &out, false)...)
	return out
}

// fromStrings maps an API list to state: null when empty and the prior value is null.
func fromStrings(prior types.List, v []string) types.List {
	if len(v) == 0 && (prior.IsNull() || prior.IsUnknown()) {
		return types.ListNull(types.StringType)
	}
	elems := make([]attr.Value, 0, len(v))
	for _, s := range v {
		elems = append(elems, types.StringValue(s))
	}
	return types.ListValueMust(types.StringType, elems)
}

// optInt64 maps 0 to null unless the prior value was set.
func optInt64(prior types.Int64, v int64) types.Int64 {
	if v == 0 && (prior.IsNull() || prior.IsUnknown()) {
		return types.Int64Null()
	}
	return types.Int64Value(v)
}

// keepString maps "" to null unless the prior value was set ("" from a server that omits it).
func keepString(prior types.String, v string) types.String {
	if v == "" && !prior.IsNull() && !prior.IsUnknown() {
		return prior
	}
	return common.OptString(v)
}

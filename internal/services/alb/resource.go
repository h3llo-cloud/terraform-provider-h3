package alb

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &ALBResource{}
	_ resource.ResourceWithConfigure      = &ALBResource{}
	_ resource.ResourceWithImportState    = &ALBResource{}
	_ resource.ResourceWithValidateConfig = &ALBResource{}
	_ resource.ResourceWithModifyPlan     = &ALBResource{}
)

// Timeouts; tests shorten them.
var (
	createTimeout = 15 * time.Minute
	updateTimeout = 15 * time.Minute
	deleteTimeout = 10 * time.Minute
)

func NewALBResource() resource.Resource { return &ALBResource{} }

type ALBResource struct{ client *client.Client }

func (r *ALBResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_alb"
}

func optInt(desc string, def int64) schema.Int64Attribute {
	return schema.Int64Attribute{MarkdownDescription: desc, Optional: true, Computed: true, Default: int64default.StaticInt64(def)}
}

func optStrDef(desc, def string) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: desc, Optional: true, Computed: true, Default: stringdefault.StaticString(def)}
}

func (r *ALBResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages an application load balancer (LB Advanced, L7, HAProxy): HTTP/HTTPS/TCP listeners, routing " +
			"rules by host and path, pools of private backends with health checks, and L7 protection — WAF on OWASP CRS 4, " +
			"access rules and rate limits. Import ID: `<project_id>/<id>`.\n\n" +
			"Listeners, pools, `size`, `source_ranges`, `waf`, `access_rule` and `rate_limit` change in place (the engine " +
			"reloads its configuration without dropping connections; a size change rolls the engine pods one by one). `name`, " +
			"`project_id`, `eip_id` and `white_ip` replace the load balancer.\n\n" +
			"**WAF (PREVIEW).** `waf` inspects HTTP(S) requests with OWASP CRS 4 (paranoia 1–2). Start with `mode = \"detection\"` " +
			"(log only), look at the matched rules, add `exclusion` blocks for false positives, then switch to `blocking`. " +
			"WAF needs size `S` or larger; while it is in PREVIEW it is free until the price is announced. `access_rule` and " +
			"`rate_limit` are included in the price of the load balancer. Rules by `countries` need GeoIP support on the " +
			"platform; without it the API answers 400.\n\n" +
			"**Волна W1 (PREVIEW).** Свои правила `custom_rule` с условием на JSON (`condition_json`: дерево and/or/not до 4 " +
			"уровней по IP, стране, AS, методу, host, path, query, заголовкам, cookie, телу, JA4 и меткам), именованные списки " +
			"`list`, режим `count` для правил и лимитов, группы управляемых правил (`waf.managed_group`), версия набора правил " +
			"(`waf.ruleset_version`, каталог — data source `h3_waf_catalog`), ключи и бан у `rate_limit` (счётчик общий на " +
			"все поды ALB), переиспользуемые профили `h3_waf_profile` (`waf_profile_id`). Платформа включает W1 по проектам; " +
			"без него API отвечает 400. Сопоставление по стране и AS: " + GeoAttribution + ".",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{MarkdownDescription: "Load balancer ID.", Computed: true, PlanModifiers: keep},
			"project_id": common.ProjectIDAttribute("load balancer"),
			"name": schema.StringAttribute{MarkdownDescription: "Name: DNS label, 1-63 lowercase letters, digits and `-`, starting with a letter.",
				Required: true, PlanModifiers: replace},
			"size": schema.StringAttribute{
				MarkdownDescription: "Size: `dev` (1 engine pod, no HA), `S`, `M`, `L`, `XL` (default `S`). Changed in place.",
				Optional:            true, Computed: true, Default: stringdefault.StaticString("S"),
				Validators: []validator.String{oneOf("dev", "S", "M", "L", "XL")},
			},
			"eip_id": schema.StringAttribute{
				MarkdownDescription: "ID of a free Elastic IP of the project for the public address (`h3_eip.<name>.id`); without it a new " +
					"EIP is allocated and exported here. Changing it replaces the load balancer.",
				Optional: true, Computed: true, Validators: []validator.String{common.UUIDValidator()},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			},
			"white_ip": schema.BoolAttribute{
				MarkdownDescription: "Public load balancer (default `true`). `false`: internal, reachable only inside the VPC at `vpc_ip`, no EIP. Changing it replaces the load balancer.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(true),
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"release_eip_on_destroy": schema.BoolAttribute{
				MarkdownDescription: "Delete the Elastic IP together with the load balancer (default `false`: the EIP stays in the project).",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(false),
			},
			"source_ranges": schema.ListAttribute{
				MarkdownDescription: "Client IPv4 CIDRs allowed on every listener (up to 100); empty = everyone.",
				ElementType:         types.StringType, Optional: true,
			},
			"status":   schema.StringAttribute{MarkdownDescription: "`CREATING`, `RUNNING`, `UPDATING`, `DELETING` or `FAILED`.", Computed: true},
			"endpoint": schema.StringAttribute{MarkdownDescription: "Address the load balancer answers on.", Computed: true, PlanModifiers: keep},
			"vpc_ip":   schema.StringAttribute{MarkdownDescription: "Address inside the VPC (internal load balancers).", Computed: true, PlanModifiers: keep},
			"waf_profile_id": schema.StringAttribute{
				MarkdownDescription: "ID профиля защиты `h3_waf_profile` этого проекта (волна W1). Профиль заменяет встроенные блоки " +
					"`waf`, `access_rule`, `custom_rule`, `rate_limit` и `list`, поэтому вместе с ними его задать нельзя. " +
					"Удаление атрибута отвязывает профиль. Меняется без пересоздания.",
				Optional: true, Validators: []validator.String{common.UUIDValidator()},
			},
		},
		Blocks: withProtectionBlocks(map[string]schema.Block{
			"listener": schema.ListNestedBlock{
				MarkdownDescription: "Frontend ports (at least one; the size limits the number).",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"protocol": schema.StringAttribute{MarkdownDescription: "`http`, `https` or `tcp`.", Required: true,
							Validators: []validator.String{oneOf("http", "https", "tcp")}},
						"port":         schema.Int64Attribute{MarkdownDescription: "Port, 1-65535 (8404 and 8405 are reserved).", Required: true},
						"default_pool": schema.StringAttribute{MarkdownDescription: "Pool for requests no rule matched (required for `tcp`).", Optional: true},
						"certificate_ids": schema.ListAttribute{MarkdownDescription: "Certificates of the project for an `https` listener (SNI).",
							ElementType: types.StringType, Optional: true},
						"redirect_to_https": schema.BoolAttribute{MarkdownDescription: "`http` only: answer 301 to https (default `false`).",
							Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
						"client_timeout": optInt("Idle timeout of client connections, seconds (0 = 60).", 0),
					},
					Blocks: map[string]schema.Block{
						"rule": schema.ListNestedBlock{
							MarkdownDescription: "Routing rules of an `http`/`https` listener, first match wins.",
							NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
								"host":        schema.StringAttribute{MarkdownDescription: "Host, optionally `*.example.com`.", Optional: true},
								"path_prefix": schema.StringAttribute{MarkdownDescription: "Path prefix, e.g. `/api`.", Optional: true},
								"pool":        schema.StringAttribute{MarkdownDescription: "Target pool (an http pool).", Required: true},
							}},
						},
					},
				},
			},
			"pool": schema.ListNestedBlock{
				MarkdownDescription: "Backend pools (1-32).",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"name":            schema.StringAttribute{MarkdownDescription: "Pool name (DNS label).", Required: true},
						"algorithm":       optStrDef("`round_robin` (default), `least_connections` or `source_ip`.", "round_robin"),
						"protocol":        optStrDef("`http` (default) or `tcp`.", "http"),
						"proxy_protocol":  schema.StringAttribute{MarkdownDescription: "PROXY protocol to the members: `v1` or `v2`.", Optional: true},
						"sticky_cookie":   schema.StringAttribute{MarkdownDescription: "Session affinity cookie name (http pools).", Optional: true},
						"connect_timeout": optInt("Connect timeout, seconds (0 = 5).", 0),
						"server_timeout":  optInt("Server timeout, seconds (0 = 60).", 0),
					},
					Blocks: map[string]schema.Block{
						"member": schema.ListNestedBlock{
							MarkdownDescription: "Members (1-64): private addresses in the project VPC.",
							NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
								"ip":     schema.StringAttribute{MarkdownDescription: "Private IPv4 address.", Required: true},
								"port":   schema.Int64Attribute{MarkdownDescription: "Port.", Required: true},
								"weight": optInt("Weight 0-256 (default 100).", 100),
							}},
						},
						"health_check": schema.ListNestedBlock{
							MarkdownDescription: "Health check (at most one).",
							NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
								"type": optStrDef("`tcp` (default) or `http`.", "tcp"),
								"path": schema.StringAttribute{MarkdownDescription: "HTTP path (default `/`).", Optional: true, Computed: true},
								"expected_status": schema.StringAttribute{MarkdownDescription: "Expected status, e.g. `200` or `200-399` (default).",
									Optional: true, Computed: true},
								"interval": optInt("Interval, seconds (default 5).", 5),
								"timeout":  optInt("Timeout, seconds (default 2).", 2),
								"rise":     optInt("Successes to mark up (default 2).", 2),
								"fall":     optInt("Failures to mark down (default 3).", 3),
							}},
						},
					},
				},
			},
		}),
	}
}

func (r *ALBResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

var nameRe = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

// ValidateConfig mirrors the h3lb validation of what is known at plan time.
func (r *ALBResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg ALBModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	d := &resp.Diagnostics
	if v := str(cfg.Name); v != "" && !nameRe.MatchString(v) {
		d.AddAttributeError(path.Root("name"), "Invalid name", fmt.Sprintf("must be a DNS label starting with a letter, got %q", v))
	}
	if len(cfg.Listeners) == 0 {
		d.AddAttributeError(path.Root("listener"), "Missing listener", "at least one listener block is required")
	}
	if n := len(cfg.Pools); n == 0 || n > 32 {
		d.AddAttributeError(path.Root("pool"), "Invalid pools", fmt.Sprintf("1 to 32 pool blocks required, got %d", n))
	}
	if !cfg.WhiteIP.IsNull() && !cfg.WhiteIP.IsUnknown() && !cfg.WhiteIP.ValueBool() && str(cfg.EIPID) != "" {
		d.AddAttributeError(path.Root("eip_id"), "eip_id requires white_ip", "an internal load balancer has no EIP")
	}
	for i, p := range cfg.Pools {
		if len(p.HealthCheck) > 1 {
			d.AddAttributeError(path.Root("pool").AtListIndex(i).AtName("health_check"), "Too many health checks", "at most one health_check block")
		}
		if n := len(p.Members); n == 0 || n > 64 {
			d.AddAttributeError(path.Root("pool").AtListIndex(i).AtName("member"), "Invalid members", fmt.Sprintf("1 to 64 member blocks required, got %d", n))
		}
	}
	prot := cfg.protection()
	prot.validate(ctx, str(cfg.Size), d)
	if str(cfg.WAFProfileID) != "" && !prot.empty() {
		d.AddAttributeError(path.Root("waf_profile_id"), "Conflicting protection",
			"waf_profile_id заменяет встроенные waf, access_rule, custom_rule, rate_limit и list: уберите их или профиль")
	}
}

// ModifyPlan fills project_id from the provider default.
func (r *ALBResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	common.DefaultProjectID(ctx, r.client, req, resp)
	keepStateWhenNoChange(req, resp)
}

func (r *ALBResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan ALBModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := plan.createRequest(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var created apiLB
	if err := r.client.Do(ctx, "POST", apiBase, nil, body, &created); err != nil {
		resp.Diagnostics.AddError("Error creating load balancer", err.Error())
		return
	}
	if created.ID == "" {
		resp.Diagnostics.AddError("Error creating load balancer", "the API response has no id")
		return
	}
	// Track it right away: if it never becomes RUNNING it stays in state (tainted).
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), created.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), plan.ProjectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), plan.Name)...)
	last, err := r.waitRunning(ctx, created.ID, createTimeout)
	if err != nil {
		resp.Diagnostics.AddError("Error waiting for load balancer", "Created but not RUNNING (it stays in state and is replaced on the next apply): "+err.Error())
		return
	}
	resp.Diagnostics.Append(plan.applyAPI(ctx, last)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ALBResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ALBModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lb, err := r.get(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading load balancer", err.Error())
		return
	}
	if lb.Status == "DELETING" {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(state.applyAPI(ctx, lb)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ALBResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state ALBModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	body := plan.updateRequest(ctx, &state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Do(ctx, "PUT", apiBase+"/"+id, nil, body, nil); err != nil {
		resp.Diagnostics.AddError("Error updating load balancer", err.Error())
		return
	}
	last, err := r.waitRunning(ctx, id, updateTimeout)
	if err != nil {
		resp.Diagnostics.AddError("Error waiting for load balancer", "The change was accepted but the load balancer is not RUNNING: "+err.Error())
		return
	}
	resp.Diagnostics.Append(plan.applyAPI(ctx, last)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ALBResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state ALBModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	var query map[string]string
	if state.ReleaseEIP.ValueBool() {
		query = map[string]string{"releaseEip": "true"}
	}
	if err := r.client.Do(ctx, "DELETE", apiBase+"/"+id, query, nil, nil); err != nil {
		if client.IsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error deleting load balancer", err.Error())
		return
	}
	err := common.WaitFor(ctx, deleteTimeout, "load balancer "+id+" to be deleted", func(ctx context.Context) (bool, error) {
		_, err := r.get(ctx, id)
		if client.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	if err != nil {
		resp.Diagnostics.AddError("Error waiting for load balancer deletion", err.Error())
	}
}

// ImportState takes "<project_id>/<id>".
func (r *ALBResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, id, err := common.ImportProjectScoped(req.ID, "<alb_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), project)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

func (r *ALBResource) get(ctx context.Context, id string) (*apiLB, error) {
	var lb apiLB
	if err := r.client.Do(ctx, "GET", apiBase+"/"+id, nil, nil, &lb); err != nil {
		return nil, err
	}
	return &lb, nil
}

// waitRunning polls until the load balancer is RUNNING; FAILED stops with its code.
func (r *ALBResource) waitRunning(ctx context.Context, id string, timeout time.Duration) (*apiLB, error) {
	var last *apiLB
	err := common.WaitFor(ctx, timeout, "load balancer "+id+" to become RUNNING", func(ctx context.Context) (bool, error) {
		lb, err := r.get(ctx, id)
		if err != nil {
			return false, err
		}
		last = lb
		switch lb.Status {
		case "RUNNING":
			return true, nil
		case "FAILED":
			return false, fmt.Errorf("load balancer entered FAILED state (%s: %s)", lb.ErrorCode, lb.StatusMessage)
		}
		return false, nil
	})
	return last, err
}

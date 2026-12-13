package alb

import (
	"context"
	"fmt"
	"strings"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const profileBase = "/api/loadbalancers/v1/waf-profiles"

var (
	_ resource.Resource                   = &WAFProfileResource{}
	_ resource.ResourceWithConfigure      = &WAFProfileResource{}
	_ resource.ResourceWithImportState    = &WAFProfileResource{}
	_ resource.ResourceWithValidateConfig = &WAFProfileResource{}
	_ resource.ResourceWithModifyPlan     = &WAFProfileResource{}
)

// apiProfile is a WAF profile of h3lb (internal/advanced/wafprofile.go).
type apiProfile struct {
	ID          string `json:"id"`
	ProjectID   string `json:"projectId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	apiProtection
	UsedBy []string `json:"usedBy"`
}

// profileRequest is POST (projectId set) and PUT (a full replacement) of a profile.
type profileRequest struct {
	ProjectID   string `json:"projectId,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	apiProtection
}

// profileUpdateAnswer: PUT answers the profile, or 202 {profile, error} when the profile is
// saved but some load balancers using it did not take the new configuration.
type profileUpdateAnswer struct {
	apiProfile
	Profile *apiProfile `json:"profile"`
	Error   string      `json:"error"`
}

type WAFProfileModel struct {
	ID          types.String      `tfsdk:"id"`
	ProjectID   types.String      `tfsdk:"project_id"`
	Name        types.String      `tfsdk:"name"`
	Description types.String      `tfsdk:"description"`
	UsedBy      types.List        `tfsdk:"used_by"`
	WAF         []WAFModel        `tfsdk:"waf"`
	AccessRules []AccessRuleModel `tfsdk:"access_rule"`
	CustomRules []CustomRuleModel `tfsdk:"custom_rule"`
	RateLimits  []RateLimitModel  `tfsdk:"rate_limit"`
	Lists       []ListModel       `tfsdk:"list"`
}

func (m *WAFProfileModel) protection() ProtectionModel {
	return ProtectionModel{WAF: m.WAF, AccessRules: m.AccessRules, CustomRules: m.CustomRules, RateLimits: m.RateLimits, Lists: m.Lists}
}

func (m *WAFProfileModel) request(ctx context.Context, withProject bool, d *diag.Diagnostics) profileRequest {
	p := m.protection()
	req := profileRequest{Name: str(m.Name), Description: str(m.Description), apiProtection: p.expand(ctx, d)}
	if withProject {
		req.ProjectID = str(m.ProjectID)
	}
	return req
}

func (m *WAFProfileModel) applyAPI(ctx context.Context, p *apiProfile) (d diag.Diagnostics) {
	m.ID = types.StringValue(p.ID)
	if p.ProjectID != "" {
		m.ProjectID = types.StringValue(p.ProjectID)
	}
	m.Name = types.StringValue(p.Name)
	m.Description = types.StringValue(p.Description)
	used := p.UsedBy
	if used == nil {
		used = []string{}
	}
	l, dd := types.ListValueFrom(ctx, types.StringType, used)
	d.Append(dd...)
	m.UsedBy = l
	var prot ProtectionModel
	prot.flatten(ctx, m.protection(), p.apiProtection, &d)
	m.WAF, m.AccessRules, m.CustomRules, m.RateLimits, m.Lists = prot.WAF, prot.AccessRules, prot.CustomRules, prot.RateLimits, prot.Lists
	return d
}

func NewWAFProfileResource() resource.Resource { return &WAFProfileResource{} }

type WAFProfileResource struct{ client *client.Client }

func (r *WAFProfileResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_waf_profile"
}

func (r *WAFProfileResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Профиль защиты ALB (WAF, волна W1, PREVIEW): переиспользуемый набор `waf`, `access_rule`, " +
			"`custom_rule`, `rate_limit` и `list`. ALB подключает профиль атрибутом `waf_profile_id` ресурса `h3_alb` " +
			"вместо своих блоков. Изменение профиля сразу применяется ко всем ALB, которые его используют. Удалить профиль, " +
			"пока он подключён хотя бы к одному ALB, нельзя (API отвечает 409): сначала отвяжите его. До 20 профилей на " +
			"проект. Импорт по ID профиля: `<id>` или `<project_id>/<id>`. Сопоставление по стране и AS: " + GeoAttribution + ".",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{MarkdownDescription: "ID профиля.", Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"project_id": common.ProjectIDAttribute("profile"),
			"name": schema.StringAttribute{MarkdownDescription: "Имя (DNS-метка), уникально в проекте. Меняется без пересоздания.",
				Required: true},
			"description": schema.StringAttribute{MarkdownDescription: "Описание, до 256 символов.", Optional: true, Computed: true,
				Default: stringdefault.StaticString("")},
			"used_by": schema.ListAttribute{MarkdownDescription: "ID балансировщиков, которые используют профиль.",
				ElementType: types.StringType, Computed: true},
		},
		Blocks: protectionBlocks(),
	}
}

func (r *WAFProfileResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *WAFProfileResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg WAFProfileModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	d := &resp.Diagnostics
	if v := str(cfg.Name); v != "" && !nameRe.MatchString(v) {
		d.AddAttributeError(path.Root("name"), "Invalid name", fmt.Sprintf("must be a DNS label starting with a letter, got %q", v))
	}
	if v := str(cfg.Description); len([]rune(v)) > 256 {
		d.AddAttributeError(path.Root("description"), "Description too long", "at most 256 characters")
	}
	prot := cfg.protection()
	prot.validate(ctx, "", d)
}

func (r *WAFProfileResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	common.DefaultProjectID(ctx, r.client, req, resp)
	keepStateWhenNoChange(req, resp)
}

func (r *WAFProfileResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan WAFProfileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := plan.request(ctx, true, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var created apiProfile
	if err := r.client.Do(ctx, "POST", profileBase, nil, body, &created); err != nil {
		resp.Diagnostics.AddError("Error creating WAF profile", err.Error())
		return
	}
	if created.ID == "" {
		resp.Diagnostics.AddError("Error creating WAF profile", "the API response has no id")
		return
	}
	resp.Diagnostics.Append(plan.applyAPI(ctx, &created)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *WAFProfileResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state WAFProfileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var p apiProfile
	if err := r.client.Do(ctx, "GET", profileBase+"/"+state.ID.ValueString(), nil, nil, &p); err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading WAF profile", err.Error())
		return
	}
	resp.Diagnostics.Append(state.applyAPI(ctx, &p)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *WAFProfileResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state WAFProfileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := plan.request(ctx, false, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var ans profileUpdateAnswer
	if err := r.client.Do(ctx, "PUT", profileBase+"/"+state.ID.ValueString(), nil, body, &ans); err != nil {
		resp.Diagnostics.AddError("Error updating WAF profile", err.Error())
		return
	}
	p := &ans.apiProfile
	if ans.Profile != nil {
		p = ans.Profile
		resp.Diagnostics.AddWarning("WAF profile saved, some load balancers did not apply it",
			"Профиль сохранён, но часть ALB не применила новую конфигурацию: "+ans.Error+
				". Платформа повторит применение; проверьте статус этих ALB.")
	}
	if p.ID == "" {
		p.ID = state.ID.ValueString()
	}
	resp.Diagnostics.Append(plan.applyAPI(ctx, p)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *WAFProfileResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state WAFProfileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Do(ctx, "DELETE", profileBase+"/"+state.ID.ValueString(), nil, nil, nil); err != nil {
		if client.IsNotFound(err) {
			return
		}
		msg := err.Error()
		if h, ok := client.AsHTTPError(err); ok && h.IsConflict() {
			msg = "Профиль подключён к ALB, удалить его нельзя: сначала уберите waf_profile_id у этих ALB. " + msg
		}
		resp.Diagnostics.AddError("Error deleting WAF profile", msg)
	}
}

// ImportState takes "<id>" or "<project_id>/<id>".
func (r *WAFProfileResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := req.ID
	if project, rest, ok := strings.Cut(req.ID, "/"); ok {
		if project == "" || rest == "" {
			resp.Diagnostics.AddError("Invalid import ID", "expected <id> or <project_id>/<id>")
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), project)...)
		id = rest
	}
	if id == "" {
		resp.Diagnostics.AddError("Invalid import ID", "expected <id> or <project_id>/<id>")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

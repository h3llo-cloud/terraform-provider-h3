package iam

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigure      = &RoleBindingResource{}
	_ resource.ResourceWithImportState    = &RoleBindingResource{}
	_ resource.ResourceWithModifyPlan     = &RoleBindingResource{}
	_ resource.ResourceWithValidateConfig = &RoleBindingResource{}
)

func NewRoleBindingResource() resource.Resource { return &RoleBindingResource{} }

type RoleBindingResource struct{ client *client.Client }

type RoleBindingModel struct {
	ID          types.String `tfsdk:"id"`
	WorkspaceID types.String `tfsdk:"workspace_id"`
	Role        types.String `tfsdk:"role"`
	SubjectType types.String `tfsdk:"subject_type"`
	SubjectID   types.String `tfsdk:"subject_id"`
	ScopeType   types.String `tfsdk:"scope_type"`
	ScopeID     types.String `tfsdk:"scope_id"`
	SRN         types.String `tfsdk:"srn"`
	Cedar       types.String `tfsdk:"cedar"`
	CreatedBy   types.String `tfsdk:"created_by"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (r *RoleBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_role_binding"
}

func (r *RoleBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Привязка сервисной (`s3.viewer`, `k8s.admin` …), примитивной (`viewer`, `editor`, " +
			"`admin`) или кастомной (`custom.<имя>`, `h3_iam_custom_role`) роли к пользователю, группе или сервисному " +
			"аккаунту на весь workspace, на проект или на один ресурс (SRN). Роли матрицы (PROJ-ADM …) здесь не " +
			"выдаются. Привязка не меняется на месте: любое изменение аргументов создаёт новую и удаляет старую. " +
			"Роль на ресурс не даёт права видеть список ресурсов проекта: для списка нужна роль на проект. " + RolesAccessNote,
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, MarkdownDescription: "ID привязки", PlanModifiers: keep},
			"workspace_id": workspaceIDAttribute("привязку"),
			"role": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Роль: `<сервис>.viewer|editor|admin`, `viewer`, `editor`, `admin` или `custom.<имя>` " +
					"(список — data source `h3_iam_role_catalog`)"},
			"subject_type": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Кому: `user`, `group` или `service_account`"},
			"subject_id": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "ID пользователя, группы или principal сервисного аккаунта"},
			"scope_type": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Где действует: `workspace`, `project` или `resource` (тогда нужен `srn`)"},
			"scope_id": schema.StringAttribute{Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
				MarkdownDescription: "ID workspace или проекта. Если не задан: для `workspace` — `workspace_id`, для " +
					"`project` — `project_id` провайдера; для `resource` — проект из SRN (заполняет сервер)."},
			"srn": schema.StringAttribute{Optional: true, PlanModifiers: replace,
				MarkdownDescription: "Ресурс для `scope_type = \"resource\"`: `srn:h3:<сервис>:<проект>:<тип>/<id>`, " +
					"например `srn:h3:s3:<project>:bucket/logs`"},
			"cedar":      schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Cedar-политика, в которую скомпилирована привязка"},
			"created_by": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Кто создал привязку"},
			"created_at": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Когда создана (RFC 3339)"},
		},
	}
}

func (r *RoleBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *RoleBindingResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg RoleBindingModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if s := common.KnownString(cfg.SubjectType); s != "" && !slices.Contains(SubjectTypes, s) {
		resp.Diagnostics.AddAttributeError(path.Root("subject_type"), "Недопустимый тип субъекта",
			fmt.Sprintf("%q: допустимы %s", s, strings.Join(SubjectTypes, ", ")))
	}
	st := common.KnownString(cfg.ScopeType)
	if st != "" && !slices.Contains(BindingScopeTypes, st) {
		resp.Diagnostics.AddAttributeError(path.Root("scope_type"), "Недопустимая область",
			fmt.Sprintf("%q: допустимы %s", st, strings.Join(BindingScopeTypes, ", ")))
	}
	srn := common.KnownString(cfg.SRN)
	if st == "resource" && srn == "" && !cfg.SRN.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("srn"), "Не задан ресурс", "для scope_type = \"resource\" задайте srn")
	}
	if st != "" && st != "resource" && srn != "" {
		resp.Diagnostics.AddAttributeError(path.Root("srn"), "Лишний srn", "srn задаётся только для scope_type = \"resource\"")
	}
	if srn != "" && !strings.HasPrefix(srn, "srn:h3:") {
		resp.Diagnostics.AddAttributeError(path.Root("srn"), "Неверный SRN", "нужно srn:h3:<сервис>:<проект>:<тип>/<id>")
	}
	if st == "resource" && !cfg.ScopeID.IsNull() && !cfg.ScopeID.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("scope_id"), "Лишний scope_id", "для scope_type = \"resource\" проект берётся из srn")
	}
}

// ModifyPlan fills scope_id when it is not set (workspace_id or the provider project).
func (r *RoleBindingResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan RoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !plan.ScopeID.IsUnknown() || plan.ScopeType.IsUnknown() {
		return
	}
	var cfgScope types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("scope_id"), &cfgScope)...)
	if !cfgScope.IsNull() {
		return
	}
	switch plan.ScopeType.ValueString() {
	case "workspace":
		if !plan.WorkspaceID.IsUnknown() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("scope_id"), plan.WorkspaceID)...)
		}
	case "project":
		project := ""
		if r.client != nil {
			project = r.client.ProjectID()
		}
		if project == "" {
			resp.Diagnostics.AddAttributeError(path.Root("scope_id"), "Не задан проект",
				"для scope_type = \"project\" задайте scope_id или project_id провайдера (H3_PROJECT_ID)")
			return
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("scope_id"), project)...)
	}
}

func (m *RoleBindingModel) fromAPI(b *RoleBinding) {
	m.ID = types.StringValue(b.ID)
	m.Role = types.StringValue(b.Role)
	m.SubjectType = types.StringValue(b.SubjectType)
	m.SubjectID = types.StringValue(b.SubjectID)
	m.ScopeType = types.StringValue(b.ScopeType)
	m.ScopeID = types.StringValue(b.ScopeID)
	if b.SRN != "" {
		m.SRN = types.StringValue(b.SRN)
	} else {
		m.SRN = types.StringNull()
	}
	m.Cedar = types.StringValue(b.Cedar)
	m.CreatedBy = types.StringValue(b.CreatedBy)
	m.CreatedAt = types.StringValue(b.CreatedAt.UTC().Format(time.RFC3339))
}

func (r *RoleBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan RoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceID.ValueString()
	body := roleBindingRequest{Role: plan.Role.ValueString(), SubjectType: plan.SubjectType.ValueString(),
		SubjectID: plan.SubjectID.ValueString(), ScopeType: plan.ScopeType.ValueString()}
	if body.ScopeType == "resource" {
		body.SRN = plan.SRN.ValueString()
	} else {
		body.ScopeID = plan.ScopeID.ValueString()
	}
	var b RoleBinding
	if err := r.client.Do(ctx, "POST", roleBindingsPath(ws), nil, body, &b); err != nil {
		if client.IsNotFound(err) && rolesAbsent(ctx, r.client, ws) {
			resp.Diagnostics.AddError("Ошибка привязки роли", errRolesAbsent(ws).Error())
			return
		}
		resp.Diagnostics.AddError("Ошибка привязки роли", explainRoles(err).Error())
		return
	}
	srn := plan.SRN
	plan.fromAPI(&b)
	if b.SRN == "" {
		plan.SRN = srn // keep null/empty as configured
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *RoleBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state RoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	var b RoleBinding
	err := r.client.Do(ctx, "GET", roleBindingPath(ws, state.ID.ValueString()), nil, nil, &b)
	if err != nil {
		if client.IsNotFound(err) {
			if rolesAbsent(ctx, r.client, ws) {
				resp.Diagnostics.AddError("Ошибка чтения привязки роли", errRolesAbsent(ws).Error())
				return
			}
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Ошибка чтения привязки роли", explainRoles(err).Error())
		return
	}
	state.fromAPI(&b)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never called with a change: every argument replaces the binding.
func (r *RoleBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan RoleBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *RoleBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state RoleBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	err := r.client.Do(ctx, "DELETE", roleBindingPath(ws, state.ID.ValueString()), nil, nil, nil)
	if err == nil {
		return
	}
	if client.IsNotFound(err) {
		if rolesAbsent(ctx, r.client, ws) {
			resp.Diagnostics.AddError("Ошибка удаления привязки роли", errRolesAbsent(ws).Error())
		}
		return
	}
	resp.Diagnostics.AddError("Ошибка удаления привязки роли", explainRoles(err).Error())
}

// ImportState: terraform import h3_iam_role_binding.x <workspace_id>/<binding_id>
func (r *RoleBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError("Неверный ID для импорта",
			fmt.Sprintf("нужно \"<workspace_id>/<binding_id>\", получено %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

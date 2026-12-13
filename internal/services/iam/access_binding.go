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
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigure      = &AccessBindingResource{}
	_ resource.ResourceWithImportState    = &AccessBindingResource{}
	_ resource.ResourceWithModifyPlan     = &AccessBindingResource{}
	_ resource.ResourceWithValidateConfig = &AccessBindingResource{}
)

func NewAccessBindingResource() resource.Resource { return &AccessBindingResource{} }

type AccessBindingResource struct{ client *client.Client }

type AccessBindingModel struct {
	ID           types.String `tfsdk:"id"`
	WorkspaceID  types.String `tfsdk:"workspace_id"`
	Role         types.String `tfsdk:"role"`
	SubjectType  types.String `tfsdk:"subject_type"`
	SubjectID    types.String `tfsdk:"subject_id"`
	ResourceType types.String `tfsdk:"resource_type"`
	ResourceID   types.String `tfsdk:"resource_id"`
	CreatedBy    types.String `tfsdk:"created_by"`
	CreatedAt    types.String `tfsdk:"created_at"`
}

func (r *AccessBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_access_binding"
}

func (r *AccessBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Привязка встроенной роли (каталог — data `h3_iam_roles`) к пользователю, группе или " +
			"сервисному аккаунту на весь workspace или на проект. Роли workspace (`COMP-ADM`, `BILLING`, `AUDITOR`, " +
			"`FINOPS`) привязываются только на workspace, сервисный аккаунт — только на свой проект. Привязка не " +
			"меняется на месте: любое изменение аргументов создаёт новую и удаляет старую. " + GroupAccessNote,
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, MarkdownDescription: "ID привязки (UUID)", PlanModifiers: keep},
			"workspace_id": workspaceIDAttribute("привязку"),
			"role": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Код роли: `COMP-ADM`, `BILLING`, `AUDITOR`, `FINOPS`, `PROJ-ADM`, `PROJ-MEMB` или " +
					"`PROJ-VIEWER` (регистр не важен, хранится в верхнем)"},
			"subject_type": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Кому: `user`, `group` (`h3_iam_group`) или `service_account`"},
			"subject_id": schema.StringAttribute{Required: true, PlanModifiers: replace,
				Validators: []validator.String{common.UUIDValidator()},
				MarkdownDescription: "UUID пользователя, ID группы (`h3_iam_group.<имя>.id`) или `principal_id` " +
					"сервисного аккаунта (`h3_service_account.<имя>.principal_id`)"},
			"resource_type": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Где действует: `workspace` (весь workspace и все его проекты) или `project`"},
			"resource_id": schema.StringAttribute{Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{common.UUIDValidator()},
				MarkdownDescription: "ID workspace или проекта. Если не задан: для `workspace` — `workspace_id`, " +
					"для `project` — `project_id` провайдера (`H3_PROJECT_ID`)."},
			"created_by": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Кто создал привязку"},
			"created_at": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Когда создана (RFC 3339)"},
		},
	}
}

func (r *AccessBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *AccessBindingResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg AccessBindingModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if role := common.KnownString(cfg.Role); role != "" && role != strings.ToUpper(role) {
		resp.Diagnostics.AddAttributeError(path.Root("role"), "Код роли в верхнем регистре",
			fmt.Sprintf("%q: укажите %q, иначе план будет показывать изменение после каждого apply", role, strings.ToUpper(role)))
	}
	if s := common.KnownString(cfg.SubjectType); s != "" && !slices.Contains(SubjectTypes, s) {
		resp.Diagnostics.AddAttributeError(path.Root("subject_type"), "Недопустимый тип субъекта",
			fmt.Sprintf("%q: допустимы %s", s, strings.Join(SubjectTypes, ", ")))
	}
	rt := common.KnownString(cfg.ResourceType)
	if rt != "" && !slices.Contains(BindingResourceTypes, rt) {
		resp.Diagnostics.AddAttributeError(path.Root("resource_type"), "Недопустимый тип ресурса",
			fmt.Sprintf("%q: допустимы %s", rt, strings.Join(BindingResourceTypes, ", ")))
	}
	ws, rid := common.KnownString(cfg.WorkspaceID), common.KnownString(cfg.ResourceID)
	if rt == "workspace" && ws != "" && rid != "" && rid != ws {
		resp.Diagnostics.AddAttributeError(path.Root("resource_id"), "Другой workspace",
			"для resource_type = \"workspace\" resource_id должен совпадать с workspace_id (или не задаваться)")
	}
}

// ModifyPlan fills resource_id when it is not set (as h3_iam_policy_attachment does for scope_id).
func (r *AccessBindingResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan AccessBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !plan.ResourceID.IsUnknown() || plan.ResourceType.IsUnknown() {
		return
	}
	var cfgID types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("resource_id"), &cfgID)...)
	if !cfgID.IsNull() {
		return
	}
	switch plan.ResourceType.ValueString() {
	case "workspace":
		if !plan.WorkspaceID.IsUnknown() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("resource_id"), plan.WorkspaceID)...)
		}
	case "project":
		project := ""
		if r.client != nil {
			project = r.client.ProjectID()
		}
		if project == "" {
			resp.Diagnostics.AddAttributeError(path.Root("resource_id"), "Не задан проект",
				"для resource_type = \"project\" задайте resource_id или project_id провайдера (H3_PROJECT_ID)")
			return
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("resource_id"), project)...)
	}
}

func (m *AccessBindingModel) fromAPI(b *AccessBinding) {
	m.ID = types.StringValue(b.ID)
	m.Role = types.StringValue(b.Role)
	m.SubjectType = types.StringValue(b.SubjectType)
	m.SubjectID = types.StringValue(b.SubjectID)
	m.ResourceType = types.StringValue(b.ResourceType)
	m.ResourceID = types.StringValue(b.ResourceID)
	m.CreatedBy = types.StringValue(b.CreatedBy)
	m.CreatedAt = types.StringValue(b.CreatedAt.UTC().Format(time.RFC3339))
}

func (r *AccessBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan AccessBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceID.ValueString()
	var b AccessBinding
	err := r.client.Do(ctx, "POST", bindingsPath(ws), nil, bindingRequest{
		Role:     strings.ToUpper(plan.Role.ValueString()),
		Subject:  bindingRef{Type: plan.SubjectType.ValueString(), ID: plan.SubjectID.ValueString()},
		Resource: bindingRef{Type: plan.ResourceType.ValueString(), ID: plan.ResourceID.ValueString()},
	}, &b)
	if err != nil {
		if client.IsNotFound(err) && groupsAbsent(ctx, r.client, ws) {
			err = errGroupsAbsent(ws)
		}
		resp.Diagnostics.AddError("Ошибка привязки роли", explainGroups(err).Error())
		return
	}
	plan.fromAPI(&b)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// find returns the binding, nil when it is gone.
func (r *AccessBindingResource) find(ctx context.Context, ws, id string) (*AccessBinding, error) {
	list, err := listBindings(ctx, r.client, ws)
	if err != nil {
		if client.IsNotFound(err) {
			return nil, errGroupsAbsent(ws)
		}
		return nil, explainGroups(err)
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, nil
}

func (r *AccessBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state AccessBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	b, err := r.find(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Ошибка чтения привязки роли", err.Error())
		return
	}
	if b == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(b)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never called with a change: every argument replaces the binding.
func (r *AccessBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan AccessBindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *AccessBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state AccessBindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	err := r.client.Do(ctx, "DELETE", bindingPath(ws, state.ID.ValueString()), nil, nil, nil)
	if err == nil {
		return
	}
	if client.IsNotFound(err) {
		if groupsAbsent(ctx, r.client, ws) {
			resp.Diagnostics.AddError("Ошибка удаления привязки роли", errGroupsAbsent(ws).Error())
		}
		return
	}
	resp.Diagnostics.AddError("Ошибка удаления привязки роли", explainGroups(err).Error())
}

// ImportState: terraform import h3_iam_access_binding.ro <workspace_id>/<binding_id>
func (r *AccessBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError("Неверный ID для импорта",
			fmt.Sprintf("нужно \"<workspace_id>/<binding_id>\", получено %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

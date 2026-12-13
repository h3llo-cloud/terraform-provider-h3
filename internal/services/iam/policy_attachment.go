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
	_ resource.ResourceWithConfigure      = &PolicyAttachmentResource{}
	_ resource.ResourceWithImportState    = &PolicyAttachmentResource{}
	_ resource.ResourceWithModifyPlan     = &PolicyAttachmentResource{}
	_ resource.ResourceWithValidateConfig = &PolicyAttachmentResource{}
)

func NewPolicyAttachmentResource() resource.Resource { return &PolicyAttachmentResource{} }

type PolicyAttachmentResource struct{ client *client.Client }

type PolicyAttachmentModel struct {
	ID          types.String `tfsdk:"id"`
	WorkspaceID types.String `tfsdk:"workspace_id"`
	PolicyID    types.String `tfsdk:"policy_id"`
	SubjectType types.String `tfsdk:"subject_type"`
	SubjectID   types.String `tfsdk:"subject_id"`
	ScopeType   types.String `tfsdk:"scope_type"`
	ScopeID     types.String `tfsdk:"scope_id"`
	CreatedBy   types.String `tfsdk:"created_by"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (r *PolicyAttachmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_policy_attachment"
}

func (r *PolicyAttachmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Привязка JSON-политики `h3_iam_policy` к пользователю, группе или сервисному аккаунту " +
			"на весь workspace или на один проект. Привязка не меняется на месте: любое изменение аргументов " +
			"создаёт новую и удаляет старую. " + PolicyAccessNote,
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, MarkdownDescription: "ID привязки", PlanModifiers: keep},
			"workspace_id": workspaceIDAttribute("привязку"),
			"policy_id": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "ID политики (`h3_iam_policy.<имя>.id`)"},
			"subject_type": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Кому: `user` (пользователь), `group` (группа IAM) или `service_account`"},
			"subject_id": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "UUID субъекта: пользователя, группы (`h3_iam_group.<имя>.id`) или " +
					"`principal_id` сервисного аккаунта (`h3_service_account.<имя>.principal_id`, не `id`)"},
			"scope_type": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Где действует: `workspace` (весь workspace, все его проекты) или `project`"},
			"scope_id": schema.StringAttribute{Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{common.UUIDValidator()},
				MarkdownDescription: "ID workspace или проекта. Если не задан: для `workspace` — `workspace_id`, " +
					"для `project` — `project_id` провайдера (`H3_PROJECT_ID`)."},
			"created_by": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Кто создал привязку"},
			"created_at": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Когда создана (RFC 3339)"},
		},
	}
}

func (r *PolicyAttachmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *PolicyAttachmentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg PolicyAttachmentModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if s := common.KnownString(cfg.SubjectType); s != "" && !slices.Contains(SubjectTypes, s) {
		resp.Diagnostics.AddAttributeError(path.Root("subject_type"), "Недопустимый тип субъекта",
			fmt.Sprintf("%q: допустимы %s", s, strings.Join(SubjectTypes, ", ")))
	}
	st := common.KnownString(cfg.ScopeType)
	if st != "" && !slices.Contains(ScopeTypes, st) {
		resp.Diagnostics.AddAttributeError(path.Root("scope_type"), "Недопустимая область",
			fmt.Sprintf("%q: допустимы %s", st, strings.Join(ScopeTypes, ", ")))
	}
	ws, scope := common.KnownString(cfg.WorkspaceID), common.KnownString(cfg.ScopeID)
	if st == "workspace" && ws != "" && scope != "" && scope != ws {
		resp.Diagnostics.AddAttributeError(path.Root("scope_id"), "Другой workspace",
			"для scope_type = \"workspace\" scope_id должен совпадать с workspace_id (или не задаваться)")
	}
}

// ModifyPlan fills scope_id when it is not set: workspace_id for a workspace
// scope, the provider project for a project scope.
func (r *PolicyAttachmentResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan PolicyAttachmentModel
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

func (m *PolicyAttachmentModel) fromAPI(a *PolicyAttachment) {
	m.ID = types.StringValue(a.ID)
	if a.PolicyID != "" {
		m.PolicyID = types.StringValue(a.PolicyID)
	}
	m.SubjectType = types.StringValue(a.SubjectType)
	m.SubjectID = types.StringValue(a.SubjectID)
	m.ScopeType = types.StringValue(a.ScopeType)
	m.ScopeID = types.StringValue(a.ScopeID)
	m.CreatedBy = types.StringValue(a.CreatedBy)
	m.CreatedAt = types.StringValue(a.CreatedAt.UTC().Format(time.RFC3339))
}

func (r *PolicyAttachmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan PolicyAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceID.ValueString()
	var a PolicyAttachment
	err := r.client.Do(ctx, "POST", attachmentsPath(ws, plan.PolicyID.ValueString()), nil, attachmentRequest{
		SubjectType: plan.SubjectType.ValueString(),
		SubjectID:   plan.SubjectID.ValueString(),
		ScopeType:   plan.ScopeType.ValueString(),
		ScopeID:     plan.ScopeID.ValueString(),
	}, &a)
	if err != nil {
		if client.IsNotFound(err) && policiesAbsent(ctx, r.client, ws) {
			resp.Diagnostics.AddError("Ошибка привязки политики", errPoliciesAbsent(ws).Error())
			return
		}
		resp.Diagnostics.AddError("Ошибка привязки политики", explainPolicy(err).Error())
		return
	}
	plan.fromAPI(&a)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// find returns the attachment, nil when it (or its policy) is gone.
func (r *PolicyAttachmentResource) find(ctx context.Context, ws, policy, id string) (*PolicyAttachment, error) {
	list, err := listAttachments(ctx, r.client, ws, policy)
	if err != nil {
		if client.IsNotFound(err) {
			if policiesAbsent(ctx, r.client, ws) {
				return nil, errPoliciesAbsent(ws)
			}
			return nil, nil
		}
		return nil, explainPolicy(err)
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, nil
}

func (r *PolicyAttachmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state PolicyAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.find(ctx, state.WorkspaceID.ValueString(), state.PolicyID.ValueString(), state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Ошибка чтения привязки политики", err.Error())
		return
	}
	if a == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(a)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never called with a change: every argument replaces the attachment.
func (r *PolicyAttachmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan PolicyAttachmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PolicyAttachmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state PolicyAttachmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	err := r.client.Do(ctx, "DELETE", attachmentPath(ws, state.PolicyID.ValueString(), state.ID.ValueString()), nil, nil, nil)
	if err == nil {
		return
	}
	if client.IsNotFound(err) {
		if policiesAbsent(ctx, r.client, ws) {
			resp.Diagnostics.AddError("Ошибка удаления привязки политики", errPoliciesAbsent(ws).Error())
		}
		return
	}
	resp.Diagnostics.AddError("Ошибка удаления привязки политики", explainPolicy(err).Error())
}

// ImportState: terraform import h3_iam_policy_attachment.ci <workspace_id>/<policy_id>/<attachment_id>
func (r *PolicyAttachmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		resp.Diagnostics.AddError("Неверный ID для импорта",
			fmt.Sprintf("нужно \"<workspace_id>/<policy_id>/<attachment_id>\", получено %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("policy_id"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[2])...)
}

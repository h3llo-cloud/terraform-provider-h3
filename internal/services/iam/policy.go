package iam

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigure      = &PolicyResource{}
	_ resource.ResourceWithImportState    = &PolicyResource{}
	_ resource.ResourceWithValidateConfig = &PolicyResource{}
)

var policyNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)

func NewPolicyResource() resource.Resource { return &PolicyResource{} }

type PolicyResource struct{ client *client.Client }

type PolicyModel struct {
	ID          types.String     `tfsdk:"id"`
	WorkspaceID types.String     `tfsdk:"workspace_id"`
	Name        types.String     `tfsdk:"name"`
	Description types.String     `tfsdk:"description"`
	Policy      common.JSONValue `tfsdk:"policy"`
	Version     types.Int64      `tfsdk:"version"`
	CreatedBy   types.String     `tfsdk:"created_by"`
	CreatedAt   types.String     `tfsdk:"created_at"`
	UpdatedAt   types.String     `tfsdk:"updated_at"`
}

func (r *PolicyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_policy"
}

func workspaceIDAttribute(what string) schema.StringAttribute {
	return schema.StringAttribute{
		Required:            true,
		MarkdownDescription: "ID workspace (UUID). Смена workspace пересоздаёт " + what + ".",
		Validators:          []validator.String{common.UUIDValidator()},
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

func (r *PolicyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "JSON-политика IAM workspace в стиле AWS / Yandex Cloud: список statement'ов " +
			"`allow` / `deny` с действиями `<svc>:<action>`, ресурсами (SRN) и условиями. Явный `deny` побеждает, " +
			"без `allow` доступа нет. Политика начинает действовать после привязки к пользователю, группе или " +
			"сервисному аккаунту ресурсом `h3_iam_policy_attachment`. Перед созданием и изменением документ " +
			"проверяется валидатором платформы, его предупреждения выводятся в план. Лимиты: 20 statement'ов, " +
			"10 КБ на политику, 100 политик на workspace. " + PolicyAccessNote,
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, MarkdownDescription: "ID политики", PlanModifiers: keep},
			"workspace_id": workspaceIDAttribute("политику и её привязки"),
			"name": schema.StringAttribute{Required: true,
				MarkdownDescription: "Имя: 1–63 символа, латинские буквы, цифры, `.`, `_` и `-`, первый символ — буква " +
					"или цифра. Уникально в workspace. Меняется без пересоздания."},
			"description": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				MarkdownDescription: "Описание, до 256 символов"},
			"policy": schema.StringAttribute{Required: true, CustomType: common.JSONType{},
				MarkdownDescription: "Документ политики, JSON-строка (удобно через `jsonencode()` или `file()`). " +
					"Порядок ключей, пробелы и переносы не дают изменений в плане. Меняется без пересоздания; " +
					"каждое изменение увеличивает `version`."},
			"version": schema.Int64Attribute{Computed: true,
				MarkdownDescription: "Версия политики на платформе, растёт с каждым изменением"},
			"created_by": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Кто создал политику"},
			"created_at": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Когда создана (RFC 3339)"},
			"updated_at": schema.StringAttribute{Computed: true, MarkdownDescription: "Когда изменена (RFC 3339)"},
		},
	}
}

func (r *PolicyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *PolicyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg PolicyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if n := common.KnownString(cfg.Name); n != "" && !policyNameRe.MatchString(n) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Недопустимое имя",
			fmt.Sprintf("%q: нужно 1–63 символа из латинских букв, цифр, «.», «_» и «-», первый — буква или цифра", n))
	}
	if d := common.KnownString(cfg.Description); len([]rune(d)) > 256 {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "Слишком длинное описание", "не больше 256 символов")
	}
	if !cfg.Policy.IsNull() && !cfg.Policy.IsUnknown() {
		if err := checkPolicyDocument(cfg.Policy.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("policy"), "Недопустимый документ политики", err.Error())
		}
	}
}

func (m *PolicyModel) fromAPI(p *Policy) {
	m.ID = types.StringValue(p.ID)
	if p.WorkspaceID != "" {
		m.WorkspaceID = types.StringValue(p.WorkspaceID)
	}
	m.Name = types.StringValue(p.Name)
	m.Description = types.StringValue(p.Description)
	// The prior spelling stays when it means the same document (also done by
	// semantic equality; explicit here for import and for older Terraform).
	doc := string(p.Document)
	if m.Policy.IsNull() || m.Policy.IsUnknown() || !common.JSONEqual(m.Policy.ValueString(), doc) {
		m.Policy = common.NewJSONValue(common.NormalizeJSON(doc))
	}
	m.Version = types.Int64Value(int64(p.Version))
	m.CreatedBy = types.StringValue(p.CreatedBy)
	m.CreatedAt = types.StringValue(p.CreatedAt.UTC().Format(time.RFC3339))
	m.UpdatedAt = types.StringValue(p.UpdatedAt.UTC().Format(time.RFC3339))
}

func (m *PolicyModel) request() policyRequest {
	return policyRequest{
		Name:        m.Name.ValueString(),
		Description: m.Description.ValueString(),
		Document:    json.RawMessage(common.NormalizeJSON(m.Policy.ValueString())),
	}
}

// validateRemote runs the platform validator: errors stop the apply, warnings
// are shown. ok is false when the apply must stop.
func (r *PolicyResource) validateRemote(ctx context.Context, ws string, doc json.RawMessage, diags *diag.Diagnostics) bool {
	v, err := validatePolicy(ctx, r.client, ws, doc)
	if err != nil {
		if client.IsNotFound(err) {
			diags.AddError("Проверка политики не удалась", errPoliciesAbsent(ws).Error())
			return false
		}
		diags.AddError("Проверка политики не удалась", explainPolicy(err).Error())
		return false
	}
	if len(v.Warnings) > 0 {
		diags.AddAttributeWarning(path.Root("policy"), "Предупреждения валидатора политики", joinIssues(v.Warnings))
	}
	if !v.Valid {
		msg := joinIssues(v.Errors)
		if msg == "" {
			msg = "валидатор отклонил документ без подробностей"
		}
		diags.AddAttributeError(path.Root("policy"), "Документ политики не прошёл проверку", msg)
		return false
	}
	return true
}

func (r *PolicyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan PolicyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceID.ValueString()
	body := plan.request()
	if !r.validateRemote(ctx, ws, body.Document, &resp.Diagnostics) {
		return
	}
	var p Policy
	if err := r.client.Do(ctx, "POST", policiesPath(ws), nil, body, &p); err != nil {
		if client.IsNotFound(err) {
			resp.Diagnostics.AddError("Ошибка создания политики", errPoliciesAbsent(ws).Error())
			return
		}
		resp.Diagnostics.AddError("Ошибка создания политики", explainPolicy(err).Error())
		return
	}
	plan.fromAPI(&p)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PolicyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state PolicyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	p, err := getPolicy(ctx, r.client, ws, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			if policiesAbsent(ctx, r.client, ws) {
				resp.Diagnostics.AddError("Ошибка чтения политики", errPoliciesAbsent(ws).Error())
				return
			}
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Ошибка чтения политики", explainPolicy(err).Error())
		return
	}
	state.fromAPI(p)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *PolicyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state PolicyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	body := plan.request()
	sameDoc := common.JSONEqual(plan.Policy.ValueString(), state.Policy.ValueString())
	if sameDoc && plan.Name.Equal(state.Name) && plan.Description.Equal(state.Description) {
		// Only the spelling of the document changed in the config (e.g. jsonencode → heredoc):
		// nothing to send, the version stays.
		p, err := getPolicy(ctx, r.client, ws, state.ID.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Ошибка чтения политики", explainPolicy(err).Error())
			return
		}
		plan.ID = state.ID
		plan.fromAPI(p)
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}
	if !sameDoc && !r.validateRemote(ctx, ws, body.Document, &resp.Diagnostics) {
		return
	}
	var p Policy
	if err := r.client.Do(ctx, "PUT", policyPath(ws, state.ID.ValueString()), nil, body, &p); err != nil {
		resp.Diagnostics.AddError("Ошибка изменения политики", explainPolicy(err).Error())
		return
	}
	plan.ID = state.ID
	plan.fromAPI(&p)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *PolicyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state PolicyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	err := r.client.Do(ctx, "DELETE", policyPath(ws, state.ID.ValueString()), nil, nil, nil)
	if err == nil {
		return
	}
	if client.IsNotFound(err) {
		if policiesAbsent(ctx, r.client, ws) {
			resp.Diagnostics.AddError("Ошибка удаления политики", errPoliciesAbsent(ws).Error())
		}
		return
	}
	resp.Diagnostics.AddError("Ошибка удаления политики", explainPolicy(err).Error())
}

// ImportState: terraform import h3_iam_policy.readonly <workspace_id>/<policy_id>
func (r *PolicyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError("Неверный ID для импорта",
			fmt.Sprintf("нужно \"<workspace_id>/<policy_id>\", получено %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

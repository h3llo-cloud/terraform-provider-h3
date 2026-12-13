package iam

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigure      = &CustomRoleResource{}
	_ resource.ResourceWithImportState    = &CustomRoleResource{}
	_ resource.ResourceWithValidateConfig = &CustomRoleResource{}
)

func NewCustomRoleResource() resource.Resource { return &CustomRoleResource{} }

type CustomRoleResource struct{ client *client.Client }

type CustomRoleModel struct {
	ID          types.String `tfsdk:"id"`
	WorkspaceID types.String `tfsdk:"workspace_id"`
	Name        types.String `tfsdk:"name"`
	RoleID      types.String `tfsdk:"role_id"`
	Title       types.String `tfsdk:"title"`
	Description types.String `tfsdk:"description"`
	Permissions types.Set    `tfsdk:"permissions"`
	Version     types.Int64  `tfsdk:"version"`
	CreatedAt   types.String `tfsdk:"created_at"`
	UpdatedAt   types.String `tfsdk:"updated_at"`
}

var customRoleNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

func (r *CustomRoleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_custom_role"
}

func (r *CustomRoleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Кастомная роль workspace: свой набор прав из каталога (`<сервис>:read|write|delete`, " +
			"`k8s:kubeconfig`; список — data source `h3_iam_role_catalog`). Выдаётся ресурсом `h3_iam_role_binding` с " +
			"`role = h3_iam_custom_role.<имя>.role_id`. Изменение прав создаёт новую версию и пересобирает все " +
			"привязки роли; смена имени пересоздаёт роль. Роль с привязками удалить нельзя. До 50 ролей на workspace. " +
			RolesAccessNote,
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, MarkdownDescription: "ID роли", PlanModifiers: keep},
			"workspace_id": workspaceIDAttribute("роль"),
			"name": schema.StringAttribute{Required: true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				MarkdownDescription: "Имя роли (DNS-метка). Не меняется: смена пересоздаёт роль"},
			"role_id": schema.StringAttribute{Computed: true, PlanModifiers: keep,
				MarkdownDescription: "ID для привязок: `custom.<name>`"},
			"title": schema.StringAttribute{Required: true, MarkdownDescription: "Название роли (1..64 символа)"},
			"description": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				MarkdownDescription: "Описание (до 256 символов)"},
			"permissions": schema.SetAttribute{Required: true, ElementType: types.StringType,
				MarkdownDescription: "От 1 до 64 прав из каталога: `s3:read`, `k8s:write`, `databases:delete`, `k8s:kubeconfig` …"},
			"version":    schema.Int64Attribute{Computed: true, MarkdownDescription: "Текущая версия роли"},
			"created_at": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Когда создана (RFC 3339)"},
			"updated_at": schema.StringAttribute{Computed: true, MarkdownDescription: "Когда изменена (RFC 3339)"},
		},
	}
}

func (r *CustomRoleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *CustomRoleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg CustomRoleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if n := common.KnownString(cfg.Name); n != "" && (!customRoleNameRe.MatchString(n) || strings.HasSuffix(n, "-")) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Неверное имя роли",
			"1..63 символа: a-z, 0-9 и '-', начинается с буквы, не заканчивается '-'")
	}
	if t := common.KnownString(cfg.Title); !cfg.Title.IsUnknown() && (t == "" || utf8.RuneCountInString(t) > 64) {
		resp.Diagnostics.AddAttributeError(path.Root("title"), "Неверное название", "1..64 символа")
	}
	if utf8.RuneCountInString(common.KnownString(cfg.Description)) > 256 {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "Длинное описание", "не больше 256 символов")
	}
	if !cfg.Permissions.IsNull() && !cfg.Permissions.IsUnknown() {
		if n := len(cfg.Permissions.Elements()); n < 1 || n > 64 {
			resp.Diagnostics.AddAttributeError(path.Root("permissions"), "Неверное число прав", "от 1 до 64")
		}
	}
}

func (m *CustomRoleModel) fromAPI(ctx context.Context, c *CustomRole) {
	m.ID = types.StringValue(c.ID)
	m.Name = types.StringValue(c.Name)
	m.RoleID = types.StringValue("custom." + c.Name)
	m.Title = types.StringValue(c.Title)
	m.Description = types.StringValue(c.Description)
	perms := append([]string(nil), c.Permissions...)
	sort.Strings(perms)
	m.Permissions, _ = types.SetValueFrom(ctx, types.StringType, perms)
	m.Version = types.Int64Value(int64(c.Version))
	m.CreatedAt = types.StringValue(c.CreatedAt.UTC().Format(time.RFC3339))
	m.UpdatedAt = types.StringValue(c.UpdatedAt.UTC().Format(time.RFC3339))
}

func (m *CustomRoleModel) request(ctx context.Context) (customRoleRequest, error) {
	var perms []string
	if d := m.Permissions.ElementsAs(ctx, &perms, false); d.HasError() {
		return customRoleRequest{}, fmt.Errorf("permissions: %v", d)
	}
	sort.Strings(perms)
	return customRoleRequest{Title: m.Title.ValueString(), Description: m.Description.ValueString(), Permissions: perms}, nil
}

func (r *CustomRoleResource) fail(ctx context.Context, ws, what string, err error, diags interface {
	AddError(string, string)
}) {
	if client.IsNotFound(err) && customRolesAbsent(ctx, r.client, ws) {
		diags.AddError(what, errCustomRolesAbsent(ws).Error())
		return
	}
	diags.AddError(what, explainRoles(err).Error())
}

func (r *CustomRoleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan CustomRoleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, err := plan.request(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Ошибка создания кастомной роли", err.Error())
		return
	}
	body.Name = plan.Name.ValueString()
	ws := plan.WorkspaceID.ValueString()
	var c CustomRole
	if err := r.client.Do(ctx, "POST", customRolesPath(ws), nil, body, &c); err != nil {
		r.fail(ctx, ws, "Ошибка создания кастомной роли", err, &resp.Diagnostics)
		return
	}
	plan.fromAPI(ctx, &c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *CustomRoleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state CustomRoleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	var c CustomRole
	if err := r.client.Do(ctx, "GET", customRolePath(ws, state.Name.ValueString()), nil, nil, &c); err != nil {
		if client.IsNotFound(err) && !customRolesAbsent(ctx, r.client, ws) {
			resp.State.RemoveResource(ctx)
			return
		}
		r.fail(ctx, ws, "Ошибка чтения кастомной роли", err, &resp.Diagnostics)
		return
	}
	state.fromAPI(ctx, &c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *CustomRoleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state CustomRoleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, err := plan.request(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Ошибка изменения кастомной роли", err.Error())
		return
	}
	body.Version = state.Version.ValueInt64()
	ws := plan.WorkspaceID.ValueString()
	var c CustomRole
	if err := r.client.Do(ctx, "PUT", customRolePath(ws, state.Name.ValueString()), nil, body, &c); err != nil {
		if h, ok := client.AsHTTPError(err); ok && h.StatusCode == 409 {
			resp.Diagnostics.AddError("Ошибка изменения кастомной роли", fmt.Sprintf("%v\nРоль изменили вне Terraform "+
				"или она привязана к ресурсу сервиса, право которого убирается. Выполните terraform refresh и повторите", err))
			return
		}
		r.fail(ctx, ws, "Ошибка изменения кастомной роли", err, &resp.Diagnostics)
		return
	}
	plan.fromAPI(ctx, &c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *CustomRoleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state CustomRoleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	err := r.client.Do(ctx, "DELETE", customRolePath(ws, state.Name.ValueString()), nil, nil, nil)
	if err == nil {
		return
	}
	if client.IsNotFound(err) && !customRolesAbsent(ctx, r.client, ws) {
		return
	}
	r.fail(ctx, ws, "Ошибка удаления кастомной роли", err, &resp.Diagnostics)
}

// ImportState: terraform import h3_iam_custom_role.ci <workspace_id>/<name>
func (r *CustomRoleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError("Неверный ID для импорта",
			fmt.Sprintf("нужно \"<workspace_id>/<name>\", получено %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), strings.TrimPrefix(parts[1], "custom."))...)
}

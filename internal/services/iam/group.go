package iam

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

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
	_ resource.ResourceWithConfigure      = &GroupResource{}
	_ resource.ResourceWithImportState    = &GroupResource{}
	_ resource.ResourceWithValidateConfig = &GroupResource{}
	_ resource.ResourceWithConfigure      = &GroupMemberResource{}
	_ resource.ResourceWithImportState    = &GroupMemberResource{}
)

// groupNameRe mirrors h3iam model.ValidateGroupName (DNS label: a-z, 0-9, "-", 1–63, starts with a letter, no trailing "-").
var groupNameRe = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ---- h3_iam_group ----

func NewGroupResource() resource.Resource { return &GroupResource{} }

type GroupResource struct{ client *client.Client }

type GroupModel struct {
	ID          types.String `tfsdk:"id"`
	WorkspaceID types.String `tfsdk:"workspace_id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	MemberCount types.Int64  `tfsdk:"member_count"`
	CreatedBy   types.String `tfsdk:"created_by"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (r *GroupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_group"
}

func (r *GroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Группа пользователей workspace. Участники добавляются ресурсом `h3_iam_group_member`, " +
			"роль группе привязывается `h3_iam_access_binding` (`subject_type = \"group\"`), политика — " +
			"`h3_iam_policy_attachment`. Удаление группы удаляет её участников и привязки. " + GroupAccessNote,
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, MarkdownDescription: "ID группы (UUID)", PlanModifiers: keep},
			"workspace_id": workspaceIDAttribute("группу"),
			"name": schema.StringAttribute{Required: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				MarkdownDescription: "Имя группы, уникально в workspace: 1–63 символа, строчные латинские буквы, цифры и `-`, " +
					"первый символ — буква, последний — не `-`. На платформе не меняется: новое имя пересоздаёт группу (с её участниками и привязками)."},
			"description": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				MarkdownDescription: "Описание, до 256 символов. Меняется на месте."},
			"member_count": schema.Int64Attribute{Computed: true, MarkdownDescription: "Число участников"},
			"created_by":   schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Кто создал группу"},
			"created_at":   schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Когда создана (RFC 3339)"},
		},
	}
}

func (r *GroupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *GroupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg GroupModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if n := common.KnownString(cfg.Name); n != "" && !groupNameRe.MatchString(n) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Недопустимое имя группы",
			fmt.Sprintf("%q: нужно 1–63 символа из строчных латинских букв, цифр и «-», первый — буква, последний — не «-»", n))
	}
	if d := common.KnownString(cfg.Description); len([]rune(d)) > 256 {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "Слишком длинное описание", "не больше 256 символов")
	}
}

func (m *GroupModel) fromAPI(g *Group) {
	m.ID = types.StringValue(g.ID)
	if g.WorkspaceID != "" {
		m.WorkspaceID = types.StringValue(g.WorkspaceID)
	}
	m.Name = types.StringValue(g.Name)
	m.Description = types.StringValue(g.Description)
	m.MemberCount = types.Int64Value(g.MemberCount)
	m.CreatedBy = types.StringValue(g.CreatedBy)
	m.CreatedAt = types.StringValue(g.CreatedAt.UTC().Format(time.RFC3339))
}

func (r *GroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan GroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := plan.WorkspaceID.ValueString()
	var g Group
	err := r.client.Do(ctx, "POST", groupsPath(ws), nil, map[string]string{
		"name": plan.Name.ValueString(), "description": plan.Description.ValueString()}, &g)
	if err != nil {
		if client.IsNotFound(err) {
			err = errGroupsAbsent(ws)
		}
		resp.Diagnostics.AddError("Ошибка создания группы", explainGroups(err).Error())
		return
	}
	plan.fromAPI(&g)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *GroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state GroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	g, members, err := getGroup(ctx, r.client, ws, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			if groupsAbsent(ctx, r.client, ws) {
				resp.Diagnostics.AddError("Ошибка чтения группы", errGroupsAbsent(ws).Error())
				return
			}
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Ошибка чтения группы", explainGroups(err).Error())
		return
	}
	if g.MemberCount == 0 {
		g.MemberCount = int64(len(members))
	}
	state.fromAPI(g)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *GroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state GroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var g Group
	if err := r.client.Do(ctx, "PATCH", groupPath(state.WorkspaceID.ValueString(), state.ID.ValueString()), nil,
		map[string]string{"description": plan.Description.ValueString()}, &g); err != nil {
		resp.Diagnostics.AddError("Ошибка изменения группы", explainGroups(err).Error())
		return
	}
	plan.ID = state.ID
	plan.fromAPI(&g)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *GroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state GroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	err := r.client.Do(ctx, "DELETE", groupPath(ws, state.ID.ValueString()), nil, nil, nil)
	if err == nil {
		return
	}
	if client.IsNotFound(err) {
		if groupsAbsent(ctx, r.client, ws) {
			resp.Diagnostics.AddError("Ошибка удаления группы", errGroupsAbsent(ws).Error())
		}
		return
	}
	resp.Diagnostics.AddError("Ошибка удаления группы", explainGroups(err).Error())
}

// ImportState: terraform import h3_iam_group.dev <workspace_id>/<group_id>
func (r *GroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError("Неверный ID для импорта",
			fmt.Sprintf("нужно \"<workspace_id>/<group_id>\", получено %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

// ---- h3_iam_group_member ----

func NewGroupMemberResource() resource.Resource { return &GroupMemberResource{} }

type GroupMemberResource struct{ client *client.Client }

type GroupMemberModel struct {
	ID          types.String `tfsdk:"id"`
	WorkspaceID types.String `tfsdk:"workspace_id"`
	GroupID     types.String `tfsdk:"group_id"`
	UserID      types.String `tfsdk:"user_id"`
	AddedBy     types.String `tfsdk:"added_by"`
	AddedAt     types.String `tfsdk:"added_at"`
}

func (r *GroupMemberResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_group_member"
}

func (r *GroupMemberResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Участник группы `h3_iam_group`: один пользователь workspace (у него должна быть роль в " +
			"workspace или в одном из его проектов). Сервисный аккаунт в группу не входит, роль ему привязывается " +
			"напрямую. Другие участники группы этим ресурсом не затрагиваются. " + GroupAccessNote,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: keep,
				MarkdownDescription: "`<group_id>/<user_id>`"},
			"workspace_id": workspaceIDAttribute("участие"),
			"group_id": schema.StringAttribute{Required: true, PlanModifiers: replace,
				Validators:          []validator.String{common.UUIDValidator()},
				MarkdownDescription: "ID группы (`h3_iam_group.<имя>.id`)"},
			"user_id": schema.StringAttribute{Required: true, PlanModifiers: replace,
				Validators:          []validator.String{common.UUIDValidator()},
				MarkdownDescription: "UUID пользователя"},
			"added_by": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Кто добавил"},
			"added_at": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Когда добавлен (RFC 3339)"},
		},
	}
}

func (r *GroupMemberResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

// find returns the member, nil when the group or the membership is gone.
func (r *GroupMemberResource) find(ctx context.Context, ws, group, user string) (*GroupMember, error) {
	_, members, err := getGroup(ctx, r.client, ws, group)
	if err != nil {
		if client.IsNotFound(err) {
			if groupsAbsent(ctx, r.client, ws) {
				return nil, errGroupsAbsent(ws)
			}
			return nil, nil
		}
		return nil, explainGroups(err)
	}
	for i := range members {
		if strings.EqualFold(members[i].UserID, user) {
			return &members[i], nil
		}
	}
	return nil, nil
}

func (m *GroupMemberModel) fromAPI(gm *GroupMember) {
	m.ID = types.StringValue(m.GroupID.ValueString() + "/" + m.UserID.ValueString())
	m.AddedBy = types.StringValue(gm.AddedBy)
	m.AddedAt = types.StringValue(gm.AddedAt.UTC().Format(time.RFC3339))
}

func (r *GroupMemberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan GroupMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, group, user := plan.WorkspaceID.ValueString(), plan.GroupID.ValueString(), plan.UserID.ValueString()
	if err := r.client.Do(ctx, "POST", groupMembersPath(ws, group), nil, map[string]string{"user_id": user}, nil); err != nil {
		if client.IsNotFound(err) && groupsAbsent(ctx, r.client, ws) {
			err = errGroupsAbsent(ws)
		}
		resp.Diagnostics.AddError("Ошибка добавления участника группы", explainGroups(err).Error())
		return
	}
	gm, err := r.find(ctx, ws, group, user)
	if err != nil {
		resp.Diagnostics.AddError("Ошибка чтения участника группы", err.Error())
		return
	}
	if gm == nil {
		gm = &GroupMember{UserID: user}
	}
	plan.fromAPI(gm)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *GroupMemberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state GroupMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	gm, err := r.find(ctx, state.WorkspaceID.ValueString(), state.GroupID.ValueString(), state.UserID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Ошибка чтения участника группы", err.Error())
		return
	}
	if gm == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(gm)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never called with a change: every argument replaces the membership.
func (r *GroupMemberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan GroupMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *GroupMemberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state GroupMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := state.WorkspaceID.ValueString()
	err := r.client.Do(ctx, "DELETE", groupMemberPath(ws, state.GroupID.ValueString(), state.UserID.ValueString()), nil, nil, nil)
	if err == nil {
		return
	}
	if client.IsNotFound(err) {
		if groupsAbsent(ctx, r.client, ws) {
			resp.Diagnostics.AddError("Ошибка удаления участника группы", errGroupsAbsent(ws).Error())
		}
		return
	}
	resp.Diagnostics.AddError("Ошибка удаления участника группы", explainGroups(err).Error())
}

// ImportState: terraform import h3_iam_group_member.alice <workspace_id>/<group_id>/<user_id>
func (r *GroupMemberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		resp.Diagnostics.AddError("Неверный ID для импорта",
			fmt.Sprintf("нужно \"<workspace_id>/<group_id>/<user_id>\", получено %q", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("user_id"), parts[2])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1]+"/"+parts[2])...)
}

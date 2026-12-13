package iam

import (
	"context"
	"slices"
	"strings"
	"time"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSourceWithConfigure = &GroupsDataSource{}
	_ datasource.DataSourceWithConfigure = &RolesDataSource{}
	_ datasource.DataSourceWithConfigure = &WhoamiDataSource{}
)

func computedString(desc string) schema.StringAttribute {
	return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
}

func strList(l []string) []types.String {
	out := make([]types.String, 0, len(l))
	for _, s := range l {
		out = append(out, types.StringValue(s))
	}
	return out
}

// ---- h3_iam_groups ----

func NewGroupsDataSource() datasource.DataSource { return &GroupsDataSource{} }

type GroupsDataSource struct{ client *client.Client }

type groupData struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	MemberCount types.Int64  `tfsdk:"member_count"`
	CreatedBy   types.String `tfsdk:"created_by"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

type GroupsModel struct {
	WorkspaceID types.String `tfsdk:"workspace_id"`
	Name        types.String `tfsdk:"name"`
	Groups      []groupData  `tfsdk:"groups"`
}

func (d *GroupsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_groups"
}

func (d *GroupsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Группы workspace. " + GroupAccessNote,
		Attributes: map[string]schema.Attribute{
			"workspace_id": schema.StringAttribute{Required: true, Validators: []validator.String{common.UUIDValidator()},
				MarkdownDescription: "ID workspace (UUID)"},
			"name": schema.StringAttribute{Optional: true,
				MarkdownDescription: "Вернуть только группу с этим именем (пустой список, если такой нет)"},
			"groups": schema.ListNestedAttribute{Computed: true, MarkdownDescription: "Группы, по имени",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":           computedString("ID группы"),
					"name":         computedString("Имя"),
					"description":  computedString("Описание"),
					"member_count": schema.Int64Attribute{Computed: true, MarkdownDescription: "Число участников"},
					"created_by":   computedString("Кто создал (UUID пользователя)"),
					"created_at":   computedString("Когда создана (RFC 3339)"),
				}}},
		},
	}
}

func (d *GroupsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *GroupsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg GroupsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := cfg.WorkspaceID.ValueString()
	list, err := listGroups(ctx, d.client, ws)
	if err != nil {
		if client.IsNotFound(err) {
			err = errGroupsAbsent(ws)
		}
		resp.Diagnostics.AddError("Ошибка чтения групп", explainGroups(err).Error())
		return
	}
	slices.SortFunc(list, func(a, b Group) int { return strings.Compare(a.Name, b.Name) })
	name := common.KnownString(cfg.Name)
	out := GroupsModel{WorkspaceID: cfg.WorkspaceID, Name: cfg.Name, Groups: []groupData{}}
	for _, g := range list {
		if name != "" && g.Name != name {
			continue
		}
		out.Groups = append(out.Groups, groupData{
			ID: types.StringValue(g.ID), Name: types.StringValue(g.Name), Description: types.StringValue(g.Description),
			MemberCount: types.Int64Value(g.MemberCount), CreatedBy: types.StringValue(g.CreatedBy),
			CreatedAt: types.StringValue(g.CreatedAt.UTC().Format(time.RFC3339)),
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

// ---- h3_iam_roles ----

func NewRolesDataSource() datasource.DataSource { return &RolesDataSource{} }

type RolesDataSource struct{ client *client.Client }

type roleData struct {
	Code                   types.String   `tfsdk:"code"`
	Scope                  types.String   `tfsdk:"scope"`
	Title                  types.String   `tfsdk:"title"`
	Description            types.String   `tfsdk:"description"`
	Permissions            []types.String `tfsdk:"permissions"`
	Bindable               types.Bool     `tfsdk:"bindable"`
	ServiceAccountBindable types.Bool     `tfsdk:"service_account_bindable"`
	BusinessOnly           types.Bool     `tfsdk:"business_only"`
}

type permissionData struct {
	Code        types.String `tfsdk:"code"`
	Description types.String `tfsdk:"description"`
}

type RolesModel struct {
	Code        types.String     `tfsdk:"code"`
	Roles       []roleData       `tfsdk:"roles"`
	Permissions []permissionData `tfsdk:"permissions"`
}

func (d *RolesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_roles"
}

func (d *RolesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	b := func(desc string) schema.BoolAttribute {
		return schema.BoolAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Каталог встроенных ролей h3llo.cloud и их прав (h3iam `GET /api/iam/v1/roles`). " +
			"Ключу нужен scope `iam:read`.",
		Attributes: map[string]schema.Attribute{
			"code": schema.StringAttribute{Optional: true,
				MarkdownDescription: "Вернуть только роль с этим кодом (пустой список, если такой нет)"},
			"roles": schema.ListNestedAttribute{Computed: true, MarkdownDescription: "Роли в порядке каталога",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"code":        computedString("Код роли, например `PROJ-ADM`"),
					"scope":       computedString("Где действует: `workspace` или `project`"),
					"title":       computedString("Название"),
					"description": computedString("Описание"),
					"permissions": schema.ListAttribute{Computed: true, ElementType: types.StringType,
						MarkdownDescription: "Права роли (`resources.write`, …); пусто — только членство"},
					"bindable":                 b("Можно привязать пользователю или группе (`h3_iam_access_binding`)"),
					"service_account_bindable": b("Можно привязать сервисному аккаунту"),
					"business_only":            b("Действует только в бизнес-workspace"),
				}}},
			"permissions": schema.ListNestedAttribute{Computed: true, MarkdownDescription: "Все права с описанием",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"code":        computedString("Право"),
					"description": computedString("Что оно даёт"),
				}}},
		},
	}
}

func (d *RolesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *RolesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg RolesModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var cat RolesCatalogue
	if err := d.client.Do(ctx, "GET", rolesPath, nil, nil, &cat); err != nil {
		resp.Diagnostics.AddError("Ошибка чтения каталога ролей", explainAccount(err).Error())
		return
	}
	code := strings.ToUpper(common.KnownString(cfg.Code))
	out := RolesModel{Code: cfg.Code, Roles: []roleData{}, Permissions: []permissionData{}}
	for _, r := range cat.Roles {
		if code != "" && r.Code != code {
			continue
		}
		out.Roles = append(out.Roles, roleData{
			Code: types.StringValue(r.Code), Scope: types.StringValue(r.Scope), Title: types.StringValue(r.Title),
			Description: types.StringValue(r.Description), Permissions: strList(r.Permissions),
			Bindable: types.BoolValue(r.Bindable), ServiceAccountBindable: types.BoolValue(r.ServiceAccountBindable),
			BusinessOnly: types.BoolValue(r.BusinessOnly),
		})
	}
	for _, p := range cat.Permissions {
		out.Permissions = append(out.Permissions, permissionData{Code: types.StringValue(p.Code), Description: types.StringValue(p.Description)})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

// ---- h3_iam_whoami ----

func NewWhoamiDataSource() datasource.DataSource { return &WhoamiDataSource{} }

type WhoamiDataSource struct{ client *client.Client }

type whoamiWorkspace struct {
	ID    types.String   `tfsdk:"id"`
	Type  types.String   `tfsdk:"type"`
	Roles []types.String `tfsdk:"roles"`
}

type WhoamiModel struct {
	PrincipalType types.String      `tfsdk:"principal_type"`
	UserID        types.String      `tfsdk:"user_id"`
	Auth          types.String      `tfsdk:"auth"`
	KeyID         types.String      `tfsdk:"key_id"`
	ProjectIDs    []types.String    `tfsdk:"project_ids"`
	Scopes        []types.String    `tfsdk:"scopes"`
	Unscoped      types.Bool        `tfsdk:"unscoped"`
	Workspaces    []whoamiWorkspace `tfsdk:"workspaces"`
}

func (d *WhoamiDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_whoami"
}

func (d *WhoamiDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	list := func(desc string) schema.ListAttribute {
		return schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "От чьего имени работает API-ключ провайдера: пользователь, ключ, его проекты и scopes, " +
			"workspace пользователя и роли в них (h3iam `GET /api/iam/v1/whoami`). Ключу нужен scope `iam:read` " +
			"(ключ без scopes тоже подходит, `unscoped = true`).",
		Attributes: map[string]schema.Attribute{
			"principal_type": computedString("Тип принципала: `user`"),
			"user_id":        computedString("UUID пользователя ключа"),
			"auth":           computedString("Способ входа: `api_key`"),
			"key_id":         computedString("ID ключа"),
			"project_ids":    list("Проекты ключа"),
			"scopes":         list("Scopes ключа"),
			"unscoped": schema.BoolAttribute{Computed: true,
				MarkdownDescription: "У ключа нет scopes: он действует с полными правами владельца"},
			"workspaces": schema.ListNestedAttribute{Computed: true, MarkdownDescription: "Workspace пользователя",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":    computedString("ID workspace"),
					"type":  computedString("`individual` (личный) или `business`"),
					"roles": list("Роли пользователя в workspace"),
				}}},
		},
	}
}

func (d *WhoamiDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *WhoamiDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	var w Whoami
	if err := d.client.Do(ctx, "GET", whoamiPath, nil, nil, &w); err != nil {
		resp.Diagnostics.AddError("Ошибка запроса whoami", explainAccount(err).Error())
		return
	}
	out := WhoamiModel{
		PrincipalType: types.StringValue(w.PrincipalType), UserID: types.StringValue(w.UserID), Auth: types.StringValue(w.Auth),
		KeyID: types.StringValue(""), ProjectIDs: []types.String{}, Scopes: []types.String{}, Unscoped: types.BoolValue(false),
		Workspaces: []whoamiWorkspace{},
	}
	if w.Key != nil {
		out.KeyID = types.StringValue(w.Key.KeyID)
		out.ProjectIDs = strList(w.Key.ProjectIDs)
		out.Scopes = strList(w.Key.Scopes)
		out.Unscoped = types.BoolValue(w.Key.Unscoped)
	}
	for _, ws := range w.Workspaces {
		out.Workspaces = append(out.Workspaces, whoamiWorkspace{ID: types.StringValue(ws.ID), Type: types.StringValue(ws.Type), Roles: strList(ws.Roles)})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

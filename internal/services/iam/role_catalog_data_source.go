package iam

import (
	"context"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSourceWithConfigure = &RoleCatalogDataSource{}

// ---- h3_iam_role_catalog ----

func NewRoleCatalogDataSource() datasource.DataSource { return &RoleCatalogDataSource{} }

type RoleCatalogDataSource struct{ client *client.Client }

type catalogRoleData struct {
	ID            types.String `tfsdk:"id"`
	Kind          types.String `tfsdk:"kind"`
	Title         types.String `tfsdk:"title"`
	Description   types.String `tfsdk:"description"`
	Service       types.String `tfsdk:"service"`
	Permissions   []string     `tfsdk:"permissions"`
	Rights        []string     `tfsdk:"rights"`
	Scopes        []string     `tfsdk:"scopes"`
	ResourceTypes []string     `tfsdk:"resource_types"`
	BindVia       types.String `tfsdk:"bind_via"`
}

type catalogPermissionData struct {
	ID          types.String `tfsdk:"id"`
	Service     types.String `tfsdk:"service"`
	Verb        types.String `tfsdk:"verb"`
	Title       types.String `tfsdk:"title"`
	Description types.String `tfsdk:"description"`
}

type RoleCatalogModel struct {
	WorkspaceID types.String            `tfsdk:"workspace_id"`
	Kind        types.String            `tfsdk:"kind"`
	Roles       []catalogRoleData       `tfsdk:"roles"`
	Permissions []catalogPermissionData `tfsdk:"permissions"`
}

func (d *RoleCatalogDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_role_catalog"
}

func (d *RoleCatalogDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	list := func(desc string) schema.ListAttribute {
		return schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Каталог ролей workspace: роли матрицы (OWNER, PROJ-ADM …), примитивные `viewer` / " +
			"`editor` / `admin`, сервисные `<сервис>.viewer|editor|admin` и кастомные `custom.<имя>`, а также права, " +
			"из которых они собраны. " + RolesAccessNote,
		Attributes: map[string]schema.Attribute{
			"workspace_id": schema.StringAttribute{Required: true, MarkdownDescription: "ID workspace (UUID)",
				Validators: workspaceIDAttribute("").Validators},
			"kind": schema.StringAttribute{Optional: true,
				MarkdownDescription: "Только роли вида: `workspace`, `project`, `service`, `primitive` или `custom`"},
			"roles": schema.ListNestedAttribute{Computed: true, MarkdownDescription: "Роли",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":             str("ID роли для привязки (`s3.viewer`, `custom.ci` …)"),
					"kind":           str("Вид роли"),
					"title":          str("Название"),
					"description":    str("Описание"),
					"service":        str("Сервис сервисной роли"),
					"permissions":    list("Права роли (`<сервис>:<действие>`)"),
					"rights":         list("Права матрицы cpm (для ролей матрицы)"),
					"scopes":         list("Где роль можно выдать: `workspace`, `project`, `resource`"),
					"resource_types": list("Типы ресурсов SRN, на которые роль можно выдать"),
					"bind_via":       str("Чем выдаётся: `role-bindings` (`h3_iam_role_binding`) или `access-bindings`"),
				}}},
			"permissions": schema.ListNestedAttribute{Computed: true, MarkdownDescription: "Каталог прав",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":          str("Право (`s3:read`)"),
					"service":     str("Сервис"),
					"verb":        str("Действие"),
					"title":       str("Название"),
					"description": str("Описание"),
				}}},
		},
	}
}

func (d *RoleCatalogDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func (d *RoleCatalogDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg RoleCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws := cfg.WorkspaceID.ValueString()
	var out struct {
		Roles       []CatalogRole       `json:"roles"`
		Permissions []CatalogPermission `json:"permissions"`
	}
	if err := d.client.Do(ctx, "GET", wsRoleCatalogPath(ws), nil, nil, &out); err != nil {
		if client.IsNotFound(err) {
			resp.Diagnostics.AddError("Ошибка чтения каталога ролей", errRolesAbsent(ws).Error())
			return
		}
		resp.Diagnostics.AddError("Ошибка чтения каталога ролей", explainRoles(err).Error())
		return
	}
	kind := common.KnownString(cfg.Kind)
	cfg.Roles = []catalogRoleData{}
	for _, r := range out.Roles {
		if kind != "" && r.Kind != kind {
			continue
		}
		cfg.Roles = append(cfg.Roles, catalogRoleData{ID: types.StringValue(r.ID), Kind: types.StringValue(r.Kind),
			Title: types.StringValue(r.Title), Description: types.StringValue(r.Description), Service: types.StringValue(r.Service),
			Permissions: nonNilStrings(r.Permissions), Rights: nonNilStrings(r.Rights), Scopes: nonNilStrings(r.Scopes),
			ResourceTypes: nonNilStrings(r.ResourceTypes), BindVia: types.StringValue(r.BindVia)})
	}
	cfg.Permissions = []catalogPermissionData{}
	for _, p := range out.Permissions {
		cfg.Permissions = append(cfg.Permissions, catalogPermissionData{ID: types.StringValue(p.ID), Service: types.StringValue(p.Service),
			Verb: types.StringValue(p.Verb), Title: types.StringValue(p.Title), Description: types.StringValue(p.Description)})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}

package alb

import (
	"context"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource              = &WAFCatalogDataSource{}
	_ datasource.DataSourceWithConfigure = &WAFCatalogDataSource{}
)

// apiCatalog is GET /advanced/waf/catalog.
type apiCatalog struct {
	Versions []struct {
		Version string `json:"version"`
		Default bool   `json:"default"`
	} `json:"versions"`
	Groups []struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		Description string `json:"description"`
		RuleRange   string `json:"ruleRange"`
	} `json:"groups"`
	Actions []string `json:"actions"`
}

type CatalogVersionModel struct {
	Version types.String `tfsdk:"version"`
	Default types.Bool   `tfsdk:"default"`
}

type CatalogGroupModel struct {
	ID          types.String `tfsdk:"id"`
	Title       types.String `tfsdk:"title"`
	Description types.String `tfsdk:"description"`
	RuleRange   types.String `tfsdk:"rule_range"`
}

type WAFCatalogModel struct {
	ProjectID      types.String          `tfsdk:"project_id"`
	DefaultVersion types.String          `tfsdk:"default_version"`
	Versions       []CatalogVersionModel `tfsdk:"versions"`
	Groups         []CatalogGroupModel   `tfsdk:"groups"`
	Actions        types.List            `tfsdk:"actions"`
}

func NewWAFCatalogDataSource() datasource.DataSource { return &WAFCatalogDataSource{} }

type WAFCatalogDataSource struct{ client *client.Client }

func (d *WAFCatalogDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_waf_catalog"
}

func (d *WAFCatalogDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, Computed: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Каталог управляемых правил WAF для ALB (волна W1): версии набора OWASP CRS для " +
			"`waf.ruleset_version` и группы правил для `waf.managed_group` ресурсов `h3_alb` и `h3_waf_profile`.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.StringAttribute{Optional: true, Computed: true,
				MarkdownDescription: "ID проекта (UUID); по умолчанию — проект провайдера."},
			"default_version": str("Версия, за которой следует `ruleset_version = \"default\"`."),
			"versions": schema.ListNestedAttribute{MarkdownDescription: "Доступные версии набора правил.", Computed: true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"version": str("Версия, например `4.25`."),
					"default": schema.BoolAttribute{MarkdownDescription: "Версия по умолчанию.", Computed: true},
				}}},
			"groups": schema.ListNestedAttribute{MarkdownDescription: "Группы управляемых правил.", Computed: true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":          str("ID группы для `managed_group.group`."),
					"title":       str("Название."),
					"description": str("Описание."),
					"rule_range":  str("Диапазон ID правил OWASP CRS группы."),
				}}},
			"actions": schema.ListAttribute{MarkdownDescription: "Допустимые `managed_group.action`.", ElementType: types.StringType, Computed: true},
		},
	}
}

func (d *WAFCatalogDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *WAFCatalogModel) fromAPI(c *apiCatalog) {
	m.DefaultVersion = types.StringNull()
	m.Versions = make([]CatalogVersionModel, 0, len(c.Versions))
	for _, v := range c.Versions {
		m.Versions = append(m.Versions, CatalogVersionModel{Version: types.StringValue(v.Version), Default: types.BoolValue(v.Default)})
		if v.Default && v.Version != rulesetDefault {
			m.DefaultVersion = types.StringValue(v.Version)
		}
	}
	m.Groups = make([]CatalogGroupModel, 0, len(c.Groups))
	for _, g := range c.Groups {
		m.Groups = append(m.Groups, CatalogGroupModel{ID: types.StringValue(g.ID), Title: types.StringValue(g.Title),
			Description: types.StringValue(g.Description), RuleRange: types.StringValue(g.RuleRange)})
	}
	actions := c.Actions
	if actions == nil {
		actions = []string{}
	}
	m.Actions, _ = types.ListValueFrom(context.Background(), types.StringType, actions)
}

func (d *WAFCatalogDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m WAFCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pid, ok := common.DataSourceProjectID(d.client, m.ProjectID, resp)
	if !ok {
		return
	}
	m.ProjectID = types.StringValue(pid)
	var c apiCatalog
	if err := d.client.Do(ctx, "GET", apiBase+"/waf/catalog", map[string]string{"projectId": pid}, nil, &c); err != nil {
		resp.Diagnostics.AddError("Error reading WAF catalog", err.Error())
		return
	}
	m.fromAPI(&c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

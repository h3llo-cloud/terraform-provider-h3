package kms

import (
	"context"
	"strconv"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSourceWithConfigure = &PublicKeyDataSource{}

func NewPublicKeyDataSource() datasource.DataSource { return &PublicKeyDataSource{} }

type PublicKeyDataSource struct{ client *client.Client }

type publicKeyModel struct {
	ProjectID  types.String `tfsdk:"project_id"`
	Name       types.String `tfsdk:"name"`
	Version    types.Int64  `tfsdk:"version"`
	PublicKey  types.String `tfsdk:"public_key"`
	KeyVersion types.Int64  `tfsdk:"key_version"`
}

func (d *PublicKeyDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_kms_public_key"
}

func (d *PublicKeyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Публичный ключ асимметричного ключа KMS (`rsa-3072`, `ecdsa-p256`) в формате PEM — " +
			"чтобы проверять подписи вне платформы. У ключа `aes256-gcm` публичного ключа нет.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.StringAttribute{Optional: true, Computed: true,
				MarkdownDescription: "ID проекта (UUID). Если не задан, берётся `project_id` провайдера (`H3_PROJECT_ID`)."},
			"name": schema.StringAttribute{Required: true, MarkdownDescription: "Имя ключа KMS"},
			"version": schema.Int64Attribute{Optional: true,
				MarkdownDescription: "Версия ключа; не задана — текущая (основная) версия"},
			"public_key":  schema.StringAttribute{Computed: true, MarkdownDescription: "Публичный ключ, PEM"},
			"key_version": schema.Int64Attribute{Computed: true, MarkdownDescription: "Версия, чей публичный ключ получен"},
		},
	}
}

func (d *PublicKeyDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *PublicKeyDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m publicKeyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project, ok := common.DataSourceProjectID(d.client, m.ProjectID, resp)
	if !ok {
		return
	}
	q := projectQuery(project)
	if v := common.KnownInt64(m.Version); v != 0 {
		if v < 1 {
			resp.Diagnostics.AddAttributeError(path.Root("version"), "Недопустимая версия", "версия — целое число от 1")
			return
		}
		q["version"] = strconv.FormatInt(v, 10)
	}
	var out publicKeyResponse
	if err := d.client.Do(ctx, "GET", keyPath(m.Name.ValueString())+"/public-key", q, nil, &out); err != nil {
		resp.Diagnostics.AddError("Ошибка чтения публичного ключа KMS", explain(err).Error())
		return
	}
	m.ProjectID = types.StringValue(project)
	m.PublicKey = types.StringValue(out.PublicKey)
	m.KeyVersion = types.Int64Value(out.KeyVersion)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

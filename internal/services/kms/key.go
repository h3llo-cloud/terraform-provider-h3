package kms

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigure      = &KeyResource{}
	_ resource.ResourceWithImportState    = &KeyResource{}
	_ resource.ResourceWithModifyPlan     = &KeyResource{}
	_ resource.ResourceWithValidateConfig = &KeyResource{}
)

func NewKeyResource() resource.Resource { return &KeyResource{} }

type KeyResource struct{ client *client.Client }

type KeyModel struct {
	ID                   types.String `tfsdk:"id"`
	ProjectID            types.String `tfsdk:"project_id"`
	Name                 types.String `tfsdk:"name"`
	Algorithm            types.String `tfsdk:"algorithm"`
	RotationPeriod       types.String `tfsdk:"rotation_period"`
	DeletionProtection   types.Bool   `tfsdk:"deletion_protection"`
	PrimaryVersion       types.Int64  `tfsdk:"primary_version"`
	MinDecryptionVersion types.Int64  `tfsdk:"min_decryption_version"`
	Versions             types.List   `tfsdk:"versions"`
}

var versionAttrTypes = map[string]attr.Type{"version": types.Int64Type, "created_at": types.StringType}

func (r *KeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_kms_key"
}

func (r *KeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Ключ KMS проекта (PREVIEW): симметричный ключ для шифрования и ключей данных " +
			"(`aes256-gcm`) или асимметричный для подписи (`rsa-3072`, `ecdsa-p256`). Материал ключа не покидает " +
			"платформу: шифрование, расшифрование и подпись выполняются через API, CLI `h3 kms` или консоль. " +
			"Ключ защищён от удаления по умолчанию (`deletion_protection = true`). Тарифицируется по Тарифам, подраздел 2.11.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: "ID ресурса: имя ключа",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "ID проекта (UUID). Если не задан, берётся `project_id` провайдера (`H3_PROJECT_ID`). " +
					"Смена проекта пересоздаёт ключ.",
				Optional: true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{Required: true, PlanModifiers: replace,
				MarkdownDescription: "Имя ключа, уникальное в проекте: 1–128 символов из латинских букв, цифр, `_`, `.` и `-`, " +
					"начинается с буквы или цифры. Смена имени пересоздаёт ключ — старый ключ удаляется, " +
					"и его шифротексты больше не расшифровать."},
			"algorithm": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(DefaultAlgorithm),
				PlanModifiers: replace,
				MarkdownDescription: "Тип ключа: `aes256-gcm` (по умолчанию; шифрование, перешифрование, ключи данных), " +
					"`rsa-3072` или `ecdsa-p256` (подпись и проверка, публичный ключ). Смена пересоздаёт ключ."},
			"rotation_period": schema.StringAttribute{Optional: true,
				MarkdownDescription: "Период автоматической ротации, длительность Go: например `720h` (30 дней). " +
					"От `24h` до `87600h`; не задан или `0` — без автоматической ротации. Меняется без пересоздания. " +
					"Старые версии остаются для расшифрования и проверки подписи."},
			"deletion_protection": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true),
				MarkdownDescription: "Защита от удаления (по умолчанию `true`). Чтобы удалить ключ, сначала задайте `false` и " +
					"выполните `apply`. Меняется без пересоздания."},
			"primary_version": schema.Int64Attribute{Computed: true,
				MarkdownDescription: "Текущая (основная) версия: ей шифруются и подписываются новые данные"},
			"min_decryption_version": schema.Int64Attribute{Computed: true,
				MarkdownDescription: "Минимальная версия, шифротексты которой ещё расшифровываются"},
			"versions": schema.ListNestedAttribute{Computed: true,
				MarkdownDescription: "Версии ключа по возрастанию",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"version":    schema.Int64Attribute{Computed: true, MarkdownDescription: "Номер версии"},
					"created_at": schema.StringAttribute{Computed: true, MarkdownDescription: "Когда создана (RFC 3339)"},
				}}},
		},
	}
}

func (r *KeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *KeyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg KeyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if n := common.KnownString(cfg.Name); n != "" && !ValidName(n) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Недопустимое имя ключа",
			fmt.Sprintf("%q: 1–128 символов из A-Z, a-z, 0-9, `_`, `.`, `-`; первый символ — буква или цифра; без `..`", n))
	}
	if a := common.KnownString(cfg.Algorithm); a != "" && !slices.Contains(Algorithms, a) {
		resp.Diagnostics.AddAttributeError(path.Root("algorithm"), "Недопустимый тип ключа",
			fmt.Sprintf("%q: допустимы %s", a, strings.Join(Algorithms, ", ")))
	}
	if p := common.KnownString(cfg.RotationPeriod); p != "" {
		if _, err := ParsePeriod(p); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("rotation_period"), "Недопустимый период ротации", err.Error())
		}
	}
}

func (r *KeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	common.DefaultProjectID(ctx, r.client, req, resp)
}

// fromAPI maps a key to the model. rotation_period keeps the configured
// spelling when it means the same period ("720h" vs "720h0m0s", null vs "0").
func (m *KeyModel) fromAPI(k *Key) {
	m.ID = types.StringValue(k.Name)
	m.Name = types.StringValue(k.Name)
	m.Algorithm = types.StringValue(k.Algorithm)
	m.DeletionProtection = types.BoolValue(k.DeletionProtection)
	m.PrimaryVersion = types.Int64Value(k.PrimaryVersion)
	m.MinDecryptionVersion = types.Int64Value(k.MinDecryptionVersion)
	if prior := common.KnownString(m.RotationPeriod); !samePeriod(prior, k.RotationPeriod) {
		m.RotationPeriod = common.OptString(shortPeriod(k.RotationPeriod))
	}
	elems := make([]attr.Value, 0, len(k.Versions))
	for _, v := range k.Versions {
		elems = append(elems, types.ObjectValueMust(versionAttrTypes, map[string]attr.Value{
			"version":    types.Int64Value(v.Version),
			"created_at": types.StringValue(v.CreatedAt.UTC().Format(time.RFC3339)),
		}))
	}
	m.Versions = types.ListValueMust(types.ObjectType{AttrTypes: versionAttrTypes}, elems)
}

func (r *KeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan KeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := plan.ProjectID.ValueString()
	protect := plan.DeletionProtection.ValueBool()
	body := createKeyRequest{Name: plan.Name.ValueString(), Algorithm: plan.Algorithm.ValueString(), DeletionProtection: &protect}
	if p := common.KnownString(plan.RotationPeriod); p != "" && p != "0" {
		body.RotationPeriod = p
	}
	var k Key
	if err := r.client.Do(ctx, "POST", keysPath, projectQuery(project), body, &k); err != nil {
		if client.IsNotFound(err) {
			resp.Diagnostics.AddError("Ошибка создания ключа KMS", errAPIAbsent(project).Error())
			return
		}
		resp.Diagnostics.AddError("Ошибка создания ключа KMS", explain(err).Error())
		return
	}
	plan.fromAPI(&k)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *KeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state KeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := state.ProjectID.ValueString()
	var k Key
	if err := r.client.Do(ctx, "GET", keyPath(state.ID.ValueString()), projectQuery(project), nil, &k); err != nil {
		if client.IsNotFound(err) {
			if apiAbsent(ctx, r.client, project) {
				resp.Diagnostics.AddError("Ошибка чтения ключа KMS", errAPIAbsent(project).Error())
				return
			}
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Ошибка чтения ключа KMS", explain(err).Error())
		return
	}
	state.fromAPI(&k)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *KeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state KeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var body updateKeyRequest
	if p := common.KnownString(plan.RotationPeriod); !samePeriod(p, common.KnownString(state.RotationPeriod)) {
		if p == "" {
			p = "0"
		}
		body.RotationPeriod = &p
	}
	if dp := plan.DeletionProtection.ValueBool(); dp != state.DeletionProtection.ValueBool() {
		body.DeletionProtection = &dp
	}
	project := state.ProjectID.ValueString()
	name := state.ID.ValueString()
	var k Key
	if body == (updateKeyRequest{}) {
		if err := r.client.Do(ctx, "GET", keyPath(name), projectQuery(project), nil, &k); err != nil {
			resp.Diagnostics.AddError("Ошибка чтения ключа KMS", explain(err).Error())
			return
		}
	} else if err := r.client.Do(ctx, "PATCH", keyPath(name), projectQuery(project), body, &k); err != nil {
		resp.Diagnostics.AddError("Ошибка изменения ключа KMS", explain(err).Error())
		return
	}
	plan.fromAPI(&k)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *KeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state KeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := state.ProjectID.ValueString()
	err := r.client.Do(ctx, "DELETE", keyPath(state.ID.ValueString()), projectQuery(project), nil, nil)
	if err == nil {
		return
	}
	if client.IsNotFound(err) {
		if apiAbsent(ctx, r.client, project) {
			resp.Diagnostics.AddError("Ошибка удаления ключа KMS", errAPIAbsent(project).Error())
		}
		return
	}
	resp.Diagnostics.AddError("Ошибка удаления ключа KMS", explain(err).Error())
}

// ImportState: terraform import h3_kms_key.orders <project_id>/<name>
func (r *KeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, name, err := common.ImportProjectScoped(req.ID, "<name>")
	if err != nil {
		resp.Diagnostics.AddError("Неверный ID для импорта", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), project)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), name)...)
}

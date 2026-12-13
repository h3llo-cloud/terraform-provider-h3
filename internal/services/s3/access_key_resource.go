package s3

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"h3terraform/internal/client"
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

var (
	_ resource.ResourceWithConfigure      = &AccessKeyResource{}
	_ resource.ResourceWithImportState    = &AccessKeyResource{}
	_ resource.ResourceWithModifyPlan     = &AccessKeyResource{}
	_ resource.ResourceWithValidateConfig = &AccessKeyResource{}
)

func NewAccessKeyResource() resource.Resource { return &AccessKeyResource{} }

type AccessKeyResource struct{ client *client.Client }

type AccessKeyModel struct {
	ID               types.String `tfsdk:"id"`
	ProjectID        types.String `tfsdk:"project_id"`
	Name             types.String `tfsdk:"name"`
	Description      types.String `tfsdk:"description"`
	Access           types.String `tfsdk:"access"`
	Scope            types.Object `tfsdk:"scope"`
	ExpiresAt        types.String `tfsdk:"expires_at"`
	IgnorePublicACLs types.Bool   `tfsdk:"ignore_public_acls"`
	Enabled          types.Bool   `tfsdk:"enabled"`
	KeyID            types.String `tfsdk:"key_id"`
	AccessKeyID      types.String `tfsdk:"access_key_id"`
	SecretAccessKey  types.String `tfsdk:"secret_access_key"`
	EndpointURL      types.String `tfsdk:"endpoint_url"`
	Permissions      types.List   `tfsdk:"permissions"`
	Status           types.String `tfsdk:"status"`
	CreatedAt        types.String `tfsdk:"created_at"`
}

type scopeModel struct {
	Type    types.String `tfsdk:"type"`
	Buckets types.Set    `tfsdk:"buckets"`
	Prefix  types.String `tfsdk:"prefix"`
}

var objectAsOptions = basetypes.ObjectAsOptions{}

var scopeAttrTypes = map[string]attr.Type{
	"type":    types.StringType,
	"buckets": types.SetType{ElemType: types.StringType},
	"prefix":  types.StringType,
}

func (r *AccessKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_s3_access_key"
}

func (r *AccessKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Ключ доступа S3 проекта со своим уровнем доступа и областью бакетов. " +
			"Секрет (`secret_access_key`) API отдаёт один раз, при создании; провайдер хранит его в состоянии как " +
			"чувствительное значение, после импорта его нет. Имя, описание, доступ, область, срок и `enabled` меняются " +
			"на месте, секрет при этом не меняется; `ignore_public_acls` и `project_id` пересоздают ключ (новый секрет). " +
			"Удаление ресурса отзывает ключ сразу и безвозвратно. Для плановой ротации используйте `replace_triggered_by` " +
			"или `terraform apply -replace`. Ключу API нужны scope `s3-keys:read`, `s3-keys:write`, `s3-keys:delete` и " +
			"`s3:read`, `s3:write`, `s3:delete` (шлюз проверяет `s3:<уровень>` по пути); одни `*` и `s3:*` управление ключами не дают. Ключ не создаёт и не удаляет бакеты и не меняет их политику, " +
			"ACL, CORS и lifecycle. Импорт: `<project_id>/<key_id>`.",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "ID ресурса: `key_id`"},
			"project_id": common.ProjectIDAttribute("key"),
			"name": schema.StringAttribute{Required: true,
				MarkdownDescription: "Имя ключа: `a-z`, `0-9` и `-`, до 63 символов, уникально среди живых ключей проекта. " +
					"Меняется на месте."},
			"description": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				MarkdownDescription: "Описание. Меняется на месте."},
			"access": schema.StringAttribute{Required: true,
				MarkdownDescription: "Уровень доступа: `full` (список, чтение, загрузка, удаление объектов), `read_only` " +
					"(список и чтение), `write_only` (только загрузка: ни чтения, ни списка, ни удаления, даже своих объектов), " +
					"`read_write` (список, чтение, загрузка, без удаления). Меняется на месте."},
			"scope": schema.SingleNestedAttribute{Required: true,
				MarkdownDescription: "Область ключа. Меняется на месте (заменяется целиком).",
				Attributes: map[string]schema.Attribute{
					"type": schema.StringAttribute{Required: true,
						MarkdownDescription: "`all` — все бакеты проекта, в том числе новые; `buckets` — бакеты из `buckets` " +
							"(1–20); `prefix` — один бакет из `buckets` и только ключи объектов под `prefix`."},
					"buckets": schema.SetAttribute{ElementType: types.StringType, Optional: true,
						MarkdownDescription: "Имена бакетов: для `buckets` — от 1 до 20, для `prefix` — ровно один, для `all` не задаётся."},
					"prefix": schema.StringAttribute{Optional: true,
						MarkdownDescription: "Префикс ключей объектов для `type = \"prefix\"`, например `logs/`. Список объектов " +
							"работает только с этим префиксом (`aws s3 ls s3://bucket/logs/`)."},
				}},
			"expires_at": schema.StringAttribute{Optional: true,
				MarkdownDescription: "Когда ключ перестанет работать (RFC 3339, например `2027-03-01T00:00:00Z`). " +
					"Не задан — без срока. Меняется на месте; истёкший ключ не меняется, только пересоздаётся."},
			"ignore_public_acls": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
				MarkdownDescription: "Бакеты ключа игнорируют публичные ACL (Public Access Block IgnorePublicAcls): ключ, который " +
					"может писать, не сделает свои загрузки публичными через canned ACL. Бакеты, открытые переключателем в " +
					"консоли, продолжают работать. При создании API принимает его только для `full`, `write_only`, `read_write`. Смена " +
					"пересоздаёт ключ."},
			"enabled": schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true),
				MarkdownDescription: "`false` приостанавливает ключ (запросы S3 с ним отклоняются), `true` включает обратно. " +
					"Обратимо, секрет не меняется."},
			"key_id":        schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "ID ключа в API (12 символов `a-z0-9`)"},
			"access_key_id": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Access key ID для S3"},
			"secret_access_key": schema.StringAttribute{Computed: true, Sensitive: true, PlanModifiers: keep,
				MarkdownDescription: "Secret access key. Известен только после создания этим Terraform; после импорта пусто."},
			"endpoint_url": schema.StringAttribute{Computed: true, PlanModifiers: keep,
				MarkdownDescription: "Адрес S3 API (из ответа на создание; после импорта пусто)"},
			"permissions": schema.ListAttribute{ElementType: types.StringType, Computed: true,
				MarkdownDescription: "Флаги за уровнем доступа: `list`, `read`, `write`, `delete`"},
			"status": schema.StringAttribute{Computed: true,
				MarkdownDescription: "`active`, `disabled` или `expired` (отозванный ключ пропадает из состояния и создаётся заново)"},
			"created_at": schema.StringAttribute{Computed: true, PlanModifiers: keep, MarkdownDescription: "Когда создан (RFC 3339)"},
		},
	}
}

func (r *AccessKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = common.ClientFrom(req.ProviderData, &resp.Diagnostics)
}

func (m *AccessKeyModel) scope(ctx context.Context, diags *diag.Diagnostics) (scopeModel, bool) {
	var s scopeModel
	if m.Scope.IsNull() || m.Scope.IsUnknown() {
		return s, false
	}
	diags.Append(m.Scope.As(ctx, &s, objectAsOptions)...)
	return s, !diags.HasError()
}

func (s scopeModel) buckets(ctx context.Context, diags *diag.Diagnostics) ([]string, bool) {
	if s.Buckets.IsUnknown() {
		return nil, false
	}
	var out []string
	if !s.Buckets.IsNull() {
		// Elements may be unknown at validate time (a bucket created in the same apply).
		for _, e := range s.Buckets.Elements() {
			v, ok := e.(types.String)
			if !ok || v.IsUnknown() {
				return nil, false
			}
			out = append(out, v.ValueString())
		}
	}
	sort.Strings(out)
	return out, true
}

func (s scopeModel) api(ctx context.Context, diags *diag.Diagnostics) AccessKeyScope {
	b, _ := s.buckets(ctx, diags)
	if b == nil {
		b = []string{}
	}
	return AccessKeyScope{Type: s.Type.ValueString(), Buckets: b, Prefix: common.KnownString(s.Prefix)}
}

func (r *AccessKeyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg AccessKeyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if n := common.KnownString(cfg.Name); n != "" && !ValidAccessKeyName(n) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Недопустимое имя ключа",
			fmt.Sprintf("%q: 1–63 символа из a-z, 0-9 и -", n))
	}
	access := common.KnownString(cfg.Access)
	if access != "" && !slices.Contains(AccessLevels, access) {
		resp.Diagnostics.AddAttributeError(path.Root("access"), "Недопустимый уровень доступа",
			fmt.Sprintf("%q: допустимы %s", access, strings.Join(AccessLevels, ", ")))
	}
	if v := common.KnownString(cfg.ExpiresAt); v != "" {
		if _, err := time.Parse(time.RFC3339, v); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("expires_at"), "Неверная дата",
				fmt.Sprintf("%q: нужен формат RFC 3339, например 2027-03-01T00:00:00Z", v))
		}
	}
	s, ok := cfg.scope(ctx, &resp.Diagnostics)
	if !ok || s.Type.IsUnknown() {
		return
	}
	st := s.Type.ValueString()
	sp := path.Root("scope")
	if !slices.Contains(ScopeTypes, st) {
		resp.Diagnostics.AddAttributeError(sp.AtName("type"), "Недопустимый тип области",
			fmt.Sprintf("%q: допустимы %s", st, strings.Join(ScopeTypes, ", ")))
		return
	}
	buckets, known := s.buckets(ctx, &resp.Diagnostics)
	prefix := common.KnownString(s.Prefix)
	switch st {
	case "all":
		if known && len(buckets) > 0 || prefix != "" {
			resp.Diagnostics.AddAttributeError(sp, "Лишние поля области", "Для type = \"all\" buckets и prefix не задаются")
		}
	case "buckets":
		if known && (len(buckets) < 1 || len(buckets) > MaxBucketsPerKey) {
			resp.Diagnostics.AddAttributeError(sp.AtName("buckets"), "Неверное число бакетов",
				fmt.Sprintf("Для type = \"buckets\" нужно от 1 до %d бакетов, задано %d", MaxBucketsPerKey, len(buckets)))
		}
		if prefix != "" {
			resp.Diagnostics.AddAttributeError(sp.AtName("prefix"), "prefix только для type = \"prefix\"",
				"Для ключа на часть бакета задайте type = \"prefix\" и ровно один бакет")
		}
	case "prefix":
		if known && len(buckets) != 1 {
			resp.Diagnostics.AddAttributeError(sp.AtName("buckets"), "Нужен ровно один бакет",
				fmt.Sprintf("Для type = \"prefix\" нужен ровно один бакет, задано %d", len(buckets)))
		}
		if !s.Prefix.IsUnknown() && prefix == "" {
			resp.Diagnostics.AddAttributeError(sp.AtName("prefix"), "Нужен prefix", "Для type = \"prefix\" задайте prefix, например \"logs/\"")
		}
	}
}

// ModifyPlan fills project_id and marks a change of an expired key as a replacement (the API refuses to change it).
func (r *AccessKeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	common.DefaultProjectID(ctx, r.client, req, resp)
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state AccessKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	changed := map[string]bool{
		"name":        !plan.Name.Equal(state.Name),
		"description": !plan.Description.Equal(state.Description),
		"access":      !plan.Access.Equal(state.Access),
		"scope":       !plan.Scope.Equal(state.Scope),
		"expires_at":  !plan.ExpiresAt.Equal(state.ExpiresAt),
		"enabled":     !plan.Enabled.Equal(state.Enabled),
	}
	anyChange := false
	for _, c := range changed {
		anyChange = anyChange || c
	}
	if !anyChange {
		return
	}
	if state.Status.ValueString() == "expired" {
		for name, c := range changed {
			if c {
				resp.RequiresReplace = append(resp.RequiresReplace, path.Root(name))
			}
		}
		return
	}
	if changed["access"] {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("permissions"), types.ListUnknown(types.StringType))...)
	} else {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("permissions"), state.Permissions)...)
	}
}

// fromAPI maps a key to the model. expires_at keeps the configured spelling of the same instant; the scope keeps
// a configured empty bucket set and an unset prefix.
func (m *AccessKeyModel) fromAPI(ctx context.Context, k *AccessKey, diags *diag.Diagnostics) {
	m.ID = types.StringValue(k.KeyID)
	m.KeyID = types.StringValue(k.KeyID)
	if k.ProjectID != "" {
		m.ProjectID = types.StringValue(k.ProjectID)
	}
	m.Name = types.StringValue(k.Name)
	m.Description = types.StringValue(k.Description)
	m.Access = types.StringValue(k.Access)
	m.AccessKeyID = types.StringValue(k.AccessKeyID)
	m.Status = types.StringValue(k.Status)
	m.Enabled = types.BoolValue(k.Status != "disabled")
	m.IgnorePublicACLs = types.BoolValue(k.IgnorePublicACLs)
	m.CreatedAt = common.OptString(k.CreatedAt)
	if k.SecretAccessKey != "" {
		m.SecretAccessKey = types.StringValue(k.SecretAccessKey)
	} else if m.SecretAccessKey.IsUnknown() {
		m.SecretAccessKey = types.StringNull()
	}
	if k.EndpointURL != "" {
		m.EndpointURL = types.StringValue(k.EndpointURL)
	} else if m.EndpointURL.IsUnknown() {
		m.EndpointURL = types.StringNull()
	}
	perms, d := types.ListValueFrom(ctx, types.StringType, nonNil(k.Permissions))
	diags.Append(d...)
	m.Permissions = perms

	switch {
	case k.ExpiresAt == nil || *k.ExpiresAt == "":
		m.ExpiresAt = types.StringNull()
	case !sameInstant(common.KnownString(m.ExpiresAt), *k.ExpiresAt):
		m.ExpiresAt = types.StringValue(*k.ExpiresAt)
	}

	prior, hadPrior := m.scope(ctx, diags)
	s := scopeModel{Type: types.StringValue(k.Scope.Type), Prefix: common.OptString(k.Scope.Prefix)}
	if len(k.Scope.Buckets) == 0 {
		s.Buckets = types.SetNull(types.StringType)
		if hadPrior && !prior.Buckets.IsNull() && !prior.Buckets.IsUnknown() && len(prior.Buckets.Elements()) == 0 {
			s.Buckets = prior.Buckets
		}
	} else {
		b, d := types.SetValueFrom(ctx, types.StringType, k.Scope.Buckets)
		diags.Append(d...)
		s.Buckets = b
	}
	if k.Scope.Prefix == "" && hadPrior && !prior.Prefix.IsNull() && !prior.Prefix.IsUnknown() && prior.Prefix.ValueString() == "" {
		s.Prefix = prior.Prefix
	}
	obj, d := types.ObjectValueFrom(ctx, scopeAttrTypes, s)
	diags.Append(d...)
	m.Scope = obj
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func sameInstant(a, b string) bool {
	ta, ea := time.Parse(time.RFC3339, a)
	tb, eb := time.Parse(time.RFC3339, b)
	return ea == nil && eb == nil && ta.Equal(tb)
}

func (r *AccessKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan AccessKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	s, _ := plan.scope(ctx, &resp.Diagnostics)
	body := createAccessKeyRequest{
		Name:             plan.Name.ValueString(),
		Description:      plan.Description.ValueString(),
		Access:           plan.Access.ValueString(),
		Scope:            s.api(ctx, &resp.Diagnostics),
		IgnorePublicACLs: plan.IgnorePublicACLs.ValueBool(),
	}
	if e := common.KnownString(plan.ExpiresAt); e != "" {
		body.ExpiresAt = &e
	}
	if resp.Diagnostics.HasError() {
		return
	}
	project := plan.ProjectID.ValueString()
	k, err := createAccessKey(ctx, r.client, project, body)
	if err != nil {
		resp.Diagnostics.AddError("Ошибка создания ключа доступа S3", explainAccessKey(err).Error())
		return
	}
	if k.SecretAccessKey == "" {
		resp.Diagnostics.AddWarning("API не вернул secret_access_key", "Ключ создан, но секрета в ответе нет")
	}
	plan.fromAPI(ctx, k, &resp.Diagnostics)
	if !plan.Enabled.IsNull() && !plan.Enabled.ValueBool() {
		// Created disabled: the key exists in state first, so a failed disable does not lose it.
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		var d AccessKey
		if err := r.client.Do(ctx, "POST", accessKeyPath(project, k.KeyID)+"/disable", nil, map[string]any{}, &d); err != nil {
			resp.Diagnostics.AddError("Ошибка выключения ключа доступа S3", explainAccessKey(err).Error())
			return
		}
		plan.fromAPI(ctx, &d, &resp.Diagnostics)
	}
	plan.ProjectID = types.StringValue(project)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *AccessKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state AccessKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	project := state.ProjectID.ValueString()
	var k AccessKey
	if err := r.client.Do(ctx, "GET", accessKeyPath(project, state.ID.ValueString()), nil, nil, &k); err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Ошибка чтения ключа доступа S3", explainAccessKey(err).Error())
		return
	}
	if k.Status == "revoked" {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fromAPI(ctx, &k, &resp.Diagnostics)
	state.ProjectID = types.StringValue(project)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *AccessKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state AccessKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{}
	if !plan.Name.Equal(state.Name) {
		body["name"] = plan.Name.ValueString()
	}
	if !plan.Description.Equal(state.Description) {
		body["description"] = plan.Description.ValueString()
	}
	if !plan.Access.Equal(state.Access) {
		body["access"] = plan.Access.ValueString()
	}
	if !plan.Scope.Equal(state.Scope) {
		s, _ := plan.scope(ctx, &resp.Diagnostics)
		body["scope"] = s.api(ctx, &resp.Diagnostics)
	}
	if pe, se := common.KnownString(plan.ExpiresAt), common.KnownString(state.ExpiresAt); pe != se && !sameInstant(pe, se) {
		if pe == "" {
			body["expires_at"] = nil
		} else {
			body["expires_at"] = pe
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	project := state.ProjectID.ValueString()
	id := state.ID.ValueString()
	var k AccessKey
	if len(body) > 0 {
		if err := r.client.Do(ctx, "PATCH", accessKeyPath(project, id), nil, body, &k); err != nil {
			resp.Diagnostics.AddError("Ошибка изменения ключа доступа S3", explainAccessKey(err).Error())
			return
		}
	}
	if want := plan.Enabled.ValueBool(); want != state.Enabled.ValueBool() {
		action := "/disable"
		if want {
			action = "/enable"
		}
		if err := r.client.Do(ctx, "POST", accessKeyPath(project, id)+action, nil, map[string]any{}, &k); err != nil {
			resp.Diagnostics.AddError("Ошибка смены состояния ключа доступа S3", explainAccessKey(err).Error())
			return
		}
	}
	if k.KeyID == "" {
		if err := r.client.Do(ctx, "GET", accessKeyPath(project, id), nil, nil, &k); err != nil {
			resp.Diagnostics.AddError("Ошибка чтения ключа доступа S3", explainAccessKey(err).Error())
			return
		}
	}
	plan.SecretAccessKey = state.SecretAccessKey
	plan.EndpointURL = state.EndpointURL
	plan.fromAPI(ctx, &k, &resp.Diagnostics)
	plan.ProjectID = types.StringValue(project)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete revokes the key at once (idempotent: a missing key is fine).
func (r *AccessKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state AccessKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, "DELETE", accessKeyPath(state.ProjectID.ValueString(), state.ID.ValueString()), nil, nil, nil)
	if err == nil || client.IsNotFound(err) {
		return
	}
	resp.Diagnostics.AddError("Ошибка отзыва ключа доступа S3", explainAccessKey(err).Error())
}

// ImportState: terraform import h3_s3_access_key.ci <project_id>/<key_id> (without the secret).
func (r *AccessKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	project, id, err := common.ImportProjectScoped(req.ID, "<key_id>")
	if err != nil {
		resp.Diagnostics.AddError("Неверный ID для импорта", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), project)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

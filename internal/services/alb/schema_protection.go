package alb

import (
	"h3terraform/internal/common"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// conditionDoc describes condition_json (custom rules and rate-limit scope).
const conditionDoc = "Условие на JSON (удобно через `jsonencode()`): ровно одно из `and` (список), `or` (список), " +
	"`not` (объект) или лист `{field, name?, op?, values | list, ignoreCase?}`. Поля `field`: `ip`, `country`, `asn`, " +
	"`method`, `host`, `path`, `query`, `queryParam`, `header`, `cookie`, `body`, `ja4`, `label`; `name` — имя заголовка, " +
	"cookie или параметра. Операции `op`: `in` (по умолчанию для ip, country, asn, method, ja4, label), `exact`, `prefix` " +
	"(по умолчанию для path), `suffix`, `contains`, `regex`, `present` (header, cookie, queryParam; body — только contains " +
	"и regex). `list` ссылается на блок `list` того же типа. До 4 уровней, 20 листьев, 10 regex, 100 значений в листе " +
	"(ip — 1000). Порядок ключей, пробелы и написание, которое платформа нормализует (регистр стран и методов, `AS` у " +
	"номеров AS, адрес без маски), не дают изменений в плане. Страна и AS: " + GeoAttribution + "."

// withProtectionBlocks adds the protection blocks to the given blocks.
func withProtectionBlocks(blocks map[string]schema.Block) map[string]schema.Block {
	for k, v := range protectionBlocks() {
		blocks[k] = v
	}
	return blocks
}

// protectionBlocks are the protection blocks shared by h3_alb and h3_waf_profile.
func protectionBlocks() map[string]schema.Block {
	cond := func(desc string, required bool) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: desc, CustomType: common.JSONType{}, Required: required, Optional: !required,
			PlanModifiers: []planmodifier.String{conditionSuppress{}}}
	}
	return map[string]schema.Block{
		"waf": schema.ListNestedBlock{
			MarkdownDescription: "WAF profile (PREVIEW, at most one block; size `S` or larger). Removing the block turns the WAF off.",
			NestedObject: schema.NestedBlockObject{
				Attributes: map[string]schema.Attribute{
					"mode": schema.StringAttribute{MarkdownDescription: "`detection` (default: log only), `blocking` (403) or `off`.",
						Optional: true, Computed: true, Default: stringdefault.StaticString("detection"),
						Validators: []validator.String{oneOf("detection", "blocking", "off")}},
					"paranoia":          optInt("OWASP CRS paranoia level: 1 (default) or 2 (more detections, more false positives).", 1),
					"inbound_threshold": optInt("CRS inbound anomaly score threshold, 3-100 (default 5 = one critical rule).", 5),
					"fail_close": schema.BoolAttribute{MarkdownDescription: "Answer 503 when the WAF engine does not answer " +
						"(default `false`: the request passes unchecked).", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
					"ruleset_version": optStrDef("Версия набора управляемых правил (OWASP CRS): `default` (по умолчанию — версия, "+
						"которую ведёт платформа, обновляется сама) или закреплённая версия из каталога `h3_waf_catalog`, например `4.25`.", rulesetDefault),
				},
				Blocks: map[string]schema.Block{
					"exclusion": schema.ListNestedBlock{
						MarkdownDescription: "Switch OWASP CRS rules off, for the whole load balancer or under a path prefix.",
						NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
							"rule_ids": schema.ListAttribute{MarkdownDescription: "CRS rule IDs, 900000-999999.",
								ElementType: types.Int64Type, Required: true},
							"path_prefix": schema.StringAttribute{MarkdownDescription: "Only under this path prefix (default: everywhere).", Optional: true},
						}},
					},
					"managed_group": schema.ListNestedBlock{
						MarkdownDescription: "Действие для группы управляемых правил (W1): группы перечислены в `h3_waf_catalog` " +
							"(например `sqli`, `xss`, `rce`). Группа без блока работает по `mode`.",
						NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
							"group": schema.StringAttribute{MarkdownDescription: "ID группы из каталога.", Required: true},
							"action": schema.StringAttribute{MarkdownDescription: "`block` (блокировать), `count` (только журнал) или `off` (выключить группу).",
								Required: true, Validators: []validator.String{oneOf("block", "count", "off")}},
						}},
					},
				},
			},
		},
		"access_rule": schema.ListNestedBlock{
			MarkdownDescription: "Allow/deny rules (up to 50), checked in order before rate limits and the WAF; the first matching " +
				"rule wins. All given conditions must match. `allow` skips rate limits and the WAF, `deny` answers 403.",
			NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
				"name":   schema.StringAttribute{MarkdownDescription: "Rule name (DNS label, unique).", Required: true},
				"action": schema.StringAttribute{MarkdownDescription: "`allow` or `deny`.", Required: true, Validators: []validator.String{oneOf("allow", "deny")}},
				"source_cidrs": schema.ListAttribute{MarkdownDescription: "Client addresses or CIDRs.",
					ElementType: types.StringType, Optional: true},
				"countries": schema.ListAttribute{MarkdownDescription: "Client countries, ISO 3166-1 alpha-2 in upper case (needs GeoIP on the platform). " +
					GeoAttribution + ".", ElementType: types.StringType, Optional: true},
				"path_prefix": schema.StringAttribute{MarkdownDescription: "Request path prefix.", Optional: true},
			}},
		},
		"custom_rule": schema.ListNestedBlock{
			MarkdownDescription: "Свои правила (W1, до 100) после `access_rule`, по порядку: срабатывает первое подходящее. " +
				"`allow` пропускает запрос мимо лимитов и WAF, `block` отвечает `response` (по умолчанию 403), `count` только " +
				"пишет событие и ставит метки `labels`, и проверка идёт дальше. Имена уникальны вместе с `access_rule`.",
			NestedObject: schema.NestedBlockObject{
				Attributes: map[string]schema.Attribute{
					"name": schema.StringAttribute{MarkdownDescription: "Имя правила (DNS-метка).", Required: true},
					"action": schema.StringAttribute{MarkdownDescription: "`allow`, `block` или `count`.", Required: true,
						Validators: []validator.String{oneOf("allow", "block", "count")}},
					"condition_json": cond(conditionDoc, true),
					"labels": schema.ListAttribute{MarkdownDescription: "Метки запроса (до 5), их видят следующие правила " +
						"(`field = \"label\"`) и ключ `labels` у `rate_limit`.", ElementType: types.StringType, Optional: true},
				},
				Blocks: map[string]schema.Block{
					"response": schema.ListNestedBlock{
						MarkdownDescription: "Ответ на заблокированный запрос (только `block`, не больше одного блока).",
						NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
							"status": optInt("Код ответа: 400–499 или 503 (по умолчанию 403).", defaultBlockStatus),
							"content_type": schema.StringAttribute{MarkdownDescription: "`text/plain; charset=utf-8` (по умолчанию), " +
								"`text/html; charset=utf-8` или `application/json`.", Optional: true, Computed: true,
								Default:    stringdefault.StaticString(defaultContentType),
								Validators: []validator.String{oneOf(defaultContentType, "text/html; charset=utf-8", "application/json")}},
							"body": schema.StringAttribute{MarkdownDescription: "Тело ответа, до 4 КиБ UTF-8.", Optional: true},
						}},
					},
					"add_header": schema.ListNestedBlock{
						MarkdownDescription: "Заголовки, которые добавляются к запросу на бэкенд (до 5; только `allow` и `count`).",
						NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
							"name":  schema.StringAttribute{MarkdownDescription: "Имя заголовка.", Required: true},
							"value": schema.StringAttribute{MarkdownDescription: "Значение: печатный ASCII без кавычек и `\\`, до 256 байт.", Required: true},
						}},
					},
				},
			},
		},
		"list": schema.ListNestedBlock{
			MarkdownDescription: "Именованные списки (W1, до 20) для условий: `{\"field\": \"ip\", \"list\": \"office\"}`.",
			NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
				"name": schema.StringAttribute{MarkdownDescription: "Имя списка (DNS-метка, уникально).", Required: true},
				"type": schema.StringAttribute{MarkdownDescription: "`ip` (адреса и CIDR), `country` (ISO 3166-1 alpha-2) или `asn` " +
					"(номер AS, можно с `AS`). Страна и AS: " + GeoAttribution + ".", Required: true,
					Validators: []validator.String{oneOf("ip", "country", "asn")}},
				"values": schema.ListAttribute{MarkdownDescription: "Значения, от 1 до 10 000.", ElementType: types.StringType, Required: true},
			}},
		},
		"rate_limit": schema.ListNestedBlock{
			MarkdownDescription: "Rate limits (up to 8): above `requests` per `period_seconds` the load balancer answers `status` " +
				"(429 with `Retry-After` by default). С W1 счётчик общий на все поды ALB, ключ задают блоки `key`, а " +
				"`condition_json` ограничивает, какие запросы считаются.",
			NestedObject: schema.NestedBlockObject{
				Attributes: map[string]schema.Attribute{
					"name":           schema.StringAttribute{MarkdownDescription: "Limit name (DNS label, unique).", Required: true},
					"requests":       schema.Int64Attribute{MarkdownDescription: "Requests per period, 1-1000000.", Required: true},
					"period_seconds": schema.Int64Attribute{MarkdownDescription: "Period, 1-3600 seconds.", Required: true},
					"by": schema.StringAttribute{MarkdownDescription: "`ip` (default: per client address) or `ip_path` (per address and host+path). " +
						"Блоки `key` его заменяют.", Optional: true, Computed: true, Default: stringdefault.StaticString("ip"),
						Validators: []validator.String{oneOf("ip", "ip_path")}},
					"path_prefix":    schema.StringAttribute{MarkdownDescription: "Only requests under this path prefix.", Optional: true},
					"condition_json": cond("Считать только запросы, подходящие под условие (W1). "+conditionDoc, false),
					"action":         optStrDef("Действие сверх лимита (W1): `block` (по умолчанию) или `count` (только журнал).", actionBlock),
					"status":         optInt("Код ответа заблокированного запроса (W1): 429 (по умолчанию) или 403.", defaultRateStatus),
					"ban_seconds": schema.Int64Attribute{MarkdownDescription: "После превышения блокировать ключ на столько секунд, " +
						"0–86400 (W1; по умолчанию 0 — только пока превышен лимит).", Optional: true, Computed: true, Default: int64default.StaticInt64(0)},
				},
				Blocks: map[string]schema.Block{
					"key": schema.ListNestedBlock{
						MarkdownDescription: "Ключи счётчика (W1, до 5, вместе — составной ключ). Без них ключ задаёт `by`.",
						NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
							"type": schema.StringAttribute{MarkdownDescription: "`ip`, `host`, `path`, `method`, `header`, `cookie`, " +
								"`queryParam`, `ja4` или `labels`.", Required: true,
								Validators: []validator.String{oneOf("ip", "host", "path", "method", "header", "cookie", "queryParam", "ja4", "labels")}},
							"name": schema.StringAttribute{MarkdownDescription: "Имя заголовка, cookie или параметра (только для них).", Optional: true},
						}},
					},
				},
			},
		},
	}
}

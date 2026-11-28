package schema

import (
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/internal/domain"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Group holds the schema definition for the Group entity.
type Group struct {
	ent.Schema
}

func (Group) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "groups"},
	}
}

func (Group) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixins.TimeMixin{},
		mixins.SoftDeleteMixin{},
	}
}

func (Group) Fields() []ent.Field {
	return []ent.Field{
		// 唯一约束通过部分索引实现（WHERE deleted_at IS NULL），支持软删除后重用
		// 见迁移文件 016_soft_delete_partial_unique_indexes.sql
		field.String("name").
			MaxLen(100).
			NotEmpty(),
		field.String("description").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "text"}),
		field.Float("rate_multiplier").
			SchemaType(map[string]string{dialect.Postgres: "decimal(10,4)"}).
			Default(1.0),
		field.Bool("is_exclusive").
			Default(false),
		field.Bool("hosted_usage_enabled").Default(false),
		// market_tier: admin-designated sharing tier (migration 134 CHECK:
		// standard, not hosted, rate > 0, anthropic).
		field.Bool("market_tier").Default(false),
		// market_plan: the plan (套餐) slug of a market tier (migration 138
		// format CHECK); accounts sell only in tiers of their own plan.
		field.String("market_plan").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "text"}),
		// market_pricing: "fixed" (the tier's rate) or "ask" (free pricing:
		// sellers set an ask inside [market_ask_min, market_ask_max] on the
		// grid market_ask_min + k*market_ask_step). Set on create only
		// (migration 139 trigger); the three range columns are NULL on fixed
		// groups (CHECK). Decimal strings in Go, NUMERIC(10,4) in the database.
		field.String("market_pricing").
			Default("fixed").
			SchemaType(map[string]string{dialect.Postgres: "text"}),
		field.String("market_ask_min").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "numeric(10,4)"}),
		field.String("market_ask_max").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "numeric(10,4)"}),
		field.String("market_ask_step").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "numeric(10,4)"}),
		field.Bool("show_account_quota").
			Default(false).
			Comment("允许专属分组用户查看账号额度快照"),
		field.Int64("required_level_id").
			Optional().
			Nillable().
			Comment("使用该分组所需的最低用户等级；为空时保留原公开/专属规则"),
		field.String("status").
			MaxLen(20).
			Default(domain.StatusActive),

		// Subscription-related fields (added by migration 003)
		field.String("platform").
			MaxLen(50).
			Default(domain.PlatformAnthropic),
		field.String("subscription_type").
			MaxLen(20).
			Default(domain.SubscriptionTypeStandard),
		field.Float("five_hour_limit_usd").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Float("daily_limit_usd").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Float("weekly_limit_usd").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Float("monthly_limit_usd").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Int("default_validity_days").
			Default(30),
		// subscription_revenue_rate: 统计用的订阅实收倍率（每消耗 $1 订阅额度折合多少元）。
		// 计费/限额不读取；NULL 表示未配置。见 migrations/123_group_subscription_revenue_rate.sql。
		field.Float("subscription_revenue_rate").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(10,4)"}),

		// 图片生成计费配置（antigravity 和 gemini 平台使用）
		field.Float("image_price_1k").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Float("image_price_2k").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Float("image_price_4k").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),

		// Sora 按次计费配置（阶段 1）
		field.Float("sora_image_price_360").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Float("sora_image_price_540").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Float("sora_video_price_per_request").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Float("sora_video_price_per_request_hd").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),

		// Sora 存储配额
		field.Int64("sora_storage_quota_bytes").
			Default(0),

		// Claude Code 客户端限制 (added by migration 029)
		field.Bool("claude_code_only").
			Default(false).
			Comment("是否仅允许 Claude Code 客户端"),
		field.Bool("allow_claude_context_1m_beta").
			Default(false).
			Comment("是否保留 context-1m-2025-08-07 beta（仅 anthropic 平台使用）"),
		field.Bool("claude_oauth_request_gate_disabled").
			Default(false).
			Comment("是否关闭 Claude OAuth 请求形状保护（默认开启保护）"),
		field.Int64("fallback_group_id").
			Optional().
			Nillable().
			Comment("非 Claude Code 请求降级使用的分组 ID"),
		field.Int64("fallback_group_id_on_invalid_request").
			Optional().
			Nillable().
			Comment("无效请求兜底使用的分组 ID"),

		// 模型路由配置 (added by migration 040)
		field.JSON("model_routing", map[string][]int64{}).
			Optional().
			SchemaType(map[string]string{dialect.Postgres: "jsonb"}).
			Comment("模型路由配置：模型模式 -> 优先账号ID列表"),
		// 分组模型拒绝列表：匹配到任意模式的入站模型将被拒绝。
		field.JSON("blocked_model_patterns", []string{}).
			Default([]string{}).
			SchemaType(map[string]string{dialect.Postgres: "jsonb"}).
			Comment("分组禁止使用的模型模式，支持 * 通配符"),
		field.JSON("model_rate_multipliers", map[string]float64{}).
			Default(map[string]float64{}).
			SchemaType(map[string]string{dialect.Postgres: "jsonb"}).
			Comment("按实际计费模型设置的用户价格倍率"),

		// 模型路由开关 (added by migration 041)
		field.Bool("model_routing_enabled").
			Default(false).
			Comment("是否启用模型路由配置"),

		// MCP XML 协议注入开关 (added by migration 042)
		field.Bool("mcp_xml_inject").
			Default(true).
			Comment("是否注入 MCP XML 调用协议提示词（仅 antigravity 平台）"),

		// 支持的模型系列 (added by migration 046)
		field.JSON("supported_model_scopes", []string{}).
			Default([]string{"claude", "gemini_text", "gemini_image"}).
			SchemaType(map[string]string{dialect.Postgres: "jsonb"}).
			Comment("支持的模型系列：claude, gemini_text, gemini_image"),

		// 分组排序 (added by migration 052)
		field.Int("sort_order").
			Default(0).
			Comment("分组显示排序，数值越小越靠前"),

		// 异步用户输入审核配置 (added by migration 085)
		field.Bool("input_moderation_enabled").
			Default(false).
			Comment("是否异步审核最新真实用户输入"),
		field.Bool("input_moderation_auto_disable_user").
			Default(false).
			Comment("命中分组审核策略后是否自动禁用站内用户"),
		field.JSON("input_moderation_categories", []string{}).
			Default([]string{"Jailbreak", "PII", "Non-violent Illegal Acts", "Unethical Acts"}).
			SchemaType(map[string]string{dialect.Postgres: "jsonb"}).
			Comment("可触发自动禁用的 Unsafe 分类；空数组表示任意 Unsafe 分类"),
		field.String("input_moderation_action_mode").
			MaxLen(32).
			Default("warn_then_cooldown"),
		field.Int("input_moderation_cooldown_minutes").
			Default(30),
		field.Int("input_moderation_disable_after_hits").
			Default(3),
		field.Int("input_moderation_strike_window_hours").
			Default(24),
		field.Int("input_moderation_min_confidence").Default(90),
		field.JSON("input_moderation_policy", &domain.InputModerationPolicy{}).Optional(),
		field.Int("input_moderation_dedupe_minutes").
			Default(5),
		field.String("codex_client_policy").MaxLen(32).Default("off"),
		// Rejects Codex Responses requests carrying a China-region
		// <timezone> environment tag (HTTP 400 / WS 1008). Off by default.
		field.Bool("codex_cn_timezone_guard").Default(false),
		// What the guard does with a matching request: "reject" (HTTP 400 /
		// WS error frame) or "rewrite" (timezone/date replaced upstream).
		field.String("codex_timezone_action").MaxLen(16).Default("reject"),
		// SAIAI client proof (docs/CLIENT_PROOF_V1.md): "off" stores NULL in
		// usage_logs.client_attestation, "observe" records the proof status
		// without rejecting. "enforce" is reserved and not selectable in v1.
		field.String("client_attestation_policy").MaxLen(16).Default("off"),
		field.String("claude_device_limit_mode").MaxLen(16).Default("off"),
		field.Int("claude_device_base_limit").Default(1),
		// Claude entrypoint allowlist for POST /v1/messages
		// (docs/CLAUDE_ENTRYPOINT_POLICY.md, migration 117): "off" skips the
		// check, "observe" records without rejecting, "enforce" rejects with 400.
		field.String("claude_entrypoint_policy").MaxLen(16).Default("off"),
		field.JSON("claude_entrypoint_allowlist", []string{}).
			Default([]string{"cli", "claude-vscode", "sdk-cli"}).
			SchemaType(map[string]string{dialect.Postgres: "jsonb"}),
	}
}

func (Group) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("api_keys", APIKey.Type),
		edge.To("redeem_codes", RedeemCode.Type),
		edge.To("subscriptions", UserSubscription.Type),
		edge.To("usage_logs", UsageLog.Type),
		edge.From("accounts", Account.Type).
			Ref("groups").
			Through("account_groups", AccountGroup.Type),
		edge.From("allowed_users", User.Type).
			Ref("allowed_groups").
			Through("user_allowed_groups", UserAllowedGroup.Type),
		edge.From("required_level", AccessLevel.Type).
			Ref("required_groups").
			Field("required_level_id").
			Unique(),
		// 注意：fallback_group_id 直接作为字段使用，不定义 edge
		// 这样允许多个分组指向同一个降级分组（M2O 关系）
	}
}

func (Group) Indexes() []ent.Index {
	return []ent.Index{
		// name 字段已在 Fields() 中声明 Unique()，无需重复索引
		index.Fields("status"),
		index.Fields("platform"),
		index.Fields("subscription_type"),
		index.Fields("is_exclusive"),
		index.Fields("deleted_at"),
		index.Fields("sort_order"),
		index.Fields("required_level_id"),
	}
}

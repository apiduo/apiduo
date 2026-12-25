/* APIDUO:legacy-unmarked:BEGIN */
// ----------------------------------------------------------------------------
// Pricing Types
// ----------------------------------------------------------------------------

export type PricingVendor = {
  id: number
  name: string
  icon?: string
  description?: string
}

export type BillingUsageUnit = 'second' | 'count' | 'token' | 'credit'

export type BillingUsageFieldSchema = {
  type?: 'number' | 'boolean'
  unit?: BillingUsageUnit
  unitLabel?: string | Record<string, string>
  enum?: string[]
  enumLabels?: Record<string, string | Record<string, string>>
  description?: string | Record<string, string>
}

export type BillingUsageSchema = Record<string, BillingUsageFieldSchema>

export type BillingUsageExample = {
  label: string
  facts: Record<string, string | number>
}

export type BillingPluginVariant = {
  plugin_key: string
  plugin_name: string
  icon?: string
  billing_expr: string
  billing_mode?: 'ratio' | 'tiered_expr'
  billing_usage_schema: BillingUsageSchema
  billing_usage_examples?: BillingUsageExample[]
}

// APIDUO:model-lifecycle:BEGIN
export type ModelLifecycleView = {
  state: 'pending' | 'new' | 'sale' | 'warn' | 'urgent' | 'auto' | 'retired'
  source?: 'manual' | 'auto'
  days_left: number | null
  effective_sunset_at?: number
  recommend_retire?: boolean
}

export type ModelPromo = {
  source: 'campaign' | 'new_model'
  kind: 'discount' | 'free'
  factor: number
  campaign_id?: number
  name?: string
  theme?: string
  label?: string
  groups?: string[] | null
  ends_at: number
  per_user_day_quota?: number
}

export type ModelPriceView = {
  base_input: number
  base_output: number
  effective_input: number
  effective_output: number
}
// APIDUO:model-lifecycle:END

export type PricingModel = {
  billing_plugin_variants?: BillingPluginVariant[]
  // Requests outside the plugin variants still pay the model-level price.
  ordinary_pricing?: boolean
  // APIDUO:plaza:BEGIN
  operation_contracts?: import('@/lib/operation-contracts').OperationContractSummary[]
  price_missing?: boolean
  owner_by?: string
  id?: number
  // APIDUO:plaza:END
  model_name: string
  description?: string
  icon?: string
  vendor_id?: number
  vendor_name?: string
  vendor_icon?: string
  vendor_description?: string
  quota_type: number
  model_ratio: number
  completion_ratio: number
  model_price?: number
  cache_ratio?: number | null
  create_cache_ratio?: number | null
  image_ratio?: number | null
  audio_ratio?: number | null
  audio_completion_ratio?: number | null
  enable_groups: string[]
  tags?: string
  supported_endpoint_types?: string[]
  key?: string
  group_ratio?: Record<string, number>
  // APIDUO:discount:BEGIN
  /** 该用户在该组下每个模型的折后倍率，值为最终倍率（覆盖，不相乘） */
  user_discount_ratios?: Record<string, Record<string, number>>
  // APIDUO:discount:END
  /** Billing mode (e.g. "tiered_expr") used to flag dynamic pricing */
  billing_mode?: string
  /** Raw expression describing dynamic / tiered billing */
  billing_expr?: string
  /** Task-plugin usage facts and their billing units. */
  billing_usage_schema?: BillingUsageSchema
  /** Display-only labeled usage vectors for pricing examples. */
  billing_usage_examples?: BillingUsageExample[]
  /** Pricing version returned by backend, useful for cache busting */
  pricing_version?: string
  /**
   * Optional model metadata fields reserved for backend-provided catalog data.
   * Keep them data-driven; do not synthesize display values on the client.
   */
  context_length?: number
  max_output_tokens?: number
  knowledge_cutoff?: string
  release_date?: string
  parameter_count?: string
  input_modalities?: Modality[]
  output_modalities?: Modality[]
  capabilities?: ModelCapability[]
  // APIDUO:plaza:BEGIN
  catalogToday?: string
  serverNow?: number
  lifecycle?: ModelLifecycleView
  promo?: ModelPromo
  price?: ModelPriceView
  /** Models that fold into this one; filled by the client, not the API. */
  aliases?: string[]
  /** "model" (default) | "tool" | "file"; the catalog row decides. */
  kind?: ModelKind
  /** Tokens served in the aggregation window; absent when usage is unknown. */
  usage_tokens?: number
  /** 0..1 share of the catalog's traffic in that window. */
  usage_share?: number
  /** "open" (downloadable weights) or "closed"; absent means unclassified. */
  license?: ModelLicense
  /** Last day the model can be called (YYYY-MM-DD); drives the retirement badge. */
  sunset_date?: string
  sort_order?: number
  listed_at?: number
  alias_of?: string
  // APIDUO:plaza:END
}

/** Whether the weights are downloadable. Absent means nobody classified it. */
export type ModelLicense = 'open' | 'closed'

/** What a catalog row sells. Absent means model. */
export type ModelKind = 'model' | 'tool' | 'file'

/** One row of GET /api/models-usage — traffic over the aggregation window. */
export type ModelUsageEntry = {
  model_name: string
  tokens: number
  calls: number
}

export type ModelUsageResponse = {
  success: boolean
  data: {
    days: number
    total_tokens: number
    models: ModelUsageEntry[]
  }
}

/** Input/output modalities supported by a model. */
export type Modality = 'text' | 'image' | 'audio' | 'video' | 'file'

/** Functional capabilities a model exposes. */
export type ModelCapability =
  | 'function_calling'
  | 'streaming'
  | 'vision'
  | 'json_mode'
  | 'structured_output'
  | 'reasoning'
  | 'system_prompt'
  | 'web_search'
  | 'code_interpreter'
  | 'caching'
  | 'embeddings'

// APIDUO:plaza:BEGIN
/**
 * One row of GET /api/models — the catalog projection of a sellable model.
 *
 * Field names match PricingModel on purpose so the client can merge the two
 * responses on model_name without a translation layer. The catalog is the
 * authority for the descriptive fields; pricing stays the authority for money.
 */
export type ModelCatalogEntry = {
  lifecycle?: ModelLifecycleView
  promo?: ModelPromo
  price?: ModelPriceView
  model_name: string
  description?: string
  icon?: string
  tags?: string
  vendor_id?: number
  vendor_name?: string
  status: number
  enable_groups: string[]
  supported_endpoint_types: string[]
  context_length?: number
  max_output_tokens?: number
  input_modalities?: Modality[]
  output_modalities?: Modality[]
  capabilities?: ModelCapability[]
  release_date?: string
  sunset_date?: string
  sort_order?: number
  listed_at?: number
  /** "model" (default) | "tool" (fixed API sold by name) | "file" (upload purpose). */
  kind?: ModelKind
  license?: ModelLicense
  // APIDUO:plaza:BEGIN
  /** Non-empty means this row folds into the named model. */
  alias_of?: string
  // APIDUO:plaza:END
}

/**
 * One clause of an operator-defined plaza scene. Mirrors PlazaSceneCondition in
 * setting/console_setting/plaza_scenes.go — the backend validates the same
 * table on write, so a value that arrives here has already been checked.
 */
export type PlazaSceneCondition = {
  field:
    | 'kind'
    | 'license'
    | 'capabilities'
    | 'input_modalities'
    | 'output_modalities'
    | 'tags'
    | 'context_length'
    | 'release_days'
  op: 'eq' | 'has' | 'gte' | 'lte'
  value: string | number
}

/** An operator-defined scene (`console_setting.plaza_scenes`). */
export type PlazaSceneConfig = {
  id: string
  label: string
  /** Absent means enabled; false hides a built-in scene without deleting it. */
  enabled?: boolean
  conditions: PlazaSceneCondition[]
  /** Icon name from SCENE_ICONS; unknown values fall back to the default. */
  icon?: string
  order?: number
}

export type ModelCatalogResponse = {
  now?: number
  today?: string
  success: boolean
  message?: string
  data: ModelCatalogEntry[]
  /** Operator-defined scenes; absent when nothing is configured. */
  scenes?: PlazaSceneConfig[]
  /** Explicit display order of scene ids (built-ins included). */
  scene_order?: string[]
  /** Optional hero background images from console_setting.plaza_banner_*. */
  plaza_banner?: {
    light?: string
    dark?: string
  }
  /** True hides offer tickets and struck-through base prices on the plaza. */
  plaza_hide_offer_display?: boolean
}

export type EndpointMap = Record<string, { path?: string; method?: string }>
export type UsableGroups = Record<
  string,
  string | { desc: string; ratio: number }
>
// APIDUO:plaza:END

/** Model names in each server-ordered sort; unlisted models follow by name. */
export type ModelOrder = Record<'recommended' | 'requests' | 'tokens', string[]>

export type PricingData = {
  // APIDUO:plaza:BEGIN
  pricing_version?: string
  now?: number
  /** Hide offer tickets and struck-through base prices; echoed here so a failed catalog fetch can't show them again. */
  plaza_hide_offer_display?: boolean
  // APIDUO:plaza:END
  success: boolean
  message?: string
  data: PricingModel[]
  vendors: PricingVendor[]
  group_ratio: Record<string, number>
  // APIDUO:discount:BEGIN
  /** 个人折扣展开表，组 → 模型 → 最终倍率 */
  user_discount_ratios?: Record<string, Record<string, number>> | null
  // APIDUO:discount:END
  // APIDUO:plaza:BEGIN
  usable_group?: UsableGroups
  supported_endpoint?: EndpointMap
  auto_groups?: string[]
  // APIDUO:plaza:END
  model_order?: ModelOrder
}

export type TokenUnit = 'M' | 'K'
export type PriceType =
  | 'input'
  | 'output'
  | 'cache'
  | 'create_cache'
  | 'image'
  | 'audio_input'
  | 'audio_output'
export type QuotaType = 0 | 1 // 0: token-based, 1: per-request
/* APIDUO:legacy-unmarked:END */

export const limitFields = [
  'first_event_timeout',
  'first_text_timeout',
  'stream_idle_timeout',
  'max_account_switches',
  'max_regenerations',
] as const

export type LimitField = (typeof limitFields)[number]
export type ModelLimits = Record<string, Partial<Record<LimitField, number>>>
export type LimitRow = { model: string } & Record<LimitField, string>

// 表单用独立行保留未填完和重名的模型，校验通过才合并成按 ID 索引的配置。
export function limitRow(model = '', limits: ModelLimits[string] = {}): LimitRow {
  return {
    model,
    first_event_timeout: String(limits.first_event_timeout ?? ''),
    first_text_timeout: String(limits.first_text_timeout ?? ''),
    stream_idle_timeout: String(limits.stream_idle_timeout ?? ''),
    max_account_switches: String(limits.max_account_switches ?? ''),
    max_regenerations: String(limits.max_regenerations ?? ''),
  }
}

// 超时秒数要能换算为 Go 的 int64 纳秒。次数必须能无损地往返于 JSON 和 JS。
export function invalidLimit(field: LimitField, value: string) {
  if (value === '') return false
  const max = field.endsWith('_timeout') ? 9_223_372_036 : Number.MAX_SAFE_INTEGER
  return !/^\d+$/.test(value) || Number(value) > max
}

export function generationDraft(original: ModelLimits = {}, edited: LimitRow[] | null) {
  const rows = edited ?? Object.entries(original).map(([id, limits]) => limitRow(id, limits))
  const seen = new Set<string>()
  const issues = rows.map((row) => {
    if (!row.model || /[\s/]/.test(row.model) || row.model !== row.model.toLowerCase())
      return 'model'
    if (seen.has(row.model)) return 'duplicate'
    seen.add(row.model)
    return limitFields.some((key) => invalidLimit(key, row[key])) ? 'number' : undefined
  })
  const invalid = issues.some(Boolean)
  const limits: ModelLimits = Object.fromEntries(
    rows.map((row) => {
      const values: ModelLimits[string] = {}
      for (const field of limitFields) {
        if (row[field] !== '') values[field] = Number(row[field])
      }
      return [row.model, values]
    }),
  )
  const dirty =
    edited !== null &&
    (invalid ||
      Object.keys(original).length !== rows.length ||
      rows.some(
        ({ model }) =>
          !Object.hasOwn(original, model) ||
          limitFields.some((key) => original[model]?.[key] !== limits[model]?.[key]),
      ))
  return { rows, issues, limits, dirty, invalid }
}

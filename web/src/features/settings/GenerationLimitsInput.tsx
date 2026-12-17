import { Plus, Trash2 } from 'lucide-react'
import { useEffect, useRef } from 'react'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  type generationDraft,
  invalidLimit,
  type LimitField,
  limitFields,
  type LimitRow,
  limitRow,
} from '@/features/settings/generationLimits'
import { settingsMessages } from '@/features/settings/messages'
import type { ServiceConfig } from '@/features/settings/types'
import { useMessages } from '@/lib/i18n'

// 模型目录只作建议，离线时仍能维护已有模型或填写尚未加载的模型 ID。
export function GenerationLimitsInput({
  draft,
  catalog,
  config,
  onChange,
  saving,
}: {
  draft: ReturnType<typeof generationDraft>
  catalog: string[]
  config: ServiceConfig
  onChange: (rows: LimitRow[]) => void
  saving: boolean
}) {
  const m = useMessages(settingsMessages)
  const { rows, issues } = draft
  const focusNext = useRef(false)
  const last = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (focusNext.current) {
      last.current?.focus()
      focusNext.current = false
    }
  }, [rows.length])
  const labels: Record<LimitField, string> = {
    first_event_timeout: m.limitFirstEvent,
    first_text_timeout: m.limitFirstText,
    stream_idle_timeout: m.limitIdle,
    max_account_switches: m.maxAccountSwitches,
    max_regenerations: m.limitRegenerations,
  }
  const switches = config.max_account_switches ?? ''
  const placeholders: Record<LimitField, string> = {
    first_event_timeout:
      config.first_event_timeout && config.first_event_timeout !== 'off'
        ? config.first_event_timeout
        : m.hedgeOff,
    first_text_timeout: m.hedgeOff,
    stream_idle_timeout: m.hedgeOff,
    max_account_switches: switches === '' ? m.quotaSwitchesOff : switches,
    max_regenerations: '3',
  }
  const errors = {
    model: m.limitInvalidModel,
    duplicate: m.limitDuplicate,
    number: m.limitInvalidNumber,
  }
  const update = (index: number, key: keyof LimitRow, value: string) => {
    onChange(rows.map((row, at) => (at === index ? { ...row, [key]: value } : row)))
  }
  return (
    <fieldset className="flex w-full min-w-0 flex-col gap-3" disabled={saving}>
      <p className="text-sm text-foreground-muted">{m.modelLimitsHelp}</p>
      <datalist id="generation-models">
        {catalog.map((model) => (
          <option key={model} value={model} />
        ))}
      </datalist>
      {rows.map((row, index) => {
        const issue = issues[index]
        const errorId = 'generation-limit-error-' + String(index)
        return (
          <div
            key={index}
            className="flex min-w-0 flex-col gap-3 rounded-md border border-border p-3"
          >
            <div className="flex items-center gap-2">
              <Input
                id={index === 0 ? 'model_generation_limits' : undefined}
                ref={index === rows.length - 1 ? last : undefined}
                list="generation-models"
                autoComplete="off"
                spellCheck={false}
                className="font-mono"
                value={row.model}
                placeholder={m.chooseModel}
                aria-label={m.chooseModel}
                aria-invalid={issue === 'model' || issue === 'duplicate' || undefined}
                aria-describedby={issue ? errorId : undefined}
                onChange={(event) => {
                  update(index, 'model', event.target.value.trim())
                }}
              />
              <Button
                variant="ghost"
                size="icon"
                aria-label={m.removeRow + ' ' + row.model}
                onClick={() => {
                  onChange(rows.filter((_, at) => at !== index))
                }}
              >
                <Trash2 size={16} aria-hidden />
              </Button>
            </div>
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-6">
              {limitFields.map((field) => {
                const timeout = field.endsWith('_timeout')
                return (
                  <label
                    key={field}
                    className={
                      'flex min-w-0 flex-col justify-between gap-1 text-sm ' +
                      (timeout ? 'sm:col-span-2' : 'sm:col-span-3')
                    }
                  >
                    {labels[field]}
                    <span className="relative flex items-center">
                      <Input
                        inputMode="numeric"
                        autoComplete="off"
                        aria-label={labels[field]}
                        aria-invalid={invalidLimit(field, row[field]) || undefined}
                        aria-describedby={issue ? errorId : undefined}
                        value={row[field]}
                        placeholder={placeholders[field]}
                        className="pr-12 tabular-nums"
                        onChange={(event) => {
                          update(index, field, event.target.value)
                        }}
                      />
                      <span
                        aria-hidden
                        className="pointer-events-none absolute right-3 text-xs text-foreground-muted"
                      >
                        {timeout ? m.unitSeconds : m.unitTimes}
                      </span>
                    </span>
                  </label>
                )
              })}
            </div>
            {issue && (
              <p id={errorId} role="alert" className="text-xs text-error-text">
                {errors[issue]}
              </p>
            )}
          </div>
        )
      })}
      <Button
        id={rows.length ? undefined : 'model_generation_limits'}
        aria-label={m.addModelLimit}
        variant="ghost"
        size="sm"
        className="-ml-3 self-start"
        onClick={() => {
          focusNext.current = true
          onChange([...rows, limitRow()])
        }}
      >
        <Plus size={16} aria-hidden />
        {m.addModelLimit}
      </Button>
    </fieldset>
  )
}

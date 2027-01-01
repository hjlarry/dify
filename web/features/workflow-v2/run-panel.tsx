import type { Data } from './graph-adapter'
import type { Step, Trace } from './trace'
import type { useTrace } from './use-trace'
import { Button } from '@langgenius/dify-ui/button'
import { Field, FieldLabel } from '@langgenius/dify-ui/field'
import { Input } from '@langgenius/dify-ui/input'
import {
  Select,
  SelectContent,
  SelectIcon,
  SelectItem,
  SelectItemIndicator,
  SelectItemText,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from '@langgenius/dify-ui/select'
import { Switch } from '@langgenius/dify-ui/switch'
import { Textarea } from '@langgenius/dify-ui/textarea'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useRequestErrorMessage } from '@/service/use-request-error-message'
import { asText, items } from './graph-adapter'
import { Metrics, RunStatus } from './run-status'

const inputTypes = [
  'text-input',
  'paragraph',
  'url',
  'number',
  'select',
  'checkbox',
  'json',
  'json_object',
]

function display(value: unknown) {
  if (typeof value === 'string') return value
  return JSON.stringify(
    value,
    (key, item: unknown) =>
      /^(?:authorization|password|secret|token|api[_-]?key|access_token|credentials?)$/i.test(key)
        ? '••••••'
        : item,
    2,
  )
}

function Payload({ label, value }: { label: string; value: unknown }) {
  if (value === undefined || value === null) return null
  return (
    <div className="grid min-w-0 gap-1">
      <span className="system-xs-medium text-text-tertiary">{label}</span>
      <pre
        dir="auto"
        className="max-h-64 overflow-auto rounded-lg bg-background-section p-2 font-mono text-xs wrap-anywhere whitespace-pre-wrap text-text-secondary"
      >
        {display(value)}
      </pre>
    </div>
  )
}

function StepRow({ step, focus }: { step: Step; focus: () => void }) {
  const { t } = useTranslation(['workflow'])
  return (
    <details
      className="rounded-xl border border-divider-regular"
      onToggle={(event) => {
        if (event.currentTarget.open) focus()
      }}
    >
      <summary className="cursor-pointer p-3 system-sm-medium text-text-primary">
        <span className="wrap-anywhere">{step.title}</span>
        <span className="mt-1 flex flex-wrap justify-between gap-1">
          <RunStatus status={step.status} />
          <Metrics {...step} />
        </span>
      </summary>
      <div className="grid gap-3 px-3 pb-3">
        {step.error && (
          <p className="system-sm-regular wrap-anywhere text-text-destructive">{step.error}</p>
        )}
        <Payload label={t(($) => $['common.input'])} value={step.inputs} />
        <Payload label={t(($) => $['common.output'])} value={step.outputs} />
      </div>
    </details>
  )
}

export function TraceDetails({ trace, focus }: { trace: Trace; focus: (id: string) => void }) {
  const { t } = useTranslation(['workflow', 'runLog'])
  return (
    <div className="grid min-w-0 gap-3">
      <div role="status" className="flex flex-wrap justify-between gap-2">
        <RunStatus status={trace.status} />
        <Metrics {...trace} />
      </div>
      {trace.error && (
        <p role="alert" className="system-sm-regular wrap-anywhere text-text-destructive">
          {trace.error}
        </p>
      )}
      <Payload
        label={t(($) => $['common.output'])}
        value={trace.outputs ?? (trace.text || undefined)}
      />
      <h3 className="system-xs-semibold-uppercase text-text-tertiary">
        {t(($) => $.tracing, { ns: 'runLog' })}
      </h3>
      {trace.steps.map((step) => (
        <StepRow key={step.id} step={step} focus={() => focus(step.nodeId)} />
      ))}
    </div>
  )
}

type InputProps = {
  variable: Data
  value: string
  change: (value: string) => void
}

function RunInput({ variable, value, change }: InputProps) {
  const { t } = useTranslation(['workflow'])
  const type = asText(variable.type)
  const required = variable.required === true
  const label = asText(variable.label) || asText(variable.variable)
  const maxLength = typeof variable.max_length === 'number' ? variable.max_length : undefined
  if (type === 'checkbox') {
    return (
      <div className="flex items-center justify-between gap-2 system-sm-medium text-text-secondary">
        {label}
        <Switch
          aria-label={label}
          checked={value === 'true'}
          onCheckedChange={(checked) => change(String(checked))}
        />
      </div>
    )
  }
  if (type === 'select') {
    const choices = items(variable.options).map((v) => ({ label: asText(v), value: asText(v) }))
    return (
      <div className="grid min-w-0 gap-1">
        <Select<string>
          items={choices}
          required={required}
          value={value || null}
          onValueChange={(next) => change(next ?? '')}
        >
          <SelectLabel>{label}</SelectLabel>
          <SelectTrigger>
            <SelectValue<string> />
            <SelectIcon />
          </SelectTrigger>
          <SelectContent>
            {choices.map((choice) => (
              <SelectItem<string> key={choice.value} value={choice.value}>
                <SelectItemText>{choice.label}</SelectItemText>
                <SelectItemIndicator />
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
    )
  }
  if (!inputTypes.includes(type))
    return (
      <p className="system-sm-regular text-text-secondary">
        {label} · {t(($) => $['studioV2.unsupportedInput'])}
      </p>
    )
  return (
    <Field>
      <FieldLabel>{label}</FieldLabel>
      {type === 'paragraph' || type === 'json' || type === 'json_object' ? (
        <Textarea
          rows={4}
          required={required}
          maxLength={maxLength}
          value={value}
          onValueChange={change}
        />
      ) : (
        <Input
          type={type === 'number' || type === 'url' ? type : 'text'}
          step={type === 'number' ? 'any' : undefined}
          required={required}
          maxLength={maxLength}
          value={value}
          onChange={(e) => change(e.target.value)}
        />
      )}
    </Field>
  )
}

type Props = {
  chat: boolean
  state: ReturnType<typeof useTrace>
  variables: Data[]
  focus: (id: string) => void
}

export function RunPanel({ chat, state, variables, focus }: Props) {
  const { t } = useTranslation(['workflow', 'common'])
  const [values, setValues] = useState(
    () => new Map(variables.map((v) => [asText(v.variable), display(v.default ?? '')])),
  )
  const [query, setQuery] = useState('')
  const [invalid, setInvalid] = useState('')
  const stopError = useRequestErrorMessage(state.stopError)
  const { trace } = state
  const running = trace?.status === 'running'
  function run() {
    const inputs = new Map<string, unknown>()
    for (const variable of variables) {
      const name = asText(variable.variable)
      const type = asText(variable.type)
      const value = values.get(name)
      if (!name || !inputTypes.includes(type)) continue
      if (type === 'checkbox') inputs.set(name, value === 'true')
      else if (!value) continue
      else if (type === 'number') inputs.set(name, Number(value))
      else if (type === 'json' || type === 'json_object') {
        try {
          inputs.set(name, JSON.parse(value))
        } catch {
          setInvalid(asText(variable.label) || name)
          return
        }
      } else inputs.set(name, value)
    }
    setInvalid('')
    state.run(Object.fromEntries(inputs), query)
  }
  return (
    <div className="grid min-w-0 gap-4">
      <form
        className="grid min-w-0 gap-3"
        onSubmit={(event) => {
          event.preventDefault()
          if (!running) run()
        }}
      >
        {variables.map((v) => {
          const name = asText(v.variable)
          return (
            <RunInput
              key={name}
              variable={v}
              value={values.get(name) ?? ''}
              change={(value) => setValues(new Map(values).set(name, value))}
            />
          )
        })}
        {chat && (
          <Field>
            <FieldLabel>
              {t(($) => $['promptEditor.query.item.title'], { ns: 'common' })}
            </FieldLabel>
            <Textarea rows={3} required value={query} onValueChange={setQuery} />
          </Field>
        )}
        {invalid && (
          <p role="alert" className="system-sm-regular text-text-destructive">
            {t(($) => $['errorMsg.invalidJson'], { field: invalid })}
          </p>
        )}
        {running ? (
          <Button
            type="button"
            onClick={state.requestStop}
            disabled={!trace.taskId || state.stopping}
          >
            {t(($) => $['pointAndTalk.stop'])}
          </Button>
        ) : (
          <Button
            type="submit"
            variant="primary"
            disabled={variables.some(
              (v) => v.required === true && !inputTypes.includes(asText(v.type)),
            )}
          >
            <span aria-hidden className="i-ri-play-line size-4" />
            {t(($) => $['common.run'])}
          </Button>
        )}
        {stopError && (
          <p role="alert" className="system-sm-regular text-text-destructive">
            {stopError}
          </p>
        )}
      </form>
      {trace && <TraceDetails trace={trace} focus={focus} />}
    </div>
  )
}

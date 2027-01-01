import type { Data, LogicNode } from './graph-adapter'
import { Button } from '@langgenius/dify-ui/button'
import { Field, FieldLabel } from '@langgenius/dify-ui/field'
import { Fieldset, FieldsetLegend } from '@langgenius/dify-ui/fieldset'
import { Input } from '@langgenius/dify-ui/input'
import { Switch } from '@langgenius/dify-ui/switch'
import { Textarea } from '@langgenius/dify-ui/textarea'
import { useAtomValue } from 'jotai'
import { useQueryState } from 'nuqs'
import { useTranslation } from 'react-i18next'
import { ACCOUNT_SETTING_TAB } from '@/app/components/header/account-setting/constants'
import ModelParameterModal from '@/app/components/header/account-setting/model-provider-page/model-parameter-modal'
import {
  settingsQueryParamName,
  settingsQueryParser,
} from '@/app/components/header/account-setting/query-params'
import { isCurrentWorkspaceManagerAtom } from '@/context/workspace-state'
import { env } from '@/env'
import { asText, canEditNode, isRecord, items, record } from './graph-adapter'

type Edit = (patch: Data) => void

export function ClassicHint() {
  const { t } = useTranslation(['workflow', 'accountSettings'])
  const manager = useAtomValue(isCurrentWorkspaceManagerAtom)
  const [settings, setSettings] = useQueryState(settingsQueryParamName, settingsQueryParser)
  return (
    <div className="grid justify-items-start gap-2 rounded-xl bg-background-section p-3 system-sm-regular text-text-secondary">
      {t(($) => $['studioV2.classic'])}
      {manager && !settings && env.NEXT_PUBLIC_ENABLE_WORKSPACE_ENGINE_SWITCH && (
        <Button size="sm" onClick={() => void setSettings(ACCOUNT_SETTING_TAB.WORKSPACE_VERSION)}>
          {t(($) => $['workspaceVersion.title'], { ns: 'accountSettings' })}
        </Button>
      )}
    </div>
  )
}

function ModelField({ model, edit, disabled }: { model: Data; edit: Edit; disabled: boolean }) {
  const { t } = useTranslation(['workflow'])
  const mode = asText(model.mode) || 'chat'
  const params = record(model.completion_params)
  return (
    <Fieldset className="grid gap-1">
      <FieldsetLegend className="system-sm-medium text-text-secondary">
        {t(($) => $['common.model'])}
      </FieldsetLegend>
      <ModelParameterModal
        triggerContainerClassName="min-w-0"
        modelId={asText(model.name)}
        provider={asText(model.provider)}
        isAdvancedMode
        readonly={disabled}
        hideDebugWithMultipleModel
        modelPredicate={(_, item) => (item.model_properties.mode ?? 'chat') === mode}
        setModel={({ modelId: name, provider }) => edit({ model: { name, provider, mode } })}
        completionParams={params}
        onCompletionParamsChange={(next) => {
          // The settings control returns a full map. Explicitly clear only
          // the options switched off by the author.
          const patch: Data = { ...next }
          for (const key of Object.keys(params)) {
            if (!Object.hasOwn(next, key)) patch[key] = undefined
          }
          edit({ model: { completion_params: patch } })
        }}
      />
    </Fieldset>
  )
}

function ModelFields({ data, edit, disabled }: { data: Data; edit: Edit; disabled: boolean }) {
  const { t } = useTranslation(['workflow'])
  const prompts = data.prompt_template
  const label = t(($) => $['nodes.llm.prompt'])
  return (
    <>
      <ModelField model={record(data.model)} edit={edit} disabled={disabled} />
      {Array.isArray(prompts) ? (
        items(prompts).map((entry, index) => {
          const prompt = record(entry)
          if (typeof prompt.text !== 'string' || prompt.edition_type === 'jinja2')
            return <ClassicHint key={asText(prompt.id) || index} />
          return (
            <Field key={asText(prompt.id) || index}>
              <FieldLabel>
                {label} · {asText(prompt.role) || index + 1}
              </FieldLabel>
              <Textarea
                rows={6}
                className="resize-y"
                value={prompt.text}
                onValueChange={(text) => edit({ prompt_template: { [index]: { text } } })}
              />
            </Field>
          )
        })
      ) : isRecord(prompts) &&
        typeof prompts.text === 'string' &&
        prompts.edition_type !== 'jinja2' ? (
        <Field>
          <FieldLabel>{label}</FieldLabel>
          <Textarea
            rows={8}
            value={prompts.text}
            onValueChange={(value) => edit({ prompt_template: { text: value } })}
          />
        </Field>
      ) : (
        <ClassicHint />
      )}
    </>
  )
}

function BranchFields({ data, edit }: { data: Data; edit: Edit }) {
  const { t } = useTranslation(['workflow'])
  const cases = Array.isArray(data.cases) ? items(data.cases) : [data]
  return cases.map((entry, i) => {
    const branch = record(entry)
    return (
      <div
        className="grid gap-3 rounded-xl bg-background-section p-3"
        key={asText(branch.case_id) || i}
      >
        <span className="system-xs-semibold text-text-secondary">
          {i === 0 ? 'IF' : `ELIF ${i}`}
        </span>
        {items(branch.conditions).map((value, j) => {
          const condition = record(value)
          const op = asText(condition.comparison_operator)
          const variable = items(condition.variable_selector).join('.')
          const comparable =
            typeof condition.value === 'string' &&
            !['empty', 'not empty', 'null', 'not null'].includes(op)
          const change = (text: string) => {
            const patch = { conditions: { [j]: { value: text } } }
            edit(Array.isArray(data.cases) ? { cases: { [i]: patch } } : patch)
          }
          return (
            <div className="grid gap-1" key={asText(condition.id) || j}>
              <span className="system-xs-medium wrap-anywhere text-text-tertiary">
                {variable} {op}
              </span>
              {comparable ? (
                <Field>
                  <FieldLabel>{t(($) => $['env.modal.value'])}</FieldLabel>
                  <Input
                    value={asText(condition.value)}
                    onChange={(event) => change(event.target.value)}
                  />
                </Field>
              ) : (
                <span className="system-xs-regular text-text-secondary">
                  {JSON.stringify(condition.value)}
                </span>
              )}
            </div>
          )
        })}
      </div>
    )
  })
}

function NodeFields({ node, edit, disabled }: { node: LogicNode; edit: Edit; disabled: boolean }) {
  const { t } = useTranslation(['workflow', 'appDebug'])
  const data = node._raw.data
  switch (node.kind) {
    case 'llm':
      return <ModelFields data={data} edit={edit} disabled={disabled} />
    case 'answer':
      return (
        <Field>
          <FieldLabel>{t(($) => $['blocks.answer'])}</FieldLabel>
          <Textarea
            rows={6}
            value={asText(data.answer)}
            onValueChange={(value) => edit({ answer: value })}
          />
        </Field>
      )
    case 'start':
      return items(data.variables).map((item, i) => {
        const variable = record(item)
        const name = asText(variable.variable)
        const required = t(($) => $['nodes.start.required'])
        return (
          <div key={name || i} className="grid gap-2 rounded-xl bg-background-section p-3">
            <Field>
              <FieldLabel>
                {t(($) => $['nodes.start.inputField'])} · {name}
              </FieldLabel>
              <Input
                value={asText(variable.label)}
                onChange={(event) => edit({ variables: { [i]: { label: event.target.value } } })}
              />
            </Field>
            <div className="flex items-center justify-between system-xs-medium text-text-secondary">
              {required}
              <Switch
                aria-label={`${required} · ${name}`}
                disabled={disabled}
                checked={variable.required === true}
                onCheckedChange={(checked) => edit({ variables: { [i]: { required: checked } } })}
              />
            </div>
          </div>
        )
      })
    case 'end':
      return items(data.outputs).map((item, i) => {
        const output = record(item)
        return (
          <Field key={JSON.stringify([output.value_selector, i])}>
            <FieldLabel>
              {t(($) => $['common.output'])} · {items(output.value_selector).join('.')}
            </FieldLabel>
            <Input
              required
              pattern="[A-Za-z_][A-Za-z0-9_]*"
              value={asText(output.variable)}
              onChange={(event) => edit({ outputs: { [i]: { variable: event.target.value } } })}
            />
          </Field>
        )
      })
    case 'if-else':
      return <BranchFields data={data} edit={edit} />
    case 'tool':
      return Object.entries(record(data.tool_parameters)).map(([name, entry]) => {
        const param = record(entry)
        if (
          typeof param.value !== 'string' ||
          !['constant', 'mixed'].includes(asText(param.type)) ||
          /secret|password|token|api[_-]?key/i.test(name)
        )
          return (
            <span key={name} className="system-sm-regular text-text-tertiary">
              {name} · {t(($) => $['common.viewOnly'])}
            </span>
          )
        return (
          <Field key={name}>
            <FieldLabel>{name}</FieldLabel>
            <Textarea
              rows={3}
              value={param.value}
              onValueChange={(value) => edit({ tool_parameters: { [name]: { value } } })}
            />
          </Field>
        )
      })
    case 'knowledge-retrieval': {
      const config = record(data.multiple_retrieval_config)
      return (
        <>
          <div className="grid gap-1 system-sm-medium text-text-secondary">
            {t(($) => $['nodes.knowledgeRetrieval.knowledge'])}
            {items(data.dataset_ids).map((id) => (
              <span key={asText(id)} className="font-mono text-xs wrap-anywhere">
                {asText(id)}
              </span>
            ))}
          </div>
          {typeof config.top_k === 'number' && (
            <Field>
              <FieldLabel>{t(($) => $['datasetConfig.top_k'], { ns: 'appDebug' })}</FieldLabel>
              <Input
                type="number"
                min={1}
                required
                value={config.top_k}
                onChange={(event) => {
                  const next = event.target.valueAsNumber
                  if (Number.isInteger(next) && next > 0)
                    edit({ multiple_retrieval_config: { top_k: next } })
                }}
              />
            </Field>
          )}
        </>
      )
    }
    default:
      return null
  }
}

export function NodeEditor({
  node,
  edit,
  disabled,
}: {
  node: LogicNode
  edit: Edit
  disabled: boolean
}) {
  const { t } = useTranslation(['workflow'])
  const data = node._raw.data
  if (!canEditNode(node)) {
    // Configuration can contain provider credentials. Only enumerate structure.
    return (
      <div className="grid gap-4">
        <ClassicHint />
        <p className="system-sm-regular wrap-anywhere text-text-secondary">{node.summary}</p>
        <dl className="grid gap-2 system-xs-regular text-text-secondary">
          {Object.entries(data)
            .filter(([key]) => !key.startsWith('_'))
            .map(([key, value]) => (
              <div key={key} className="flex justify-between gap-3">
                <dt className="wrap-anywhere">{key}</dt>
                <dd className="text-text-tertiary">
                  {Array.isArray(value)
                    ? `[${value.length}]`
                    : value === null
                      ? 'null'
                      : typeof value}
                </dd>
              </div>
            ))}
        </dl>
      </div>
    )
  }
  return (
    <Fieldset disabled={disabled} className="grid min-w-0 gap-4">
      <Field>
        <FieldLabel>{t(($) => $['common.nodeTitle'])}</FieldLabel>
        <Input
          required
          value={asText(data.title)}
          onChange={(event) => edit({ title: event.target.value })}
        />
      </Field>
      <Field>
        <FieldLabel>{t(($) => $['common.nodeDescription'])}</FieldLabel>
        <Textarea
          rows={2}
          value={asText(data.desc)}
          onValueChange={(value) => edit({ desc: value })}
        />
      </Field>
      <NodeFields node={node} edit={edit} disabled={disabled} />
    </Fieldset>
  )
}

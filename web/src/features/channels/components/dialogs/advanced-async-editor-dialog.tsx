/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { Check, ChevronDown, ChevronRight } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import {
  ADVANCED_ASYNC_ARK_ENTRY_PATHS,
  ADVANCED_ASYNC_LEGACY_PROTOCOL,
  ADVANCED_ASYNC_PROTOCOLS,
  ADVANCED_ASYNC_SYNC_BRIDGE_MAX_POLL_MS,
  ADVANCED_ASYNC_SYNC_BRIDGE_MAX_WAIT_SECONDS,
  ADVANCED_ASYNC_SYNC_BRIDGE_MIN_POLL_MS,
  ADVANCED_ASYNC_UPSTREAMS,
  applyAdvancedAsyncProtocol,
  applyAdvancedAsyncUpstream,
  createMPSUpstreamConfig,
  createAdvancedAsyncConfig,
  detectAdvancedAsyncProtocol,
  detectAdvancedAsyncUpstream,
  formatPathInput,
  formatStatusMapInput,
  normalizeAdvancedAsyncConfig,
  parseAdvancedAsyncConfig,
  parsePathInput,
  parseStatusMapInput,
  stringifyAdvancedAsyncConfig,
  validateAdvancedAsyncConfig,
  type AdvancedAsyncProtocol,
  type AdvancedAsyncUpstreamDriver,
} from '../../lib/advanced-async'
import type { AdvancedAsyncConfig, AdvancedCustomRouteAuth } from '../../types'

type AdvancedAsyncEditorDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  value: string
  onSave: (value: string) => void
}

const AUTH_TYPES = ['header', 'query', 'none'] as const
const SUBMIT_METHODS = ['POST', 'PUT', 'PATCH'] as const
const QUERY_METHODS = ['GET', 'POST'] as const
const CONTENT_TYPES = ['json', 'multipart'] as const
const TASK_ID_LOCATIONS = ['query', 'path'] as const

/** Everything the dialog derives when it opens with `value`. */
function dialogStateFromValue(value: string) {
  const next = parseAdvancedAsyncConfig(value) || createAdvancedAsyncConfig()
  return {
    config: next,
    jsonText: stringifyAdvancedAsyncConfig(next),
    protocol: detectAdvancedAsyncProtocol(next),
    upstreamDriver: detectAdvancedAsyncUpstream(next),
    // 新建时字段映射还是默认的骨架，先展开比让人以为没有这些设置好。
    advancedOpen: !next.submit.upstream_path.trim(),
  }
}

export function AdvancedAsyncEditorDialog({
  open,
  onOpenChange,
  value,
  onSave,
}: AdvancedAsyncEditorDialogProps) {
  const { t } = useTranslation()
  const [initial] = useState(() => dialogStateFromValue(value))
  const [config, setConfig] = useState<AdvancedAsyncConfig>(initial.config)
  const [activeTab, setActiveTab] = useState<'form' | 'json'>('form')
  const [jsonText, setJsonText] = useState(initial.jsonText)
  const [jsonError, setJsonError] = useState<string | null>(null)
  const [protocol, setProtocol] = useState<AdvancedAsyncProtocol>(
    initial.protocol
  )
  const [upstreamDriver, setUpstreamDriver] =
    useState<AdvancedAsyncUpstreamDriver>(initial.upstreamDriver)
  const [advancedOpen, setAdvancedOpen] = useState(initial.advancedOpen)

  // 每次打开（或打开期间换了来源值）都从当前 value 重新开始编辑：在渲染期
  // 直接归位，避免先画一帧上一次的配置再被 effect 覆盖。
  const [source, setSource] = useState({ open, value })
  if (source.open !== open || source.value !== value) {
    setSource({ open, value })
    if (open) {
      const next = dialogStateFromValue(value)
      setConfig(next.config)
      setJsonText(next.jsonText)
      setJsonError(null)
      setActiveTab('form')
      setProtocol(next.protocol)
      setUpstreamDriver(next.upstreamDriver)
      setAdvancedOpen(next.advancedOpen)
    }
  }

  const validationError = useMemo(
    () => validateAdvancedAsyncConfig(config),
    [config]
  )

  const update = (patch: Partial<AdvancedAsyncConfig>) => {
    setConfig((current) =>
      normalizeAdvancedAsyncConfig({ ...current, ...patch })
    )
  }

  const updateSubmit = (patch: Partial<AdvancedAsyncConfig['submit']>) => {
    update({ submit: { ...config.submit, ...patch } })
  }

  const updateQuery = (patch: Partial<AdvancedAsyncConfig['query']>) => {
    update({ query: { ...config.query, ...patch } })
  }

  const updateFields = (patch: Partial<AdvancedAsyncConfig['fields']>) => {
    update({ fields: { ...config.fields, ...patch } })
  }

  const updateBilling = (
    patch: Partial<NonNullable<AdvancedAsyncConfig['billing']>>
  ) => {
    update({
      billing: { ...(config.billing || { mode: 'per_call' }), ...patch },
    })
  }

  const updateSyncBridge = (
    patch: Partial<NonNullable<AdvancedAsyncConfig['sync_bridge']>>
  ) => {
    update({
      sync_bridge: {
        enabled: true,
        ...config.sync_bridge,
        // 开桥必须带一个合法上限：留空时表单立刻变红，而输入框是空的，
        // 没人知道该填什么。180 是入口读超时内的常用上限。
        max_wait_seconds: config.sync_bridge?.max_wait_seconds ?? 180,
        ...patch,
      },
    })
  }

  const updateAuth = (
    target: 'submit' | 'query',
    patch: Partial<AdvancedCustomRouteAuth>
  ) => {
    const current = target === 'submit' ? config.submit.auth : config.query.auth
    const next: AdvancedCustomRouteAuth = {
      type: current?.type || 'header',
      name: current?.name || '',
      value: current?.value || '',
      ...patch,
    }
    if (target === 'submit') updateSubmit({ auth: next })
    else updateQuery({ auth: next })
  }

  // APIDUO:builtin-upstream:BEGIN
  const mpsConfig = (config.upstream_config || {}) as Record<string, unknown>
  const mpsText = (key: string) => String(mpsConfig[key] ?? '')
  const mpsNumber = (key: string) => {
    const raw = mpsConfig[key]
    return typeof raw === 'number' ? raw : ''
  }
  // 模板与内置驱动都不需要运营逐格填报文；只有自定义才摆出输入框。
  const wireFormatHidden = upstreamDriver !== 'custom'

  const updateUpstreamConfig = (patch: Record<string, unknown>) => {
    update({ upstream_config: { ...mpsConfig, ...patch } })
  }

  const selectUpstream = (next: AdvancedAsyncUpstreamDriver) => {
    setUpstreamDriver(next)
    if (next === 'ark') {
      const applied = applyAdvancedAsyncUpstream(config, 'ark')
      // 老配置的 protocol 可能写着 custom：方舟模板与方舟客户端形状是同一个
      // 常见组合，一并落下来，省得存一个已经没人认识的协议名。
      if (protocol === 'custom') {
        setProtocol('ark')
        setConfig({
          ...applied,
          protocol: 'ark',
          incoming_paths: [...ADVANCED_ASYNC_ARK_ENTRY_PATHS],
        })
      } else {
        setConfig(applied)
      }
      setAdvancedOpen(false)
      return
    }
    if (next === 'mps') {
      // 内置驱动只出图：协议跟着切到 images，stale 的报文路径由 apply 清掉。
      const applied = applyAdvancedAsyncUpstream(
        applyAdvancedAsyncProtocol(config, 'images'),
        'mps'
      )
      setProtocol('images')
      setConfig({
        ...applied,
        upstream_config: config.upstream_config || createMPSUpstreamConfig(),
      })
      return
    }
    // 切回自定义：字段与驱动参数都保留，运营切回来不用重填。
    setConfig(applyAdvancedAsyncUpstream(config, 'custom'))
  }
  // APIDUO:builtin-upstream:END

  const selectProtocol = (next: AdvancedAsyncProtocol) => {
    setProtocol(next)
    if (next === 'custom') return
    const applied = applyAdvancedAsyncProtocol(config, next)
    setConfig(applied)
    // 协议预设会重写上游报文的全部字段，驱动的显示必须跟着重新识别：
    // 否则「方舟模板」的只读摘要会显示 Images 的路径。
    setUpstreamDriver(detectAdvancedAsyncUpstream(applied))
    // 预设已经写全字段映射，收起高级区，把注意力留给真正还要填的东西：
    // 模型名与鉴权。
    setAdvancedOpen(false)
  }

  const switchTab = (nextTab: string) => {
    if (nextTab === 'json') {
      setJsonText(stringifyAdvancedAsyncConfig(config))
      setJsonError(null)
    }
    setActiveTab(nextTab as 'form' | 'json')
  }

  const applyJson = (): AdvancedAsyncConfig | null => {
    const parsed = parseAdvancedAsyncConfig(jsonText)
    if (!parsed) {
      setJsonError(t('Invalid JSON'))
      return null
    }
    const error = validateAdvancedAsyncConfig(parsed)
    if (error) {
      setJsonError(t(error.message))
      return null
    }
    setJsonError(null)
    setConfig(parsed)
    setProtocol(detectAdvancedAsyncProtocol(parsed))
    return parsed
  }

  const save = () => {
    const next = activeTab === 'json' ? applyJson() : config
    if (!next) return
    // 方舟入口固定：老配置里可能还留着 /v1/video/generations，直接回填成
    // 三条内置路径，别把一个「看起来配过、其实不生效」的列表存下去。
    const normalized =
      detectAdvancedAsyncProtocol(next) === 'ark'
        ? { ...next, incoming_paths: [...ADVANCED_ASYNC_ARK_ENTRY_PATHS] }
        : next
    if (validateAdvancedAsyncConfig(normalized)) return
    onSave(stringifyAdvancedAsyncConfig(normalized))
    onOpenChange(false)
  }

  // 老配置可能写着 custom：只有在这种情况下才把历史项挂出来，新配置永远
  // 只在 Images / Ark 之间选。
  const protocolOptions = ADVANCED_ASYNC_PROTOCOLS.some(
    (candidate) => candidate.value === protocol
  )
    ? ADVANCED_ASYNC_PROTOCOLS
    : [...ADVANCED_ASYNC_PROTOCOLS, ADVANCED_ASYNC_LEGACY_PROTOCOL]
  const activeProtocol = protocolOptions.find(
    (candidate) => candidate.value === protocol
  )
  // 方舟入口是网关内置的（ApiduoArkAliasDispatcher 按模型认领三条路径），
  // 渠道里的 incoming_paths 对它们没有作用，置灰免得运营以为改了会生效。
  const arkEntriesBuiltIn = protocol === 'ark'
  const fieldCount = [
    config.fields.task_id_path,
    config.fields.status_path,
    config.fields.result_url_path,
    config.fields.progress_path,
    config.fields.error_path,
  ].filter((path) => (path || []).length > 0).length

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Advanced async routes')}
      titleClassName='apiduo-text'
      description={t(
        'Pick the upstream task protocol, then adjust whatever differs.'
      )}
      contentClassName='flex h-[min(90dvh,var(--dialog-available-height,calc(100dvh-2rem)))] flex-col gap-0 overflow-hidden p-0 sm:max-w-4xl'
      headerClassName='border-b px-6 py-4'
      footerClassName='border-t p-4 sm:mx-0 sm:mb-0 sm:p-6'
      contentHeight='100%'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            onClick={save}
            disabled={activeTab === 'form' && validationError !== null}
          >
            <Check data-icon='inline-start' />
            {t('Save changes')}
          </Button>
        </>
      }
    >
      <Tabs
        value={activeTab}
        onValueChange={switchTab}
        className='min-w-0 gap-0'
      >
        <div className='bg-popover sticky top-0 z-10 border-b px-4 py-3'>
          <TabsList className='grid h-auto w-full grid-cols-2 gap-1'>
            <TabsTrigger value='form'>{t('Form')}</TabsTrigger>
            <TabsTrigger value='json'>{t('Full JSON')}</TabsTrigger>
          </TabsList>
        </div>

        <TabsContent value='form' className='flex flex-col gap-6 p-4'>
          {validationError ? (
            <Alert variant='destructive'>
              <AlertDescription>{t(validationError.message)}</AlertDescription>
            </Alert>
          ) : null}

          <section className='space-y-3 rounded-lg border p-3'>
            <Field label={t('Protocol')}>
              <select
                className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                value={protocol}
                onChange={(event) =>
                  selectProtocol(event.target.value as AdvancedAsyncProtocol)
                }
              >
                {protocolOptions.map((candidate) => (
                  <option key={candidate.value} value={candidate.value}>
                    {t(candidate.label)}
                  </option>
                ))}
              </select>
            </Field>
            {activeProtocol?.description ? (
              <p className='text-muted-foreground text-xs'>
                {t(activeProtocol.description)}
              </p>
            ) : null}
            <Field
              label={t('Downstream path')}
              hint={t(
                arkEntriesBuiltIn
                  ? 'Ark entries are built into the gateway and matched by model, so these three paths are fixed: editing them changes nothing. Only the Images and Custom protocols read this list.'
                  : 'One client path per line. Clients poll it as GET <path>/{task_id}.'
              )}
            >
              <textarea
                className={`border-input bg-background min-h-16 w-full rounded-md border px-3 py-2 font-mono text-sm${
                  arkEntriesBuiltIn ? ' cursor-not-allowed opacity-60' : ''
                }`}
                readOnly={arkEntriesBuiltIn}
                value={
                  arkEntriesBuiltIn
                    ? ADVANCED_ASYNC_ARK_ENTRY_PATHS.join('\n')
                    : (config.incoming_paths || []).join('\n')
                }
                onChange={
                  arkEntriesBuiltIn
                    ? undefined
                    : (event) =>
                        update({
                          incoming_paths: event.target.value
                            .split('\n')
                            .map((line) => line.trim())
                            .filter(Boolean),
                        })
                }
              />
            </Field>
          </section>

          {/* APIDUO:builtin-upstream:BEGIN */}
          <section className='space-y-3 rounded-lg border p-3'>
            <Field
              label={t('Upstream driver')}
              hint={t(
                'Ark fills in the whole task protocol as a template; MPS is a built-in driver; Custom means you describe the wire format with the fields below.'
              )}
            >
              <select
                className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                value={upstreamDriver}
                onChange={(event) =>
                  selectUpstream(
                    event.target.value as AdvancedAsyncUpstreamDriver
                  )
                }
              >
                {ADVANCED_ASYNC_UPSTREAMS.map((candidate) => (
                  <option key={candidate.value} value={candidate.value}>
                    {t(candidate.label)}
                  </option>
                ))}
              </select>
            </Field>
            {upstreamDriver === 'ark' ? (
              <div className='bg-muted/30 space-y-2.5 rounded-md border p-3'>
                <dl className='grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-xs'>
                  <dt className='text-muted-foreground'>
                    {t('Upstream submit')}
                  </dt>
                  <dd className='font-mono break-all'>
                    {config.submit.method || 'POST'}{' '}
                    {config.submit.upstream_path}
                  </dd>
                  <dt className='text-muted-foreground'>
                    {t('Upstream query')}
                  </dt>
                  <dd className='font-mono break-all'>
                    {config.query.method || 'GET'} {config.query.upstream_path}
                  </dd>
                  <dt className='text-muted-foreground'>{t('Task id path')}</dt>
                  <dd className='font-mono break-all'>
                    {(config.fields.task_id_paths?.length
                      ? config.fields.task_id_paths
                      : [config.fields.task_id_path]
                    )
                      .map((path) => formatPathInput(path))
                      .filter(Boolean)
                      .join(' → ')}
                  </dd>
                  <dt className='text-muted-foreground'>{t('Status path')}</dt>
                  <dd className='font-mono break-all'>
                    {formatPathInput(config.fields.status_path)}
                  </dd>
                  <dt className='text-muted-foreground'>
                    {t('Result URL path')}
                  </dt>
                  <dd className='font-mono break-all'>
                    {formatPathInput(config.fields.result_url_path)}
                  </dd>
                </dl>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'This template is fixed: only the channel base URL, the model and the key are yours to fill. Switch to custom only when the upstream deviates from the Ark task protocol.'
                  )}
                </p>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'The channel base URL stops at the host (for example https://ark.cn-beijing.volces.com); the path already carries /api/v3, so repeating it doubles the segment.'
                  )}
                </p>
                <Button
                  type='button'
                  variant='link'
                  size='sm'
                  className='h-auto p-0 text-xs'
                  onClick={() => selectUpstream('custom')}
                >
                  {t('Switch to custom wire format')}
                </Button>
              </div>
            ) : null}
            {upstreamDriver === 'mps' ? (
              <>
                <div className='bg-muted/40 text-muted-foreground space-y-0.5 rounded-md border p-2.5 font-mono text-xs'>
                  <div>mps.tencentcloudapi.com</div>
                  <div>ProcessImage · DescribeImageTaskDetail · 2019-06-12</div>
                  <div>
                    TC3-HMAC-SHA256 · {t('channel key as secretId|secretKey')}
                  </div>
                </div>
                <div className='grid gap-3 sm:grid-cols-2'>
                  <Field
                    label={t('COS bucket')}
                    hint={t(
                      'The upstream only reads objects from COS, so the gateway uploads the input first. The bucket must belong to the same account and region.'
                    )}
                  >
                    <input
                      className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
                      value={mpsText('bucket')}
                      placeholder='chaofen-1436636638'
                      onChange={(event) =>
                        updateUpstreamConfig({ bucket: event.target.value })
                      }
                    />
                  </Field>
                  <Field
                    label={t('Bucket region')}
                    hint={t('Must match where the bucket lives')}
                  >
                    <input
                      className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
                      value={mpsText('region')}
                      placeholder='ap-guangzhou'
                      onChange={(event) =>
                        updateUpstreamConfig({ region: event.target.value })
                      }
                    />
                  </Field>
                  <Field
                    label={t('Output bucket')}
                    hint={t('Defaults to the input bucket')}
                  >
                    <input
                      className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
                      value={mpsText('output_bucket')}
                      onChange={(event) =>
                        updateUpstreamConfig({
                          output_bucket: event.target.value,
                        })
                      }
                    />
                  </Field>
                  <Field
                    label={t('Output region')}
                    hint={t('Defaults to the input region')}
                  >
                    <input
                      className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
                      value={mpsText('output_region')}
                      onChange={(event) =>
                        updateUpstreamConfig({
                          output_region: event.target.value,
                        })
                      }
                    />
                  </Field>
                  <Field
                    label={t('Object prefix')}
                    hint={t(
                      'Every request writes a unique key under this prefix; the result is written back to the same key'
                    )}
                  >
                    <input
                      className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
                      value={mpsText('object_prefix')}
                      placeholder='apiduo/sr/'
                      onChange={(event) =>
                        updateUpstreamConfig({
                          object_prefix: event.target.value,
                        })
                      }
                    />
                  </Field>
                  <Field label={t('Enhancement type')}>
                    <select
                      className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                      value={mpsText('sr_type') || 'standard'}
                      onChange={(event) =>
                        updateUpstreamConfig({ sr_type: event.target.value })
                      }
                    >
                      <option value='standard'>standard</option>
                      <option value='ultra'>ultra</option>
                    </select>
                  </Field>
                  <Field
                    label={t('Max magnify')}
                    hint={t('Requests above this are rejected locally')}
                  >
                    <input
                      type='number'
                      min={1}
                      max={10}
                      step={0.5}
                      className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                      value={mpsNumber('percent_max')}
                      placeholder='10'
                      onChange={(event) =>
                        updateUpstreamConfig({
                          percent_max: event.target.value
                            ? Number(event.target.value)
                            : undefined,
                        })
                      }
                    />
                  </Field>
                  <Field
                    label={t('Max input edge')}
                    hint={t(
                      'Leave empty to use the driver default (8192). 0 disables the check.'
                    )}
                  >
                    <input
                      type='number'
                      min={0}
                      className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                      value={mpsNumber('max_input_edge')}
                      placeholder='0'
                      onChange={(event) =>
                        updateUpstreamConfig({
                          max_input_edge: event.target.value
                            ? Number(event.target.value)
                            : undefined,
                        })
                      }
                    />
                  </Field>
                  <Field
                    label={t('Max input bytes')}
                    hint={t(
                      'Leave empty to use the driver default (10 MB). 0 disables the check.'
                    )}
                  >
                    <input
                      type='number'
                      min={0}
                      className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                      value={mpsNumber('max_input_bytes')}
                      placeholder='0'
                      onChange={(event) =>
                        updateUpstreamConfig({
                          max_input_bytes: event.target.value
                            ? Number(event.target.value)
                            : undefined,
                        })
                      }
                    />
                  </Field>
                </div>
              </>
            ) : null}
          </section>
          {/* APIDUO:builtin-upstream:END */}

          {wireFormatHidden ? null : (
            <>
              <section className='space-y-3'>
                <h3 className='text-sm font-medium'>{t('Upstream submit')}</h3>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Paths join the channel base URL; a full http(s) URL overrides it.'
                  )}
                </p>
                <div className='grid gap-3 sm:grid-cols-2'>
                  <Field label={t('Upstream path')}>
                    <input
                      className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
                      value={config.submit.upstream_path}
                      placeholder='/v1/video_generation'
                      onChange={(event) =>
                        updateSubmit({ upstream_path: event.target.value })
                      }
                    />
                  </Field>
                  <Field label={t('Method')}>
                    <select
                      className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                      value={config.submit.method || 'POST'}
                      onChange={(event) =>
                        updateSubmit({ method: event.target.value })
                      }
                    >
                      {SUBMIT_METHODS.map((method) => (
                        <option key={method} value={method}>
                          {method}
                        </option>
                      ))}
                    </select>
                  </Field>
                  <Field label={t('Content type')}>
                    <select
                      className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                      value={config.submit.content_type || 'json'}
                      onChange={(event) =>
                        updateSubmit({ content_type: event.target.value })
                      }
                    >
                      {CONTENT_TYPES.map((type) => (
                        <option key={type} value={type}>
                          {type}
                        </option>
                      ))}
                    </select>
                  </Field>
                </div>
                <AuthEditor
                  auth={config.submit.auth}
                  onChange={(patch) => updateAuth('submit', patch)}
                  label={t('Submit auth')}
                />
              </section>

              <section className='space-y-3'>
                <h3 className='text-sm font-medium'>{t('Upstream query')}</h3>
                <div className='grid gap-3 sm:grid-cols-2'>
                  <Field
                    label={t('Upstream path')}
                    hint={t('Use {task_id} to place the id in the path')}
                  >
                    <input
                      className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
                      value={config.query.upstream_path}
                      placeholder='/v1/query/video_generation'
                      onChange={(event) =>
                        updateQuery({ upstream_path: event.target.value })
                      }
                    />
                  </Field>
                  <Field label={t('Method')}>
                    <select
                      className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                      value={config.query.method || 'GET'}
                      onChange={(event) =>
                        updateQuery({ method: event.target.value })
                      }
                    >
                      {QUERY_METHODS.map((method) => (
                        <option key={method} value={method}>
                          {method}
                        </option>
                      ))}
                    </select>
                  </Field>
                  <Field label={t('Task id location')}>
                    <select
                      className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                      value={config.query.task_id_location || 'query'}
                      onChange={(event) =>
                        updateQuery({ task_id_location: event.target.value })
                      }
                    >
                      {TASK_ID_LOCATIONS.map((location) => (
                        <option key={location} value={location}>
                          {location}
                        </option>
                      ))}
                    </select>
                  </Field>
                  <Field label={t('Task id parameter')}>
                    <input
                      className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
                      value={config.query.task_id_param || 'task_id'}
                      onChange={(event) =>
                        updateQuery({ task_id_param: event.target.value })
                      }
                    />
                  </Field>
                </div>
                <AuthEditor
                  auth={config.query.auth}
                  onChange={(patch) => updateAuth('query', patch)}
                  label={t('Query auth')}
                />
              </section>
            </>
          )}

          {protocol === 'images' ? (
            <section className='space-y-3'>
              <div className='flex items-start justify-between gap-3'>
                <div className='space-y-1'>
                  <h3 className='text-sm font-medium'>{t('Sync bridge')}</h3>
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Answer the synchronous Images entry from this task API: the gateway submits the work, waits for the task, and returns the image.'
                    )}
                  </p>
                </div>
                <Switch
                  aria-label={t('Sync bridge')}
                  checked={Boolean(config.sync_bridge?.enabled)}
                  onCheckedChange={(checked) =>
                    updateSyncBridge({ enabled: checked })
                  }
                />
              </div>
              {config.sync_bridge?.enabled ? (
                <div className='space-y-3'>
                  <div className='grid gap-3 sm:grid-cols-2'>
                    <Field
                      label={t('Max wait (seconds)')}
                      hint={t(
                        'Must stay below the entry read timeout minus 10 seconds'
                      )}
                    >
                      <input
                        type='number'
                        min={1}
                        max={ADVANCED_ASYNC_SYNC_BRIDGE_MAX_WAIT_SECONDS}
                        className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                        value={config.sync_bridge?.max_wait_seconds ?? ''}
                        onChange={(event) =>
                          updateSyncBridge({
                            max_wait_seconds: event.target.value
                              ? Number(event.target.value)
                              : undefined,
                          })
                        }
                      />
                    </Field>
                    <Field
                      label={t('Poll interval (ms)')}
                      hint={t('Between 500 and 10000; empty uses 2000')}
                    >
                      <input
                        type='number'
                        min={ADVANCED_ASYNC_SYNC_BRIDGE_MIN_POLL_MS}
                        max={ADVANCED_ASYNC_SYNC_BRIDGE_MAX_POLL_MS}
                        step={100}
                        className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                        value={config.sync_bridge?.poll_interval_ms ?? ''}
                        onChange={(event) =>
                          updateSyncBridge({
                            poll_interval_ms: event.target.value
                              ? Number(event.target.value)
                              : undefined,
                          })
                        }
                      />
                    </Field>
                  </div>
                  <div className='space-y-2 rounded-md border border-amber-500/40 bg-amber-500/5 px-3 py-2'>
                    <p className='text-xs text-amber-700 dark:text-amber-400'>
                      {t(
                        'Only POST /v1/images/generations is affected. A wait that runs out answers 202 with the task id, and the upstream still finishes and bills; /v1/images/edits and the video protocols are untouched.'
                      )}
                    </p>
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'If another channel serves the same model synchronously, requests split between the two by weight: the success body is identical, but only the bridge can answer 202. Enable it only for models this channel alone serves.'
                      )}
                    </p>
                  </div>
                </div>
              ) : null}
            </section>
          ) : null}

          <section className='space-y-3'>
            <h3 className='text-sm font-medium'>{t('Billing')}</h3>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Prices are set per model as a billing expression; these fields only describe where the request carries the facts it reads.'
              )}
            </p>
            <div className='grid gap-3 sm:grid-cols-3'>
              <PathField
                label={t('Duration path')}
                value={config.billing?.duration_path}
                onChange={(path) => updateBilling({ duration_path: path })}
                placeholder='duration'
              />
              <Field
                label={t('Default seconds')}
                hint={t('Used when the request carries no duration')}
              >
                <input
                  type='number'
                  min={1}
                  className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                  value={config.billing?.default_seconds ?? ''}
                  onChange={(event) =>
                    updateBilling({
                      default_seconds: event.target.value
                        ? Number(event.target.value)
                        : undefined,
                    })
                  }
                />
              </Field>
              <Field
                label={t('Token fallback price')}
                hint={t('Charged when the vendor reports no token counts')}
              >
                <input
                  type='number'
                  min={0}
                  step='0.000001'
                  className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                  value={config.billing?.token_fallback_price ?? ''}
                  onChange={(event) =>
                    updateBilling({
                      token_fallback_price: event.target.value
                        ? Number(event.target.value)
                        : undefined,
                    })
                  }
                />
              </Field>
            </div>
          </section>

          {wireFormatHidden ? null : (
            <section className='rounded-lg border'>
              <button
                type='button'
                onClick={() => setAdvancedOpen((current) => !current)}
                className='flex w-full items-center justify-between gap-2 px-3 py-2.5 text-left'
              >
                <span className='flex items-center gap-2 text-sm font-medium'>
                  {advancedOpen ? (
                    <ChevronDown className='h-4 w-4' />
                  ) : (
                    <ChevronRight className='h-4 w-4' />
                  )}
                  {t('Field paths and status mapping')}
                </span>
                <span className='text-muted-foreground text-xs'>
                  {t('{{count}} configured', { count: fieldCount })}
                </span>
              </button>
              {advancedOpen ? (
                <div className='space-y-3 border-t px-3 py-3'>
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Dot-separated paths into the vendor JSON, e.g. data.task.id'
                    )}
                  </p>
                  <div className='grid gap-3 sm:grid-cols-2'>
                    <TaskIDPathField
                      label={t('Task id path')}
                      value={
                        config.fields.task_id_paths?.length
                          ? config.fields.task_id_paths
                          : [config.fields.task_id_path].filter(
                              (path) => (path || []).length > 0
                            )
                      }
                      onChange={(paths) =>
                        updateFields({
                          task_id_path: paths[0] || [],
                          task_id_paths: paths.length > 1 ? paths : undefined,
                        })
                      }
                    />
                    <PathField
                      label={t('Status path')}
                      value={config.fields.status_path}
                      onChange={(path) => updateFields({ status_path: path })}
                      placeholder='status'
                    />
                    <PathField
                      label={t('Result URL path')}
                      value={config.fields.result_url_path}
                      onChange={(path) =>
                        updateFields({ result_url_path: path })
                      }
                      placeholder='content.video_url'
                    />
                    <PathField
                      label={t('Progress path')}
                      value={config.fields.progress_path}
                      onChange={(path) => updateFields({ progress_path: path })}
                      placeholder='progress'
                    />
                    <PathField
                      label={t('Error path')}
                      value={config.fields.error_path}
                      onChange={(path) => updateFields({ error_path: path })}
                      placeholder='error.message'
                    />
                  </div>
                  <Field
                    label={t('Status mapping')}
                    hint={t(
                      'One vendor status per line: vendor = GATEWAY_STATUS'
                    )}
                  >
                    <textarea
                      className='border-input bg-background min-h-24 w-full rounded-md border px-3 py-2 font-mono text-sm'
                      value={formatStatusMapInput(config.fields.status_map)}
                      placeholder={'succeeded = SUCCESS\nfailed = FAILURE'}
                      onChange={(event) =>
                        updateFields({
                          status_map: parseStatusMapInput(event.target.value),
                        })
                      }
                    />
                  </Field>
                </div>
              ) : null}
            </section>
          )}
        </TabsContent>

        <TabsContent value='json' className='flex flex-col gap-3 p-4'>
          {jsonError ? (
            <Alert variant='destructive'>
              <AlertDescription>{jsonError}</AlertDescription>
            </Alert>
          ) : null}
          <textarea
            className='border-input bg-background min-h-[420px] w-full rounded-md border px-3 py-2 font-mono text-xs'
            value={jsonText}
            onChange={(event) => setJsonText(event.target.value)}
            onBlur={applyJson}
          />
        </TabsContent>
      </Tabs>
    </Dialog>
  )
}

function Field(props: {
  label: string
  hint?: string
  children: React.ReactNode
}) {
  return (
    <label className='flex flex-col gap-1.5'>
      <span className='text-sm font-medium'>{props.label}</span>
      {props.children}
      {props.hint ? (
        <span className='text-muted-foreground text-xs'>{props.hint}</span>
      ) : null}
    </label>
  )
}

function PathField(props: {
  label: string
  value: string[] | undefined
  onChange: (value: string[]) => void
  placeholder?: string
}) {
  return (
    <Field label={props.label}>
      <input
        className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
        value={formatPathInput(props.value)}
        placeholder={props.placeholder || 'data.task.id'}
        onChange={(event) => props.onChange(parsePathInput(event.target.value))}
      />
    </Field>
  )
}

// 任务号拼写随上游不同（方舟 id、海螺 task_id），所以这一格接受逗号分隔的
// 多条路径：靠前的优先，首个取到非空值的生效。输入过程中不规范化，失焦才
// 提交 —— 否则刚敲下的逗号会被即时裁掉，第二段永远打不进去。
function TaskIDPathField(props: {
  label: string
  value: string[][]
  onChange: (value: string[][]) => void
}) {
  const formatted = props.value.map((path) => path.join('.')).join(', ')
  const commit = (raw: string) => {
    const paths = raw
      .split(',')
      .map((part) => parsePathInput(part))
      .filter((path) => path.length > 0)
    props.onChange(paths)
  }
  return (
    <Field label={props.label}>
      <input
        key={formatted}
        className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
        defaultValue={formatted}
        placeholder='id, task_id'
        onBlur={(event) => commit(event.target.value)}
        onKeyDown={(event) => {
          if (event.key === 'Enter') {
            event.preventDefault()
            commit(event.currentTarget.value)
          }
        }}
      />
    </Field>
  )
}

function AuthEditor(props: {
  auth: AdvancedCustomRouteAuth | undefined
  onChange: (patch: Partial<AdvancedCustomRouteAuth>) => void
  label: string
}) {
  const { t } = useTranslation()
  const authType = props.auth?.type || 'header'
  return (
    <div className='space-y-2'>
      <div className='flex items-center gap-2'>
        <span className='text-sm font-medium'>{props.label}</span>
        <Badge variant='outline'>{authType}</Badge>
      </div>
      <div className='grid gap-3 sm:grid-cols-3'>
        <Field label={t('Type')}>
          <select
            className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
            value={authType}
            onChange={(event) =>
              props.onChange({
                type: event.target.value as AdvancedCustomRouteAuth['type'],
              })
            }
          >
            {AUTH_TYPES.map((type) => (
              <option key={type} value={type}>
                {type}
              </option>
            ))}
          </select>
        </Field>
        <Field label={t('Name')}>
          <input
            className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
            value={props.auth?.name || ''}
            disabled={authType === 'none'}
            placeholder='Authorization'
            onChange={(event) => props.onChange({ name: event.target.value })}
          />
        </Field>
        <Field label={t('Value')}>
          <input
            className='border-input bg-background h-9 w-full rounded-md border px-3 font-mono text-sm'
            value={props.auth?.value || ''}
            disabled={authType === 'none'}
            placeholder='Bearer {api_key}'
            onChange={(event) => props.onChange({ value: event.target.value })}
          />
        </Field>
      </div>
    </div>
  )
}

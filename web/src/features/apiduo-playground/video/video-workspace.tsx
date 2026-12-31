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
import { Loader2Icon, Trash2Icon } from 'lucide-react'
import { motion } from 'motion/react'
import { nanoid } from 'nanoid'
import {
  useCallback,
  useEffect,
  useEffectEvent,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { apiduoBlockMark } from '@/features/apiduo-marks/marks'
import { formatCurrencyFromUSD } from '@/lib/currency'
import { cn } from '@/lib/utils'

import {
  findModel,
  fixedUnitPrice,
  resolveGroupRatio,
} from '../billing/pricing'
import { BillPanelSlot, MoneyChip } from '../components/message-billing'
import type { BillingLedger } from '../hooks/use-billing-ledger'
import { useApiduoSpring } from '../hooks/use-motion'
import type { RequestMeta } from '../lib/request-meta'
import type { PlaygroundMode, VideoTask, VideoTaskStatus } from '../types'
import { Composer } from '../v2/composer'
import { ExamplesShelf } from '../v2/examples'
import type { RefImage } from '../v2/types'
import {
  createVideoTask,
  fetchVideoTask,
  fileToDataUrl,
  VIDEO_DURATIONS,
  VIDEO_RESOLUTIONS,
  type VideoTaskSnapshot,
} from './api'
import { findModel as findPricingModel, getCachedPricing } from '../billing/pricing'
import { classifyTaskPhase, extractArtifactUrls, resolveVideoContractParams } from '../lib/contract-form'
import { submitVideoByContract } from '../lib/contract-submit'

type WorkspaceVideoTask = VideoTask & { pollingPaused?: boolean }

interface VideoWorkspaceProps {
  tasks: WorkspaceVideoTask[]
  setTasks: (
    update: (tasks: WorkspaceVideoTask[]) => WorkspaceVideoTask[]
  ) => void
  patchTask: (id: string, patch: Partial<WorkspaceVideoTask>) => void
  model: string
  group: string
  /** 可选的模型与计费分组：视频输入区自带这两个选择器，页头不再重复。 */
  models: Array<{ label: string; value: string }>
  groups: Array<{ label: string; value: string; ratio: number | string }>
  onModelChange: (value: string) => void
  onGroupChange: (value: string) => void
  mode: PlaygroundMode
  modeCounts: Record<PlaygroundMode, number> | null
  onModeChange: (mode: PlaygroundMode) => void
  ledger: BillingLedger
  onOpenRequest: (key: string, meta?: RequestMeta) => void
  onCopyCurl: (key: string, meta?: RequestMeta) => void
  expandedBillingKey: string | null
  onToggleBilling: (key: string) => void
}

const VIDEO_CONCURRENCY = 2

/* The locale files spell these four keys unevenly (Queued / Running / Failed,
   but succeeded lowercase), so the mapping is explicit rather than derived. */
const STATUS_KEY: Record<VideoTaskStatus, string> = {
  queued: 'Queued',
  running: 'Running',
  succeeded: 'succeeded',
  failed: 'Failed',
}
const POLL_INTERVAL_MS = 2000
const MAX_POLL_DELAY_MS = 30_000
const MAX_POLL_FAILURES = 5
const TASK_NOT_FOUND = 'Upstream task not found'

const STATUS_STYLE: Record<string, string> = {
  queued: 'bg-muted text-muted-foreground',
  running: 'bg-sky-500/12 text-sky-700 dark:text-sky-400',
  succeeded: 'bg-emerald-500/12 text-emerald-700 dark:text-emerald-400',
  failed: 'bg-destructive/10 text-destructive',
}

function isActiveTask(task: WorkspaceVideoTask): boolean {
  return (
    !task.pollingPaused &&
    (task.status === 'queued' || task.status === 'running')
  )
}

export function VideoTaskPoller({
  task,
  patchTask,
  settle,
}: {
  task: WorkspaceVideoTask
  patchTask: VideoWorkspaceProps['patchTask']
  settle: BillingLedger['settle']
}) {
  const applySnapshot = useEffectEvent((snapshot: VideoTaskSnapshot) => {
    patchTask(task.id, {
      status: snapshot.status,
      progress: snapshot.progress,
      url: snapshot.url || task.url,
      error: snapshot.error || task.error,
      requestId: snapshot.requestId || task.requestId,
    })
    if (snapshot.status === 'succeeded') {
      settle(task.id, {
        usage: null,
        fallbackPrompt: task.prompt.length,
        requestId: task.requestId,
        stopped: false,
        durationMs: Date.now() - task.createdAt,
        firstTokenMs: null,
        context: { model: task.model, group: task.group },
        kind: 'image',
        imageCount: 1,
      })
    }
  })

  useEffect(() => {
    if (task.pollingPaused) return
    let cancelled = false
    let failures = 0
    async function poll() {
      if (task.pollUrl) {
        // Contract-driven polling: fetch via generic getJson and parse with contract vocabulary.
        // task.id remains the stable local ledger key; task.pollUrl carries the remote task id.
        const { getJson } = await import('../lib/request')
        const res = await getJson<Record<string, unknown>>(task.pollUrl)
        if (cancelled) return
        if (res.status === 404 || res.status === 410) {
          patchTask(task.id, { status: 'failed', error: TASK_NOT_FOUND, pollingPaused: true })
          return
        }
        if (res.error || !res.data) {
          failures += 1
          if (failures >= MAX_POLL_FAILURES) patchTask(task.id, { pollingPaused: true })
          else timer = window.setTimeout(poll, Math.min(POLL_INTERVAL_MS * 2 ** (failures - 1), MAX_POLL_DELAY_MS))
          return
        }
        failures = 0
        const contracts = findPricingModel(getCachedPricing(), task.model)?.operationContracts
        const view = contracts?.find((c) => c.operation === 'video.ark.create')
        const { phase, terminal } = classifyTaskPhase(res.data, view)
        const urls = extractArtifactUrls(res.data)
        const failedStatuses = phase === 'failure' || phase === 'cancelled' || phase === 'expired'
        const succeededWithArtifact = !failedStatuses && (phase === 'succeeded' || urls.length > 0) && urls.length > 0
        const nextStatus: VideoTaskStatus =
          succeededWithArtifact ? 'succeeded'
          : failedStatuses || (terminal && urls.length === 0) ? 'failed'
          : phase === 'running' ? 'running' : 'queued'
        const errMsg = nextStatus === 'failed'
          ? extractVideoErrorMessage(res.data) ?? (phase === 'succeeded' ? 'Task succeeded without video URL' : `Task ${phase}`)
          : ''
        applySnapshot({
          taskId: task.remoteTaskId ?? task.id,
          status: nextStatus,
          progress: nextStatus === 'succeeded' ? 100 : nextStatus === 'running' ? 50 : 10,
          url: urls[0] ?? '',
          error: errMsg,
          requestId: res.requestId || task.requestId,
        })
        if (nextStatus === 'succeeded' || nextStatus === 'failed') return
        timer = window.setTimeout(poll, POLL_INTERVAL_MS)
        return
      }
      const result = await fetchVideoTask(task.id)
      if (cancelled) return
      if (result.kind === 'not-found') {
        patchTask(task.id, { status: 'failed', error: TASK_NOT_FOUND })
        return
      }
      if (result.kind === 'transient-error') {
        failures += 1
        if (failures >= MAX_POLL_FAILURES) {
          patchTask(task.id, { pollingPaused: true })
          return
        }
        const delay = Math.min(
          POLL_INTERVAL_MS * 2 ** (failures - 1),
          MAX_POLL_DELAY_MS
        )
        timer = window.setTimeout(poll, delay)
        return
      }
      failures = 0
      const { snapshot } = result
      applySnapshot(snapshot)
      if (snapshot.status === 'succeeded' || snapshot.status === 'failed') {
        return
      }
      timer = window.setTimeout(poll, POLL_INTERVAL_MS)
    }
    let timer = window.setTimeout(poll, POLL_INTERVAL_MS)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [task.id, task.pollUrl, task.model, task.pollingPaused, patchTask])

  return null
}

export function VideoWorkspace({
  tasks,
  setTasks,
  patchTask,
  model,
  group,
  models,
  groups,
  onModelChange,
  onGroupChange,
  mode,
  modeCounts,
  onModeChange,
  ledger,
  onOpenRequest,
  onCopyCurl,
  expandedBillingKey,
  onToggleBilling,
}: VideoWorkspaceProps) {
  const { t } = useTranslation()
  const [prompt, setPrompt] = useState('')

  /* One clip, one price: the same base the image stage quotes, before the
     count (this mode has no count). Takes a model id so the picker can quote
     every row, not just the selected one. */
  const priceOf = useCallback(
    (target: string) => {
      const info = findModel(ledger.pricing, target)
      if (!info) return ''
      const { effective } = resolveGroupRatio(ledger.pricing, group, target)
      const unit =
        fixedUnitPrice(info) ??
        (info.quotaType === 1 ? info.modelPrice : info.modelRatio * 2)
      return formatCurrencyFromUSD(unit * effective, {
        digitsLarge: 4,
        digitsSmall: 4,
      })
    },
    [group, ledger.pricing]
  )
  const priceLabel = useMemo(() => priceOf(model), [priceOf, model])
  const isNew = useCallback(
    (target: string) =>
      (findModel(ledger.pricing, target)?.tags ?? []).includes('new'),
    [ledger.pricing]
  )
  /* 运营在模型管理里写的一句话，列表第二行就是它；没写才回落到能力事实。 */
  const descOf = useCallback(
    (target: string) => findModel(ledger.pricing, target)?.description || null,
    [ledger.pricing]
  )
  const [duration, setDuration] = useState<number>(VIDEO_DURATIONS[0])
  const [resolution, setResolution] = useState<string>(VIDEO_RESOLUTIONS[0])
  const [frames, setFrames] = useState<{
    first: RefImage | null
    last: RefImage | null
  }>({ first: null, last: null })
  // 提交中的任务和正在轮询的任务共用两个名额，暂停查询会归还名额。
  const inFlight = useRef(0)
  const running = tasks.filter(isActiveTask).length
  const resumePolling = (id: string) => {
    setTasks((current) => {
      if (current.filter(isActiveTask).length >= VIDEO_CONCURRENCY) {
        return current
      }
      return current.map((task) =>
        task.id === id ? { ...task, pollingPaused: false } : task
      )
    })
  }
  const scrollRef = useRef<HTMLDivElement | null>(null)
  // Progress arrives in jumps every 2 s; a spring turns each jump into motion
  // that decelerates into the new value instead of teleporting the bar.
  const progressSpring = useApiduoSpring('settle')

  /* 槽位是一次替换：换图/清除都要把上一条 object URL 归还，否则每换一张
     都会在页面存活期间漏掉一份文件。 */
  const framesRef = useRef(frames)
  // latest-ref 在提交后同步（换帧与卸载清理读它），渲染期不碰 ref。
  useEffect(() => {
    framesRef.current = frames
  })
  const setFrame = useCallback((slot: 'first' | 'last', file: File | null) => {
    const current = framesRef.current[slot]
    if (current) URL.revokeObjectURL(current.url)
    const next = file
      ? {
          id: `frame-${slot}-${Date.now()}`,
          file,
          url: URL.createObjectURL(file),
        }
      : null
    setFrames((prev) => ({ ...prev, [slot]: next }))
  }, [])
  useEffect(() => {
    return () => {
      const live = framesRef.current
      if (live.first) URL.revokeObjectURL(live.first.url)
      if (live.last) URL.revokeObjectURL(live.last.url)
    }
  }, [])

  const handleSubmit = async () => {
    const trimmed = prompt.trim()
    if (!trimmed || !model) return
    if (running >= VIDEO_CONCURRENCY || inFlight.current >= VIDEO_CONCURRENCY) {
      return
    }

    inFlight.current += 1
    const createdAt = Date.now()
    const localId = `vid-local-${nanoid()}`
    setTasks((prev) => [
      ...prev,
      {
        id: localId,
        prompt: trimmed,
        model,
        group,
        createdAt,
        status: 'queued',
        progress: 0,
        url: '',
        error: '',
        quota: 0,
        requestId: '',
        durationSeconds: duration,
        resolution,
        frameCount: (frames.first ? 1 : 0) + (frames.last ? 1 : 0),
        hasFirstFrame: Boolean(frames.first),
        hasLastFrame: Boolean(frames.last),
      },
    ])

    try {
      // 链路只认「URL 或 Base64」：data URL 是浏览器手里唯一不用先上传的形状。
      const firstFrame = frames.first
        ? await fileToDataUrl(frames.first.file)
        : ''
      const lastFrame = frames.last ? await fileToDataUrl(frames.last.file) : ''
      const view = findModel(ledger.pricing, model)?.operationContracts?.find(
        (c) => c.operation === 'video.ark.create'
      )
      if (view) {
        // Contract path: route, parameters and polling all derive from the model's operation_contracts.
        // Align duration/resolution/ratio to the contract domain and surface any adjustment explicitly.
        const aligned = resolveVideoContractParams(view, { duration, resolution })
        if (aligned.notice) toast.info(aligned.notice)

        const submitted = await submitVideoByContract({
          view,
          model,
          group,
          prompt: trimmed,
          duration: aligned.duration,
          resolution: aligned.resolution,
          ratio: aligned.ratio,
          firstFrame,
          lastFrame,
        })
        const terminalNow = submitted.status === 'failed' || (submitted.status === 'succeeded' && Boolean(submitted.url))
        const pollPath = view.operation === 'video.ark.create'
          ? '/pg/contract/ark-tasks/' + encodeURIComponent(submitted.taskId)
          : undefined
        patchTask(localId, {
          id: localId,
          remoteTaskId: submitted.taskId || undefined,
          status: submitted.status,
          progress: submitted.progress,
          url: submitted.url,
          error: submitted.error ?? (submitted.status === 'failed' ? 'Task failed' : ''),
          requestId: submitted.requestId,
          pollUrl: !terminalNow && submitted.taskId && pollPath ? pollPath : undefined,
          durationSeconds: aligned.duration,
          resolution: aligned.resolution ?? resolution,
        })
        if (submitted.error) toast.error(submitted.error)
        return
      }

      // Fallback: model has no video.ark.create contract — keep legacy submit + poll unchanged.
      const legacy = await createVideoTask({
        model,
        group,
        prompt: trimmed,
        duration,
        resolution,
        firstFrame,
        lastFrame,
      })
      if (legacy.error || !legacy.snapshot) {
        patchTask(localId, { status: 'failed', error: legacy.error ?? 'Request failed' })
        toast.error(legacy.error ?? 'Request failed')
        return
      }
      const snapshot = legacy.snapshot
      patchTask(localId, {
        id: snapshot.taskId || localId,
        status: snapshot.status,
        progress: snapshot.progress,
        url: snapshot.url,
        requestId: snapshot.requestId,
      })
      setPrompt('')
    } catch (error) {
      const message = error instanceof Error ? error.message : 'Request failed'
      patchTask(localId, { status: 'failed', error: message })
      toast.error(message)
    } finally {
      inFlight.current -= 1
      requestAnimationFrame(() => {
        const node = scrollRef.current
        if (node) node.scrollTop = node.scrollHeight
      })
    }
  }

  return (
    <div
      className='apg flex min-h-0 flex-1 flex-col overflow-hidden'
      data-apiduo={apiduoBlockMark('playground:video')}
    >
      <div className='apg-stage' ref={scrollRef}>
        <div className='apg-stage-inner'>
          {tasks.length === 0 ? (
            <ExamplesShelf
              available={models.map((item) => item.value)}
              kind='video'
              model={model}
              onPick={({
                prompt: next,
                ratio: nextRatio,
                model: nextModel,
              }) => {
                // A card is a claim about one model in one shape. 16:9 and 9:16
                // are the two sizes this API accepts, so the badge on the card
                // picks the segment rather than being a caption nobody follows.
                if (
                  nextModel !== model &&
                  models.some((item) => item.value === nextModel)
                ) {
                  onModelChange(nextModel)
                }
                setPrompt(next)
                setResolution(
                  nextRatio === '9:16'
                    ? VIDEO_RESOLUTIONS[1]
                    : VIDEO_RESOLUTIONS[0]
                )
              }}
            />
          ) : (
            <div className='flex w-full flex-col gap-3'>
              {tasks.map((task) => {
                const billing = ledger.billingByKey[task.id]
                const expanded = expandedBillingKey === task.id
                const active = isActiveTask(task)

                return (
                  <div
                    className='apd-rise border-border/60 bg-background rounded-xl border p-3'
                    key={task.id}
                  >
                    <div className='mb-2 flex flex-wrap items-center gap-2'>
                      <span
                        className={cn(
                          'apd-nudge rounded px-1.5 py-0.5 text-[10px] font-medium capitalize',
                          STATUS_STYLE[task.status]
                        )}
                        key={task.status}
                      >
                        {task.pollingPaused
                          ? t('Status checks paused')
                          : t(STATUS_KEY[task.status])}
                      </span>
                      <span className='text-muted-foreground font-mono text-[10.5px]'>
                        {task.durationSeconds}s · {task.resolution}
                      </span>
                      {/* The inputs belong on the receipt: after a few clips nobody
                        remembers which one used frames. */}
                      {task.frameCount ? (
                        <span className='text-muted-foreground text-[10.5px]'>
                          {task.frameCount >= 2
                            ? t('First and last frame')
                            : t('Image to video')}
                        </span>
                      ) : null}
                      <span className='text-muted-foreground truncate text-[11px]'>
                        {task.prompt}
                      </span>
                      <div className='ml-auto flex items-center gap-2'>
                        {active ? (
                          <span className='text-muted-foreground flex items-center gap-1.5 font-mono text-[11px]'>
                            <Loader2Icon className='size-3 animate-spin' />
                            {task.progress > 0
                              ? `${Math.round(task.progress)}%`
                              : t('Queued')}
                          </span>
                        ) : null}
                        {task.pollingPaused ? (
                          <Button
                            variant='outline'
                            size='xs'
                            disabled={running >= VIDEO_CONCURRENCY}
                            onClick={() => resumePolling(task.id)}
                          >
                            {t('Retry')}
                          </Button>
                        ) : null}
                        {billing ? (
                          <MoneyChip
                            billing={billing}
                            expanded={expanded}
                            onToggle={() => onToggleBilling(task.id)}
                          />
                        ) : null}
                        <button
                          aria-label={t('Remove')}
                          className='text-muted-foreground hover:text-destructive transition-colors'
                          onClick={() =>
                            setTasks((prev) =>
                              prev.filter((item) => item.id !== task.id)
                            )
                          }
                          type='button'
                        >
                          <Trash2Icon className='size-3.5' />
                        </button>
                      </div>
                    </div>

                    {active ? (
                      <div className='bg-muted h-1.5 w-full overflow-hidden rounded-full'>
                        <motion.div
                          animate={{ width: `${Math.max(6, task.progress)}%` }}
                          className='bg-primary h-full rounded-full'
                          initial={false}
                          transition={progressSpring}
                        />
                      </div>
                    ) : null}

                    {task.error ? (
                      <p className='text-destructive mt-2 text-[11.5px]'>
                        {task.error === TASK_NOT_FOUND
                          ? t(TASK_NOT_FOUND)
                          : task.error}
                      </p>
                    ) : null}

                    {task.url ? (
                      <video
                        className='apd-fade-up bg-muted mt-2 w-full rounded-lg'
                        controls
                        playsInline
                        src={task.url}
                      />
                    ) : null}

                    <BillPanelSlot
                      billing={billing}
                      modelName={model}
                      onCopyCurl={() =>
                        onCopyCurl(task.id, {
                          prompt: task.prompt,
                          model: task.model,
                          params: {
                            seconds: task.durationSeconds,
                            size: task.resolution,
                            firstFrame: task.hasFirstFrame ? 1 : 0,
                            lastFrame: task.hasLastFrame ? 1 : 0,
                          },
                        })
                      }
                      onOpenRequest={() =>
                        onOpenRequest(task.id, {
                          prompt: task.prompt,
                          model: task.model,
                          params: {
                            seconds: task.durationSeconds,
                            size: task.resolution,
                            firstFrame: task.hasFirstFrame ? 1 : 0,
                            lastFrame: task.hasLastFrame ? 1 : 0,
                          },
                        })
                      }
                      open={expanded}
                    />
                  </div>
                )
              })}
            </div>
          )}
        </div>
      </div>

      {/* One composer for the page: the same shell the image workspace uses,
          with this mode's two extra choices as inline segments. */}
      <Composer
        busy={running >= VIDEO_CONCURRENCY}
        cap={VIDEO_CONCURRENCY}
        count={1}
        descOf={descOf}
        isNew={isNew}
        group={group}
        groups={groups}
        hasResults={tasks.length > 0}
        mode={mode}
        modeCounts={modeCounts}
        model={model}
        models={models.map((item) => ({ ...item, label: item.label }))}
        allowRefs={false}
        onAddRefs={() => undefined}
        onVideoFrame={setFrame}
        videoFrames={frames}
        onClear={() => setTasks(() => [])}
        onCountChange={() => undefined}
        onGroupChange={onGroupChange}
        onModeChange={onModeChange}
        onModelChange={onModelChange}
        onPromptChange={setPrompt}
        onRatioChange={() => undefined}
        onRemoveRef={() => undefined}
        onResolutionChange={() => undefined}
        onSubmit={() => void handleSubmit()}
        onVideoDurationChange={setDuration}
        onVideoResolutionChange={setResolution}
        placeholder={t('Describe the shot you want')}
        priceLabel={priceLabel}
        priceOf={priceOf}
        priceUnit={t('per clip')}
        prompt={prompt}
        ratio='16:9'
        refNote=''
        refs={[]}
        resolution='1024'
        running={running}
        totalOf={() => ''}
        videoDuration={duration}
        videoDurations={contractVideoDurations(findModel(ledger.pricing, model)?.operationContracts)}
        videoResolution={resolution}
        videoResolutions={contractVideoResolutions(findModel(ledger.pricing, model)?.operationContracts)}
      />
    </div>
  )
}

function contractVideoDurations(
  contracts?: ReadonlyArray<import('@/lib/operation-contracts').OperationContractSummary>
): readonly number[] {
  const view = contracts?.find((c) => c.operation === 'video.ark.create')
  if (!view) return VIDEO_DURATIONS
  const d = view.params?.duration
  if (d?.enum && d.enum.length > 0) {
    const nums = d.enum.filter((x): x is number => typeof x === 'number')
    if (nums.length > 0) return nums
  }
  if (d?.max !== undefined && Number.isFinite(d.max)) {
    const cap = Math.min(d.max, 30)
    const base = [4, 5, 6, 8, 10, 12, 15, 20, 30].filter((n) => n <= cap && (d.min === undefined || n >= d.min))
    return base.length > 0 ? base : [Math.max(1, Math.floor(cap))]
  }
  return VIDEO_DURATIONS
}

function contractVideoResolutions(
  contracts?: ReadonlyArray<import('@/lib/operation-contracts').OperationContractSummary>
): readonly string[] {
  const view = contracts?.find((c) => c.operation === 'video.ark.create')
  const r = view?.params?.resolution
  if (r?.enum && r.enum.length > 0) {
    const vals = r.enum.filter((x): x is string => typeof x === 'string')
    if (vals.length > 0) return vals
  }
  return VIDEO_RESOLUTIONS
}

function extractVideoErrorMessage(data: unknown): string | undefined {
  if (!data || typeof data !== 'object') return undefined
  const rec = data as Record<string, unknown>
  if (typeof rec.fail_reason === 'string' && rec.fail_reason) return rec.fail_reason
  if (typeof rec.message === 'string' && rec.message) return rec.message
  const err = rec.error
  if (typeof err === 'string' && err) return err
  if (err && typeof err === 'object' && typeof (err as Record<string, unknown>).message === 'string') {
    return (err as Record<string, unknown>).message as string
  }
  const content = rec.content
  if (content && typeof content === 'object') {
    const ce = (content as Record<string, unknown>).error
    if (typeof ce === 'string' && ce) return ce
  }
  return undefined
}

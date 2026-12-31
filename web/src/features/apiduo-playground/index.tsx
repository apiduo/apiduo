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
import { motion } from 'motion/react'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { LoadingState } from '@/components/loading-state'
import { usePlaygroundOptions } from '@/features/playground/hooks/use-playground-options'
import { usePlaygroundState } from '@/features/playground/hooks/use-playground-state'

import { ChatWorkspace } from './chat/chat-workspace'
import { ModeTabs } from './components/mode-tabs'
import { SpendBadge } from './components/price-strip'
import { RequestDrawer } from './components/request-drawer'
import { useBillingLedger } from './hooks/use-billing-ledger'
import { useMediaHistory } from './hooks/use-media-history'
import { useApiduoSpring } from './hooks/use-motion'
import { filterModels } from './lib/model-kind'
import { buildRequestCurl, type RequestMeta } from './lib/request-meta'
import type { PlaygroundMode, VideoTask } from './types'

import './styles/fluid.css'
import './styles/motion.css'
import { ImageStage } from './v2/image-stage'
import type { StageRun } from './v2/types'
import { VideoTaskPoller, VideoWorkspace } from './video/video-workspace'

const MODE_STORAGE_KEY = 'apiduo_playground_mode'

function readStoredMode(): PlaygroundMode {
  if (typeof window === 'undefined') return 'chat'
  const stored = window.localStorage.getItem(MODE_STORAGE_KEY)
  return stored === 'image' || stored === 'video' ? stored : 'chat'
}

export function ApiduoPlayground() {
  const { t } = useTranslation()
  const [mode, setMode] = useState<PlaygroundMode>(readStoredMode)
  const [expandedBillingKey, setExpandedBillingKey] = useState<string | null>(
    null
  )
  const [drawerKey, setDrawerKey] = useState<string | null>(null)
  const [drawerMeta, setDrawerMeta] = useState<RequestMeta | null>(null)

  const {
    config,
    parameterEnabled,
    messages,
    isLoadingMessages,
    groups,
    updateMessages,
    setModels,
    setGroups,
    updateConfig,
    updateParameterEnabled,
    clearMessages,
  } = usePlaygroundState()

  const ledger = useBillingLedger()

  const [runs, setRuns] = useMediaHistory<StageRun>('image')
  const [tasks, setTasks] = useMediaHistory<VideoTask>('video')
  const patchTask = useCallback(
    (id: string, patch: Partial<VideoTask>) => {
      setTasks((items) =>
        items.map((task) => (task.id === id ? { ...task, ...patch } : task))
      )
    },
    [setTasks]
  )

  const { models, isLoadingModels, isModelsError } = usePlaygroundOptions({
    currentGroup: config.group,
    currentModel: config.model,
    setGroups,
    setModels,
    updateConfig,
  })

  const modelsByMode = useMemo(() => {
    if (!models || !ledger.pricing) return null
    return {
      chat: filterModels(models, ledger.pricing, 'chat'),
      image: filterModels(models, ledger.pricing, 'image'),
      video: filterModels(models, ledger.pricing, 'video'),
    }
  }, [models, ledger.pricing])
  const visibleModels = modelsByMode?.[mode] ?? []
  const modeCounts = modelsByMode && {
    chat: modelsByMode.chat.length,
    image: modelsByMode.image.length,
    video: modelsByMode.video.length,
  }
  const model =
    visibleModels.find((item) => item.value === config.model)?.value ??
    visibleModels[0]?.value ??
    ''
  useEffect(() => {
    if (model && model !== config.model) updateConfig('model', model)
  }, [model, config.model, updateConfig])

  let modelNotice = ''
  if (
    !modelsByMode &&
    ((!ledger.pricing && ledger.pricingLoadFailed) || isModelsError)
  ) {
    modelNotice = t('Failed to load playground models')
  } else if (modelsByMode && visibleModels.length === 0) {
    const emptyLabels = {
      chat: t('No chat models are available in this group.'),
      image: t('No image models are available in this group.'),
      video: t('No video models are available in this group.'),
    }
    modelNotice = emptyLabels[mode]
  }
  const workspaceSpring = useApiduoSpring('settle')

  const handleModeChange = useCallback((next: PlaygroundMode) => {
    setMode(next)
    setExpandedBillingKey(null)
    setDrawerKey(null)
    if (typeof window !== 'undefined') {
      window.localStorage.setItem(MODE_STORAGE_KEY, next)
    }
  }, [])

  const handleToggleBilling = useCallback((key: string) => {
    setExpandedBillingKey((current) => (current === key ? null : key))
  }, [])

  const handleOpenRequest = useCallback((key: string, meta?: RequestMeta) => {
    setDrawerKey(key)
    setDrawerMeta(meta ?? null)
  }, [])

  const handleCopyCurl = useCallback(
    (_key: string, meta?: RequestMeta) => {
      const origin =
        typeof window === 'undefined'
          ? 'https://apiduo.cn'
          : window.location.origin
      const { curl } = buildRequestCurl(meta, mode, config.model, origin)
      void navigator.clipboard
        .writeText(curl)
        .then(
          () => toast.success(t('cURL copied')),
          () => toast.error(t('Copy failed'))
        )
        .catch(() => toast.error(t('Copy failed')))
    },
    [mode, config.model, t]
  )

  return (
    <div className='relative flex size-full min-h-0 flex-col overflow-hidden'>
      {tasks
        .filter(
          (task) =>
            (task.status === 'queued' || task.status === 'running') &&
            (task.pollUrl !== undefined || !task.id.startsWith('vid-local-'))
        )
        .map((task) => (
          <VideoTaskPoller
            key={task.id}
            task={task}
            patchTask={patchTask}
            settle={ledger.settle}
          />
        ))}
      <header className='border-border/60 flex flex-wrap items-center gap-2 border-b px-4 py-2'>
        {/*
          The header no longer repeats any of the three choices. Each workspace
          states them where they are used: image on its chips, chat and video in
          their own composers. The mode switch is the one thing no composer
          owns yet, so it stays here — right-aligned next to the session spend,
          out of the corner where three chips used to sit.
        */}
        {/*
          The switch itself. Without this render ModeTabs was dead code and the
          page had no way to leave the mode stored in localStorage — the other
          two workspaces were unreachable by any means but clearing storage.
        */}
        <ModeTabs
          disabled={isLoadingModels}
          onChange={handleModeChange}
          value={mode}
        />
        <SpendBadge
          className='ml-auto'
          count={ledger.totals.count}
          quota={ledger.totals.quota}
          settled={ledger.totals.settled}
        />
      </header>

      {modelNotice && (
        <p role='status' className='px-4 py-2 text-sm'>
          {modelNotice}
        </p>
      )}
      {!modelsByMode && !modelNotice && (
        <LoadingState inline message={t('Loading...')} className='px-4 py-2' />
      )}
      <motion.div
        animate={{ opacity: 1, y: 0 }}
        className='flex min-h-0 flex-1 flex-col overflow-hidden'
        initial={{ opacity: 0, y: 6 }}
        key={mode}
        transition={workspaceSpring}
      >
        {mode === 'chat' ? (
          <ChatWorkspace
            clearMessages={clearMessages}
            config={model === config.model ? config : { ...config, model }}
            expandedBillingKey={expandedBillingKey}
            groups={groups}
            isLoadingMessages={isLoadingMessages}
            isLoadingModels={isLoadingModels}
            ledger={ledger}
            messages={messages}
            mode={mode}
            modeCounts={modeCounts}
            models={visibleModels}
            onCopyCurl={handleCopyCurl}
            onModeChange={handleModeChange}
            onOpenRequest={handleOpenRequest}
            onToggleBilling={handleToggleBilling}
            parameterEnabled={parameterEnabled}
            updateConfig={updateConfig}
            updateMessages={updateMessages}
            updateParameterEnabled={updateParameterEnabled}
          />
        ) : null}

        {mode === 'image' ? (
          <ImageStage
            runs={runs}
            setRuns={setRuns}
            expandedBillingKey={expandedBillingKey}
            group={config.group}
            ledger={ledger}
            groups={groups}
            mode={mode}
            modeCounts={modeCounts}
            model={model}
            models={visibleModels}
            onCopyCurl={handleCopyCurl}
            onGroupChange={(value) => updateConfig('group', value)}
            onModeChange={handleModeChange}
            onModelChange={(value) => updateConfig('model', value)}
            onOpenRequest={handleOpenRequest}
            onToggleBilling={handleToggleBilling}
          />
        ) : null}

        {mode === 'video' ? (
          <VideoWorkspace
            tasks={tasks}
            setTasks={setTasks}
            patchTask={patchTask}
            expandedBillingKey={expandedBillingKey}
            group={config.group}
            groups={groups}
            ledger={ledger}
            model={model}
            mode={mode}
            modeCounts={modeCounts}
            models={visibleModels}
            onGroupChange={(value) => updateConfig('group', value)}
            onModeChange={handleModeChange}
            onModelChange={(value) => updateConfig('model', value)}
            onCopyCurl={handleCopyCurl}
            onOpenRequest={handleOpenRequest}
            onToggleBilling={handleToggleBilling}
          />
        ) : null}
      </motion.div>

      <RequestDrawer
        billing={drawerKey ? (ledger.billingByKey[drawerKey] ?? null) : null}
        group={config.group}
        meta={drawerMeta}
        mode={mode}
        modelName={config.model}
        onOpenChange={(open) => {
          if (!open) {
            setDrawerKey(null)
            setDrawerMeta(null)
          }
        }}
        open={drawerKey !== null}
      />
    </div>
  )
}

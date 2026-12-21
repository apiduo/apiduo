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
import { useNavigate, useRouter, useSearch } from '@tanstack/react-router'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  CodeBlock,
  CodeBlockCopyButton,
} from '@/components/ai-elements/code-block'
import { CopyButton } from '@/components/copy-button'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useStatus } from '@/hooks/use-status'
import { operationTitle } from '@/lib/operation-contract-labels'
import { translateServerText } from '@/lib/server-error-message'

import {
  sampleAuth,
  validSampleRoute,
  type SampleLanguage,
} from '../lib/api-samples'
import {
  operationBadge,
  operationNotices,
  operationViews,
  operationSample,
  type OperationView,
} from '../lib/operation-docs'
import { modelDetailsSearchSchema } from '../lib/search-params'
import type { PricingModel } from '../types'
import { OperationParameters } from './operation-parameters'

const languages = {
  curl: 'cURL',
  python: 'Python',
  javascript: 'JavaScript',
  typescript: 'TypeScript',
}

function OperationSamples(props: {
  view?: OperationView
  stream: boolean
  language: SampleLanguage
  onLanguageChange: (language: SampleLanguage) => void
}) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const { view, stream, language } = props
  const data = status?.data as Record<string, unknown> | undefined
  const root = status as Record<string, unknown> | null
  const candidate =
    root?.server_address ??
    root?.serverAddress ??
    data?.server_address ??
    data?.serverAddress
  const origin =
    typeof window === 'undefined'
      ? 'https://api.example.com'
      : window.location.origin
  const baseUrl =
    typeof candidate === 'string' && candidate ? candidate : origin
  const code = operationSample(language, { baseUrl, view, stream })
  return (
    <section className='grid min-w-0 gap-3'>
      <h3 className='font-semibold'>{t('Code samples')}</h3>
      {code ? (
        <>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Set NEW_API_KEY to your gateway API key before running the example.'
            )}
          </p>
          <Tabs
            value={language}
            onValueChange={(value) =>
              props.onLanguageChange(value as SampleLanguage)
            }
          >
            <TabsList
              className='max-w-full flex-wrap group-data-horizontal/tabs:h-auto'
              aria-label={t('Code samples')}
            >
              {Object.entries(languages).map(([value, name]) => (
                <TabsTrigger
                  key={value}
                  value={value}
                  className='h-7 px-2 text-xs'
                >
                  {name}
                </TabsTrigger>
              ))}
            </TabsList>
            <TabsContent value={language}>
              <CodeBlock
                code={code}
                language={language === 'curl' ? 'bash' : language}
              >
                <CodeBlockCopyButton />
              </CodeBlock>
            </TabsContent>
          </Tabs>
        </>
      ) : (
        <p className='text-muted-foreground'>
          {t('No example is available to copy.')}
        </p>
      )}
    </section>
  )
}

function OperationDocument(props: {
  view?: OperationView
  language: SampleLanguage
  onLanguageChange: (language: SampleLanguage) => void
}) {
  const { t } = useTranslation()
  const { view } = props
  const [stream, setStream] = useState(false)
  const route = stream && view?.stream_operation ? view.stream_operation : view
  const poll = view?.async && view.async_operation?.poll
  const auth = sampleAuth(view?.endpoint_type)
  return (
    <div className='grid min-w-0 gap-5 text-sm'>
      {view && route ? (
        <section className='grid gap-2'>
          <div className='bg-muted/40 flex flex-wrap items-center gap-2 rounded-lg border px-3 py-2'>
            <Badge>{route.method}</Badge>
            <code className='min-w-0 flex-1 break-all'>{route.path}</code>
            <CopyButton
              value={route.path}
              disabled={!validSampleRoute(route)}
              tooltip={t('Copy path')}
            />
          </div>
          <div className='flex flex-wrap items-center gap-2 text-xs'>
            <Badge variant='outline'>{operationBadge(view, t)}</Badge>
            <span>{translateServerText(t, view.title)}</span>
            <span className='text-muted-foreground'>
              {view.async && t('Submit and poll for results')}
              {!view.async && !stream && t('Synchronous')}
            </span>
            {view.canStream && (
              <Label className='ms-auto text-xs'>
                <Switch
                  checked={stream}
                  onCheckedChange={setStream}
                  aria-label={t('Streaming')}
                />
                {t('Streaming')}
              </Label>
            )}
          </div>
          {!validSampleRoute(route) && (
            <p>{t('The endpoint has not been confirmed.')}</p>
          )}
          {operationNotices(view, t).map((notice) => (
            <Alert key={notice} role='note'>
              <AlertDescription>{notice}</AlertDescription>
            </Alert>
          ))}
        </section>
      ) : (
        <Alert role='note'>
          <AlertDescription>
            {t('The endpoint has not been confirmed.')}
          </AlertDescription>
        </Alert>
      )}
      <section className='grid gap-2'>
        <h3 className='font-semibold'>{t('Authentication')}</h3>
        <code>
          {auth.keyHeader}: {auth.prefix}$NEW_API_KEY
        </code>
        {auth.version && <code>anthropic-version: {auth.version}</code>}
        {!view && (
          <p>
            {t('Anthropic uses x-api-key. Gemini also accepts x-goog-api-key.')}
          </p>
        )}
        <p className='text-muted-foreground text-xs'>
          {t(
            'Generate tokens from the Tokens page; you can scope them to specific models, groups, IPs, and rate-limits.'
          )}
        </p>
      </section>
      <OperationParameters view={view} />
      <OperationSamples {...props} stream={stream} />
      {poll && (
        <section className='grid gap-2'>
          <h3 className='font-semibold'>{t('Poll for results')}</h3>
          <code className='break-all'>
            {poll.method} {poll.path}
          </code>
        </section>
      )}
      <section className='grid gap-2'>
        <h3 className='font-semibold'>{t('Rate limits')}</h3>
        <p className='text-muted-foreground'>
          {t(
            'The gateway sets rate limits based on your group and token policy. To find your limits, check your group settings in the console or contact your administrator.'
          )}
        </p>
      </section>
    </div>
  )
}

export function OperationApi({ model }: { model: PricingModel }) {
  const { t } = useTranslation()
  const rawSearch = useSearch({ strict: false })
  const search = useMemo(
    () => ({ ...rawSearch, ...modelDetailsSearchSchema.parse(rawSearch) }),
    [rawSearch]
  )
  const navigate = useNavigate()
  const router = useRouter()
  const [language, setLanguage] = useState<SampleLanguage>(() => {
    // Selecting an operation in the drawer opens the standalone details route.
    const state: unknown = router.state.location.state
    if (state && typeof state === 'object' && 'sampleLanguage' in state) {
      const saved = (state as { sampleLanguage?: unknown }).sampleLanguage
      const options = Object.keys(languages) as SampleLanguage[]
      return options.find((value) => value === saved) ?? 'curl'
    }
    return 'curl'
  })
  const views = operationViews(model)
  const active =
    views.find((view) => view.operation === search.operation) ?? views[0]
  const operation = active?.operation
  const modelId = model.model_name

  useEffect(() => {
    // Opening the API tab inside the list drawer must not navigate away.
    if (search.tab !== 'api' || search.operation === operation) return
    void navigate({
      to: '/pricing/$modelId',
      params: { modelId },
      search: { ...search, tab: 'api', operation },
      replace: true,
    })
  }, [search, operation, modelId, navigate])

  const content = (
    <OperationDocument
      key={`${modelId}/${operation}`}
      view={active}
      language={language}
      onLanguageChange={setLanguage}
    />
  )
  if (!active) return content
  const destination = {
    to: '/pricing/$modelId' as const,
    params: { modelId },
    search: { ...search, tab: 'api' as const, operation },
  }
  const shareUrl = new URL(
    router.buildLocation(destination).href,
    typeof window === 'undefined'
      ? 'https://api.example.com'
      : window.location.origin
  )
  return (
    <Tabs
      value={operation}
      onValueChange={(value) =>
        void navigate({
          ...destination,
          search: { ...destination.search, operation: value },
          state: (previous) => ({ ...previous, sampleLanguage: language }),
          replace: true,
        })
      }
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <TabsList
          className='max-w-full flex-wrap group-data-horizontal/tabs:h-auto'
          aria-label={t('API operations')}
        >
          {views.map((view) => (
            <TabsTrigger
              key={view.operation}
              value={view.operation}
              className='h-8 px-3'
            >
              {operationTitle(view.operation, t)}
            </TabsTrigger>
          ))}
        </TabsList>
        <CopyButton
          value={shareUrl.href}
          size='sm'
          aria-label={t('Copy operation link')}
        >
          {t('Copy operation link')}
        </CopyButton>
      </div>
      <TabsContent value={operation}>{content}</TabsContent>
    </Tabs>
  )
}

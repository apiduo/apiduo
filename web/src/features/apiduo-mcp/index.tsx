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
import { useMutation, useQuery } from '@tanstack/react-query'
import { ChevronDown } from 'lucide-react'
import { nanoid } from 'nanoid'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CopyButton } from '@/components/copy-button'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'

import { createMcpToken, getTokenKey, isUsable, listTokens } from './api'
import { CLIENTS, jsonTemplate, Mark, MCP_PATH, TOKEN_SLOT } from './clients'
import { TokenPicker } from './components/token-picker'

import './mcp.css'

/** Single pass so a key's quotes are never re-matched as a value. */
function highlightJson(src: string) {
  const out: React.ReactNode[] = []
  const re = /("(?:\\.|[^"\\])*")(\s*:)?|[{}]/g
  let last = 0
  let match: RegExpExecArray | null
  let i = 0
  while ((match = re.exec(src))) {
    if (match.index > last) out.push(src.slice(last, match.index))
    if (match[0] === '{' || match[0] === '}') {
      out.push(
        <span key={i++} className='text-muted-foreground'>
          {match[0]}
        </span>
      )
    } else if (match[2]) {
      out.push(
        <span key={i++}>
          <span className='text-violet-600 dark:text-violet-400'>
            {match[1]}
          </span>
          <span className='text-muted-foreground'>{match[2]}</span>
        </span>
      )
    } else {
      out.push(
        <span key={i++} className='text-emerald-700 dark:text-emerald-400'>
          {match[1]}
        </span>
      )
    }
    last = re.lastIndex
  }
  out.push(src.slice(last))
  return out
}

export function ApiduoMcp({ clientId }: { clientId?: string }) {
  const { t } = useTranslation()
  const [selectedId, setSelectedId] = useState<number | null>()

  const tokensQuery = useQuery({
    queryKey: ['apiduo-mcp-tokens'],
    queryFn: listTokens,
    staleTime: 60_000,
  })

  const tokens = tokensQuery.data ?? []
  const defaultId = (tokens.find(isUsable) ?? tokens[0])?.id
  // Until the user picks one, the first usable token is selected as soon as
  // the list arrives. Adjusted during render so no downstream query ever runs
  // with `undefined` once a default exists.
  if (selectedId === undefined && defaultId != null) setSelectedId(defaultId)
  const selected = tokens.find((token) => token.id === selectedId) ?? null

  const keyQuery = useQuery({
    queryKey: ['apiduo-mcp-key', selectedId],
    queryFn: () => getTokenKey(selectedId as number),
    enabled: selectedId != null,
    staleTime: 5 * 60_000,
    retry: 0,
    meta: { errorPage: false, errorToast: false },
  })

  const createMutation = useMutation({
    mutationFn: createMcpToken,
    onSuccess: async (id, name) => {
      setSelectedId(id ?? selectedId ?? null)
      const fresh = await tokensQuery.refetch()
      // Older gateways omit the ID. Match this request's unique name in the refreshed list.
      if (id == null && fresh.isSuccess) {
        const matches = fresh.data.filter((token) => token.name === name)
        if (matches.length === 1) setSelectedId(matches[0].id)
      }
      toast.success(t('Token created'))
    },
    onError: (error) => handleServerError(error, t('Could not create a token')),
  })

  const client = CLIENTS.find((item) => item.id === clientId) ?? CLIENTS[0]
  const noteNeedsKey = client.note.includes(TOKEN_SLOT)
  const mcpUrl = `${window.location.origin}${MCP_PATH}`
  const plainKey = keyQuery.isSuccess ? keyQuery.data : ''

  const fill = (value: string) =>
    value.split('{url}').join(mcpUrl).split(TOKEN_SLOT).join(plainKey)

  const json = client.json ? jsonTemplate(client.json, mcpUrl) : ''

  /**
   * 把值里的令牌占位符换成真正的选择器 —— 令牌就长在它被使用的那一行里，
   * 不再单独占一行。复制仍然取整行文本，所以拿到的永远是完整值。
   */
  const renderValue = (value: string) => {
    const at = value.indexOf(TOKEN_SLOT)
    if (at < 0) return fill(value)
    // 一条值里最多一个占位符；真有两个也只把第一个换成选择器，剩下的按纯文本填。
    const tail = value.slice(at + TOKEN_SLOT.length)
    return (
      <>
        {fill(value.slice(0, at))}
        <TokenPicker
          tokens={tokens}
          selected={selected}
          disabled={tokensQuery.isPending}
          creating={createMutation.isPending}
          onSelect={setSelectedId}
          onCreate={() =>
            createMutation.mutate(
              `MCP ${new Date().toLocaleDateString()} ${nanoid(8)}`
            )
          }
        />
        {fill(tail)}
      </>
    )
  }

  const rowsText = client.rows
    .map((row) => `${row.label}: ${row.value}`)
    .join('\n')
  const copyButton = (template: string, label: string, wide = false) => {
    const className = cn(
      'apiduo-mcp-press h-[26px] rounded-md text-[11.5px]',
      wide ? 'min-w-[86px]' : 'w-[26px]'
    )
    const needsKey = !plainKey && template.includes(TOKEN_SLOT)
    return (
      <CopyButton
        disabled={needsKey}
        value={needsKey ? '' : fill(template)}
        aria-label={label}
        className={className}
        size='sm'
        variant='outline'
        iconClassName='size-3.5'
      >
        {wide && label}
      </CopyButton>
    )
  }

  return (
    <SectionPageLayout>
      <SectionPageLayout.Content>
        <div className='apiduo-mcp w-full px-2 pt-4 pb-12'>
          <h2 className='text-[20px] font-bold tracking-tight'>
            {t('MCP access')}
          </h2>
          <p className='apiduo-mcp-rise-soft text-muted-foreground mt-1.5 text-sm'>
            {t(
              'Pick a client, then drop the fields below into its MCP settings. The token sits in the Authorization header itself — click it to switch. Clients that read a config file keep theirs under the JSON block.'
            )}
          </p>

          <section className='apiduo-mcp-rise-soft border-border bg-card rounded-[13px] border shadow-[0_1px_2px_rgba(20,20,25,0.025),0_8px_24px_-20px_rgba(20,20,25,0.18)]'>
            <div className='border-border bg-muted/30 flex items-center gap-2.5 rounded-t-xl border-b px-3.5 py-2.5 max-sm:flex-wrap'>
              <span className='bg-primary/10 text-primary flex size-[22px] shrink-0 items-center justify-center rounded-md'>
                <span className='block size-3.5 [&>svg]:size-full'>
                  <Mark id={client.id} className='size-full' />
                </span>
              </span>
              <h2 className='shrink-0 text-[13.5px] font-semibold whitespace-nowrap'>
                {client.name}
              </h2>
              <span className='text-muted-foreground min-w-0 truncate text-[11.5px] max-sm:order-3 max-sm:basis-full max-sm:overflow-visible max-sm:whitespace-normal'>
                {client.where}
              </span>
              <span className='ml-auto shrink-0'>
                {copyButton(rowsText, t('Copy all'), true)}
              </span>
            </div>

            <div className='apiduo-mcp-stagger grid gap-x-6 xl:grid-cols-2'>
              {client.rows.map((row, index) => (
                <div
                  key={`${client.id}-${row.label}`}
                  style={{ '--apiduo-row-index': index } as React.CSSProperties}
                  className='apiduo-mcp-row border-border grid grid-cols-[16px_100px_minmax(0,1fr)_44px] items-center gap-2 border-b px-2.5 py-2 pl-3.5 last:border-b-0 max-sm:grid-cols-[14px_minmax(0,1fr)_34px] max-sm:gap-x-2.5 max-sm:gap-y-0.5'
                >
                  <span className='text-muted-foreground/70 flex items-center justify-center'>
                    <FieldIcon label={row.label} />
                  </span>
                  <span className='text-muted-foreground truncate text-[12.5px] max-sm:col-start-2 max-sm:text-[11.5px]'>
                    {row.label}
                  </span>
                  <span className='text-foreground font-mono text-[12.2px] leading-relaxed [overflow-wrap:anywhere] max-sm:col-start-2 max-sm:text-[12.5px]'>
                    {renderValue(row.value)}
                  </span>
                  <span className='justify-self-end max-sm:col-start-3 max-sm:row-span-2 max-sm:row-start-1 max-sm:self-center'>
                    {copyButton(`${row.label}: ${row.value}`, t('Copy'), false)}
                  </span>
                </div>
              ))}
            </div>

            {selectedId != null && !plainKey && (
              <div
                role='status'
                className='text-muted-foreground flex items-center gap-2 px-3.5 py-2 text-xs'
              >
                {keyQuery.isFetching ? (
                  t('Loading...')
                ) : (
                  <>
                    {t('Failed to read token key')}
                    <Button
                      size='xs'
                      variant='outline'
                      onClick={() => void keyQuery.refetch()}
                    >
                      {t('Retry')}
                    </Button>
                  </>
                )}
              </div>
            )}
            {!noteNeedsKey && (
              <p className='border-border bg-muted/20 text-muted-foreground rounded-b-xl border-t px-3.5 py-2.5 text-xs leading-relaxed'>
                {client.note}
              </p>
            )}
          </section>

          <div className='mt-4 grid gap-3 xl:grid-cols-[repeat(auto-fit,minmax(300px,1fr))]'>
            {client.json && (
              <details className='apiduo-mcp-rise apiduo-mcp-reveal border-border bg-card rounded-[13px] border shadow-[0_1px_2px_rgba(20,20,25,0.025),0_8px_24px_-20px_rgba(20,20,25,0.18)]'>
                <summary className='text-foreground hover:bg-muted/30 flex cursor-pointer list-none items-center gap-2.5 rounded-t-xl px-3.5 py-2.5 text-[13px] font-semibold marker:content-none'>
                  <ChevronDown className='apiduo-mcp-chev text-muted-foreground size-3.5 shrink-0' />
                  {t('Use a config file (JSON)')}
                  <span
                    className='text-muted-foreground ml-auto font-mono text-[11px] font-normal'
                    onClick={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                    }}
                  >
                    {client.file}
                  </span>
                  <span
                    className='shrink-0'
                    onClick={(e) => {
                      e.preventDefault()
                      e.stopPropagation()
                    }}
                  >
                    {copyButton(json, t('Copy'))}
                  </span>
                </summary>
                <div className='border-border bg-muted/20 border-t px-3 py-2.5'>
                  <pre className='overflow-x-auto font-mono text-[11.8px] leading-relaxed'>
                    {plainKey && highlightJson(fill(json))}
                  </pre>
                </div>
              </details>
            )}

            <details className='apiduo-mcp-rise apiduo-mcp-reveal border-border bg-card rounded-[13px] border shadow-[0_1px_2px_rgba(20,20,25,0.025),0_8px_24px_-20px_rgba(20,20,25,0.18)]'>
              <summary className='text-foreground hover:bg-muted/30 flex cursor-pointer list-none items-center gap-2.5 rounded-t-xl px-3.5 py-2.5 text-[13px] font-semibold marker:content-none'>
                <ChevronDown className='apiduo-mcp-chev text-muted-foreground size-3.5 shrink-0' />
                {t('Verify and troubleshoot')}
              </summary>
              <div className='border-border text-muted-foreground space-y-1.5 border-t px-3.5 py-3 text-[12.8px] leading-relaxed'>
                {noteNeedsKey && plainKey && <p>{fill(client.note)}</p>}
                <p>
                  {t(
                    'Confirm the token and network first; four tool names should come back:'
                  )}
                </p>
                <pre className='border-border bg-muted/20 overflow-x-auto rounded-lg border px-3 py-2 font-mono text-[11.4px]'>
                  {plainKey &&
                    `curl -s ${mcpUrl} \\
  -H "Authorization: Bearer ${plainKey}" \\
  -H "Content-Type: application/json" \\
  -H "Accept: application/json, text/event-stream" \\
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`}
                </pre>
                <p>
                  <b className='text-foreground'>401</b>{' '}
                  {t(
                    '— the token is missing or dead. Check the space after Bearer.'
                  )}
                </p>
                <p>
                  <b className='text-foreground'>400 Accept</b>{' '}
                  {t(
                    '— the caller sent no Accept header. curl sends */* by default so it passes; ' +
                      'other tools must set Accept: application/json, text/event-stream.'
                  )}
                </p>
                <p>
                  <b className='text-foreground'>{t('Hangs forever')}</b>{' '}
                  {t(
                    '— it is an old SSE client: it GETs /mcp, gets 405 and retries. This server only takes POST with Accept: application/json, text/event-stream; switch the transport to Streamable HTTP, or bridge it with mcp-remote.'
                  )}
                </p>
                <p>
                  <b className='text-foreground'>
                    {t('Tools show but calls fail')}
                  </b>{' '}
                  {t(
                    '— the error text comes back verbatim. Most often: no enabled model in the capability registry (models.list returns 0), no quota or a model allowlist on the token, or a parameter outside what the model declares — that one is rejected locally and never billed.'
                  )}
                </p>
              </div>
            </details>

            <details className='apiduo-mcp-rise apiduo-mcp-reveal border-border bg-card rounded-[13px] border shadow-[0_1px_2px_rgba(20,20,25,0.025),0_8px_24px_-20px_rgba(20,20,25,0.18)]'>
              <summary className='text-foreground hover:bg-muted/30 flex cursor-pointer list-none items-center gap-2.5 rounded-t-xl px-3.5 py-2.5 text-[13px] font-semibold marker:content-none'>
                <ChevronDown className='apiduo-mcp-chev text-muted-foreground size-3.5 shrink-0' />
                {t('Four tools')}
              </summary>
              <div className='divide-border border-border text-muted-foreground divide-y border-t text-[12.8px]'>
                <p className='px-3.5 py-2'>
                  <code className='bg-muted rounded px-1 py-0.5 font-mono text-[11.5px]'>
                    models.list
                  </code>{' '}
                  {t('— available models and their parameter constraints')}
                </p>
                <p className='px-3.5 py-2'>
                  <code className='bg-muted rounded px-1 py-0.5 font-mono text-[11.5px]'>
                    image.generate
                  </code>{' '}
                  {t(
                    '— generate images with reference images, aspect ratio and resolution'
                  )}
                </p>
                <p className='px-3.5 py-2'>
                  <code className='bg-muted rounded px-1 py-0.5 font-mono text-[11.5px]'>
                    video.generate
                  </code>{' '}
                  {t('— submit a video job and get a task_id immediately')}
                </p>
                <p className='px-3.5 py-2'>
                  <code className='bg-muted rounded px-1 py-0.5 font-mono text-[11.5px]'>
                    task.get
                  </code>{' '}
                  {t('— poll a job status and its artifact URLs')}
                </p>
              </div>
            </details>
          </div>

          <p className='apiduo-mcp-rise text-muted-foreground mt-8 flex flex-wrap items-center justify-center gap-x-2 gap-y-1 text-[11.5px]'>
            <span className='apiduo-mcp-breathe inline-block size-1.5 rounded-full bg-emerald-500' />
            <span>Streamable HTTP</span>
            <span className='text-border'>·</span>
            <code className='font-mono'>{mcpUrl}</code>
            <span className='text-border'>·</span>
            <span>{t('Only generation calls are billed')}</span>
          </p>
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

const FIELD_PATHS: Record<string, React.ReactNode> = {
  tag: (
    <>
      <path d='M11.7 3.7H19a1.3 1.3 0 0 1 1.3 1.3v7.3L12 20.6a1.8 1.8 0 0 1-2.5 0L3.4 14.5a1.8 1.8 0 0 1 0-2.5z' />
      <circle cx='16.2' cy='7.9' r='1.3' />
    </>
  ),
  plug: (
    <>
      <path d='M9 3.4v4.8M15 3.4v4.8' />
      <path d='M6.2 8.2h11.6v2.6a5.8 5.8 0 0 1-11.6 0z' />
      <path d='M12 16.6v4' />
    </>
  ),
  globe: (
    <>
      <circle cx='12' cy='12' r='8.2' />
      <path d='M3.8 12h16.4' />
      <path d='M12 3.8c2.1 2.3 3.2 5.1 3.2 8.2s-1.1 5.9-3.2 8.2c-2.1-2.3-3.2-5.1-3.2-8.2S9.9 6.1 12 3.8z' />
    </>
  ),
  shield: (
    <>
      <path d='M12 3.4 19 6v5.5c0 4.2-2.8 7.5-7 9.1-4.2-1.6-7-4.9-7-9.1V6z' />
      <path d='M9.3 12.1l2 2 3.5-3.7' />
    </>
  ),
  term: (
    <>
      <path d='M4.4 7.2 9 12l-4.6 4.8' />
      <path d='M12.4 16.8h7.2' />
    </>
  ),
  sliders: (
    <>
      <path d='M4 8.3h8M16.6 8.3H20M4 15.7h3.4M11.8 15.7H20' />
      <circle cx='14.4' cy='8.3' r='2.1' />
      <circle cx='9.6' cy='15.7' r='2.1' />
    </>
  ),
}

/** Order matters: the first pattern that matches wins. */
const FIELD_MATCHERS: Array<[RegExp, string]> = [
  [/命令/, 'term'],
  [/参数/, 'sliders'],
  [/头|header/i, 'shield'],
  [/url|地址/i, 'globe'],
  [/类型/, 'plug'],
]

function FieldIcon({ label }: { label: string }) {
  const pick = FIELD_MATCHERS.find(([re]) => re.test(label))?.[1] ?? 'tag'
  return (
    <svg
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth={1.7}
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
      className='size-3.5'
    >
      {FIELD_PATHS[pick]}
    </svg>
  )
}

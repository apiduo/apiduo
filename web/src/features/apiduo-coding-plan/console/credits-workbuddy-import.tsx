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
import { useMemo, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, ExternalLink, Rocket } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { copyToClipboard } from '@/lib/copy-to-clipboard'

import {
  CODING_PLAN_STATUS_QUERY_KEY,
  CODING_PLAN_TOKENS_QUERY_KEY,
  createCodingPlanToken,
  getCodingPlanTokens,
} from '../api'
import { useCodingPublicOrigin } from '../lib/surface'
import { useCurrentSiteContext } from '../lib/site-context'
import type { CodingPlanCurrentSubscription } from '../types'

/**
 * WorkBuddy one-click import card for credits sites.
 *
 * Builds an authoritative models.json payload with credits labels on the server
 * OR from the site's published model contract, injects the freshly minted
 * plaintext sk-coding token directly (server only stores hashes), and embeds
 * the compact JSON into the wb-models deep link prompt. This avoids depending on
 * dashboard auth for sk-coding tokens (which are rejected by dashboard UserAuth).
 */
export function CreditsWorkBuddyImport(props: {
  subscriptions: CodingPlanCurrentSubscription[]
  neon?: boolean
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const site = useCurrentSiteContext()
  const publicOrigin = useCodingPublicOrigin()
  const [busy, setBusy] = useState(false)
  const [lastPrompt, setLastPrompt] = useState('')
  const [lastLink, setLastLink] = useState('')
  const [importKeyName, setImportKeyName] = useState<string | null>(null)
  const [previewModels, setPreviewModels] = useState<Array<{ id: string; credits: string }>>([])

  const tokensQuery = useQuery({
    queryKey: CODING_PLAN_TOKENS_QUERY_KEY,
    queryFn: getCodingPlanTokens,
  })

  const activeSub = props.subscriptions[0]
  const activeTokens = useMemo(
    () =>
      (tokensQuery.data ?? []).filter(
        (tk) =>
          tk.status === 'active' &&
          (!activeSub || tk.user_subscription_id === activeSub.user_subscription_id)
      ),
    [tokensQuery.data, activeSub]
  )

  const buildDeepLinkForKey = (plaintextKey: string, sub?: CodingPlanCurrentSubscription) => {
    const base = (site?.public_origin || publicOrigin || window.location.origin).replace(/\/+$/, '')
    const baseUrl = `${base}/v1`
    const models = (site?.models ?? []).slice(0, 16).map((m) => ({
      id: m.public_id,
      name: m.public_id,
      url: baseUrl,
      apiKey: plaintextKey,
      credits: m.credits_label || `${(m.multiple || 1).toFixed(2)}x`,
      supportsToolCall: true,
      supportsReasoning: true,
      useCustomProtocol: false,
    }))
    if (models.length === 0) {
      // fallback minimal entries from sub coding_models
      const names = (sub?.coding_models ?? []).slice(0, 12)
      for (const id of names) {
        models.push({
          id,
          name: id,
          url: baseUrl,
          apiKey: plaintextKey,
          credits: '1.00x',
          supportsToolCall: true,
          supportsReasoning: true,
          useCustomProtocol: false,
        })
      }
    }

    // Compact JSON keeps encoded prompt well below 8000 chars
    const compact = JSON.stringify(models)
    const prompt = [
      '用 wb-models 技能把以下模型导入本机 WorkBuddy（~/.workbuddy/models.json）。',
      '先执行 --stdin --check 预演，再正式 --stdin 导入（同名保留既有配置或按提示确认），最后用 verify.py 回读核对。',
      '严格保留每个模型对象里的 credits 字段（它是模型列表显示的倍率标签），不要自行修改或删除。',
      '模型数组 JSON：',
      compact,
    ].join('\n')

    // Build workbuddy:// deep link directly (within 16384 char limit)
    const url = `workbuddy://task?action=start&skills=wb-models&model=default&permissionMode=default&prompt=${encodeURIComponent(prompt)}`
    return { prompt, url, preview: models.map((m) => ({ id: m.id, credits: m.credits })) }
  }

  const handleImport = async () => {
    if (!activeSub) {
      toast.error(t('Please subscribe to a plan before importing models'))
      return
    }
    setBusy(true)
    try {
      // Create a fresh dedicated token for WorkBuddy so plaintext is available
      const created = await createCodingPlanToken({
        name: `workbuddy-${new Date().toISOString().slice(5, 16).replaceAll(/[-:T]/g, '')}`,
        subscription_id: activeSub.user_subscription_id,
      })
      if (!created?.plaintext) {
        throw new Error(t('Failed to retrieve token plaintext'))
      }
      const built = buildDeepLinkForKey(created.plaintext, activeSub)
      setLastPrompt(built.prompt)
      setLastLink(built.url)
      setPreviewModels(built.preview)
      setImportKeyName(created.name)
      void queryClient.invalidateQueries({ queryKey: CODING_PLAN_TOKENS_QUERY_KEY })
      void queryClient.invalidateQueries({ queryKey: CODING_PLAN_STATUS_QUERY_KEY })

      // Trigger protocol handoff (no navigation away)
      window.location.href = built.url
      toast.success(t('Dedicated token created and WorkBuddy launch triggered'))
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t('Failed to create token'))
    } finally {
      setBusy(false)
    }
  }

  const handleUseExistingTokenNote = () => {
    toast.info(t('For security, existing tokens cannot be retrieved. Import creates a fresh dedicated key.'))
  }

  const cardStyle: React.CSSProperties = site?.brand.primary_color
    ? ({ ['--primary' as string]: site.brand.primary_color } as React.CSSProperties)
    : {}

  return (
    <div className='cs-panel mb-4' style={cardStyle} data-testid='credits-wb-import-card'>
      <div className='flex flex-wrap items-center justify-between gap-4 p-4'>
        <div>
          <div className='flex items-center gap-2 font-semibold'>
            <Rocket className='h-4 w-4' />
            {t('One-click import into WorkBuddy')}
          </div>
          <p className='text-muted-foreground mt-1 text-xs'>
            {t(
              'Creates a dedicated key bound to this plan and writes models with x multiplier labels into WorkBuddy.'
            )}
          </p>
          {activeTokens.length > 0 ? (
            <button
              type='button'
              className='mt-1 text-[11px] underline opacity-70'
              onClick={handleUseExistingTokenNote}
            >
              {activeTokens.length} {t('active keys already exist (why a new key?)')}
            </button>
          ) : null}
        </div>
        <Button type='button' onClick={() => void handleImport()} disabled={busy || !activeSub}>
          {busy ? t('Preparing...') : t('Import into WorkBuddy')}
        </Button>
      </div>

      {lastLink ? (
        <div className='border-t px-4 py-3 text-xs'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <span>
              {t('Key')} <b className='font-mono'>{importKeyName}</b> ·{' '}
              {previewModels.length} {t('models ready with credits labels')}
            </span>
            <div className='flex gap-2'>
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => {
                  void copyToClipboard(lastPrompt)
                  toast.success(t('Prompt copied'))
                }}
              >
                <Copy className='mr-1 h-3 w-3' /> {t('Copy prompt')}
              </Button>
              <a href={lastLink} className='inline-flex items-center gap-1 rounded-md border px-2.5 py-1.5'>
                <ExternalLink className='h-3 w-3' /> {t('Open WorkBuddy again')}
              </a>
            </div>
          </div>
          <div className='mt-2 flex flex-wrap gap-1.5'>
            {previewModels.slice(0, 10).map((m) => (
              <span key={m.id} className='bg-muted rounded px-2 py-0.5 font-mono text-[11px]'>
                {m.id} <b className='ml-1'>{m.credits}</b>
              </span>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  )
}

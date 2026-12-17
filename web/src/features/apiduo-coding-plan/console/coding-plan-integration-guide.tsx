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
import {
  Check,
  Copy,
  Sparkles,
  SquareTerminal,
  Terminal,
  type LucideIcon,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { copyToClipboard } from '@/lib/copy-to-clipboard'

import { useCodingPublicOrigin } from '../lib/surface'

const SUPPORTED_PATHS = [
  '/v1/messages',
  '/v1/responses',
  '/v1/chat/completions',
]

function ClientCommandCard(props: {
  icon: LucideIcon
  name: string
  command: string
  note: string
}) {
  const { t } = useTranslation()
  const Icon = props.icon
  const [copied, setCopied] = useState(false)

  const handleCopy = async () => {
    const ok = await copyToClipboard(props.command)
    if (!ok) {
      toast.error(t('Copy failed'))
      return
    }
    setCopied(true)
    toast.success(t('Copied to clipboard'))
    window.setTimeout(() => setCopied(false), 2000)
  }

  return (
    <div className='cs-client'>
      <div className='cs-client-name'>
        <span className='cs-client-icon'>
          <Icon className='size-3.5' aria-hidden />
        </span>
        {props.name}
      </div>
      <div className='cs-codebox'>
        <code>{props.command}</code>
        <Button
          type='button'
          size='icon'
          variant='outline'
          className='cs-btn-ghost size-8 shrink-0'
          aria-label={t('Copy')}
          onClick={() => void handleCopy()}
        >
          {copied ? (
            <Check className='size-3.5' aria-hidden />
          ) : (
            <Copy className='size-3.5' aria-hidden />
          )}
        </Button>
      </div>
      <p className='text-muted-foreground text-[11.5px]'>{props.note}</p>
    </div>
  )
}

/** 接入指南：Base URL、两种客户端的可复制命令、支持的协议路径。 */
export function CodingPlanIntegrationCard(props: { displayName: string }) {
  const { t } = useTranslation()
  const publicOrigin = useCodingPublicOrigin()
  const baseUrl = `${publicOrigin.replace(/\/+$/, '')}/v1`

  return (
    <section className='cs-panel'>
      <div className='cs-panel-head'>
        <div className='space-y-1'>
          <div className='cs-panel-title'>
            <span className='cs-panel-title-icon'>
              <Terminal className='size-4' aria-hidden />
            </span>
            {t('{{name}} integration guide', { name: props.displayName })}
          </div>
          <div className='cs-panel-desc'>
            {t('Use the {{name}} token to connect your client.', {
              name: props.displayName,
            })}
          </div>
        </div>
      </div>
      <div className='cs-panel-body'>
        <div className='cs-guide'>
          <div className='cs-guide-url'>
            <div className='min-w-0'>
              <div className='cs-tags-label'>{t('Base URL')}</div>
              <code className='block truncate'>{baseUrl}</code>
            </div>
            <Button
              type='button'
              size='sm'
              variant='outline'
              className='cs-btn-glow'
              onClick={() => void copyToClipboard(baseUrl)}
            >
              <Copy className='size-3.5' aria-hidden />
              {t('Copy Base URL')}
            </Button>
          </div>

          <div className='cs-guide-grid'>
            <ClientCommandCard
              icon={Sparkles}
              name={t('Claude Code')}
              command={`ANTHROPIC_BASE_URL=${baseUrl}`}
              note={t('Example; follow your client version documentation.')}
            />
            <ClientCommandCard
              icon={SquareTerminal}
              name={t('Codex CLI')}
              command={`OPENAI_BASE_URL=${baseUrl}`}
              note={t('Example; follow your client version documentation.')}
            />
          </div>

          <div className='cs-guide-paths'>
            <div className='cs-guide-paths-label'>
              {t('Supported paths')}
            </div>
            <div className='cs-tags'>
              {SUPPORTED_PATHS.map((path) => (
                <code key={path} className='cs-tag'>
                  {path}
                </code>
              ))}
            </div>
          </div>

          <p className='text-muted-foreground text-xs'>
            {t(
              'Use a {{name}} token with the sk-coding- prefix. The plaintext token is shown only once when created; see the token card below.',
              { name: props.displayName }
            )}
          </p>
        </div>
      </div>
    </section>
  )
}

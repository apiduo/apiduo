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
import type { ReactNode } from 'react'
import {
  Bot,
  Briefcase,
  FileText,
  Globe,
  Link as LinkIcon,
  Mail,
  Shield,
  ShieldAlert,
  Users,
  Zap,
  Layers,
} from 'lucide-react'

// 品牌徽标色只用于第三方渠道官方识别色（微信绿 #07C160 等），不随主题变化。
export function BrandBadge({
  kind,
  size = 'md',
}: {
  kind?: string
  size?: 'sm' | 'md'
}) {
  const dim = size === 'sm' ? 'size-8 rounded-lg text-xs' : 'size-10 rounded-xl text-sm'
  const iconDim = size === 'sm' ? 'size-4' : 'size-5'

  const wrap = (bg: string, content: ReactNode) => (
    <span
      className={`inline-flex shrink-0 items-center justify-center text-white ${dim}`}
      style={{ background: bg }}
      aria-hidden='true'
    >
      {content}
    </span>
  )

  switch (kind) {
    case 'wecom':
      return wrap('#07C160', <Users className={iconDim} />)
    case 'kf':
      return wrap('#07C160', <Bot className={iconDim} />)
    case 'wechat':
    case 'mp':
      return wrap('#07C160', <ChatBubbleSvg className={iconDim} />)
    case 'douyin':
      return wrap('#16181D', <MusicNoteSvg className={iconDim} />)
    case 'xhs':
      return wrap('#FF2442', <span className='font-bold'>RED</span>)
    case 'bili':
      return wrap('#00A1D6', <span className='font-bold'>TV</span>)
    case 'zhihu':
      return wrap('#0084FF', <span className='font-bold'>知</span>)
    case 'video':
      return wrap('#FA9D3B', <span className='font-bold'>V</span>)
    case 'x':
      return wrap('#111318', <span className='font-bold'>𝕏</span>)
    case 'qq':
      return wrap('#12B7F5', <span className='font-bold'>QQ</span>)
    case 'discord':
      return wrap('#5865F2', <span className='font-bold'>D</span>)
    case 'tg':
      return wrap('#229ED9', <span className='font-bold'>TG</span>)
    case 'feishu':
      return wrap('#3370FF', <span className='font-bold'>飞</span>)
    case 'github':
      return wrap('#24292E', <span className='font-bold'>GH</span>)
    case 'mail':
      return wrap('#475569', <Mail className={iconDim} />)
    default:
      return (
        <span
          className={`bg-primary/10 text-primary inline-flex shrink-0 items-center justify-center ${dim}`}
          aria-hidden='true'
        >
          <Globe className={iconDim} />
        </span>
      )
  }
}

export function SectionIcon({ name }: { name?: string }) {
  const cls = 'size-5'
  switch (name) {
    case 'briefcase':
      return <Briefcase className={cls} />
    case 'users':
      return <Users className={cls} />
    case 'globe':
      return <Globe className={cls} />
    case 'zap':
      return <Zap className={cls} />
    case 'shield':
      return <Shield className={cls} />
    case 'bot':
      return <Bot className={cls} />
    case 'link':
      return <LinkIcon className={cls} />
    default:
      return <Layers className={cls} />
  }
}

export function FieldCardIcon({ name }: { name?: string }) {
  const cls = 'size-4'
  switch (name) {
    case 'fileText':
      return <FileText className={cls} />
    case 'shieldAlert':
      return <ShieldAlert className={cls} />
    case 'users':
      return <Users className={cls} />
    case 'globe':
      return <Globe className={cls} />
    case 'mail':
      return <Mail className={cls} />
    default:
      return <Briefcase className={cls} />
  }
}

function ChatBubbleSvg({ className }: { className?: string }) {
  return (
    <svg className={className} viewBox='0 0 24 24' fill='currentColor'>
      <path d='M9.5 4C5.4 4 2 6.7 2 10c0 1.9 1.1 3.6 2.8 4.7L4 17l2.6-1.3c.9.3 1.8.4 2.7.4.3 0 .6 0 .9-.1a6.5 6.5 0 0 1-.2-1.8c0-3.5 3.1-6.2 7-6.2.3 0 .6 0 .8.1C17.2 5.9 13.8 4 9.5 4Z' />
    </svg>
  )
}

function MusicNoteSvg({ className }: { className?: string }) {
  return (
    <svg className={className} viewBox='0 0 24 24' fill='currentColor'>
      <path d='M16.6 3c.4 2.5 1.8 3.9 4.4 4.1v3.1c-1.7 0-3.2-.5-4.4-1.4v6.4c0 3.5-2.6 5.8-5.9 5.8-3.1 0-5.7-2.3-5.7-5.4 0-3.5 2.9-5.9 6.6-5.5v3.3c-1.7-.4-3.3.5-3.3 2.1 0 1.4 1.1 2.5 2.5 2.5 1.6 0 2.8-1.1 2.8-3V3h3Z' />
    </svg>
  )
}

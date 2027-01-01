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
import { PublicLayout } from '@/components/layout'
import { useTranslation } from 'react-i18next'
import { Skeleton } from '@/components/ui/skeleton'

import { usePublicContact } from './api'
import { ContactSectionsView } from './components/contact-section'

export { ContactPublicBlock } from './components/contact-section'

// ContactPage 独立公开路由 /contact 页面组件。
// 第一期只在主站开放：非主站 Host（后端返回 rolled_out=false）提示未开放。
export function ContactPage() {
  const { t } = useTranslation()
  const { data, isLoading } = usePublicContact()

  let body: React.ReactNode
  if (isLoading) {
    body = (
      <div className='mx-auto max-w-6xl space-y-4 px-4 py-20'>
        <Skeleton className='h-9 w-64' />
        <Skeleton className='h-4 w-full max-w-xl' />
        <Skeleton className='h-40 w-full' />
        <Skeleton className='h-40 w-full' />
      </div>
    )
  } else if (
    !data ||
    !data.rolled_out ||
    data.site_key !== 'main' ||
    !data.enabled ||
    !data.placements?.contact_page
  ) {
    body = (
      <div className='mx-auto max-w-xl px-4 py-24 text-center'>
        <h1 className='text-2xl font-bold'>{t('Contact & support')}</h1>
        <p className='text-muted-foreground mt-3 text-sm leading-relaxed'>
          {t('Contact channels are not published yet, or this domain is not in the current rollout scope. Please check back later or visit our docs.')}
        </p>
      </div>
    )
  } else {
    body = (
      <div className='py-6'>
        <ContactSectionsView
          title={data.title}
          subtitle={data.subtitle}
          replyHours={data.reply_hours}
          bizSla={data.biz_sla}
          sections={data.sections}
        />
      </div>
    )
  }

  return (
    <PublicLayout showMainContainer={false}>
      {body}
    </PublicLayout>
  )
}

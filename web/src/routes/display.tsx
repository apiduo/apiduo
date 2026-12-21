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
import { createFileRoute } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { AnnouncementDisplayPage } from '@/features/announcements/display-page'

/**
 * 路由默认解析器会先对查询值 JSON.parse 一次：`?k=123` 到手是数字，
 * `?k=null` 是 null。裸 z.string() 校验失败会把整页打进错误边界
 * （显示「刷新重试」而不是密钥提示），这里统一还原成文本。
 */
const screenKeyParam = z
  .union([z.string(), z.number(), z.boolean()])
  .nullish()
  .transform((value) => (value == null ? undefined : String(value)))
  .catch(undefined)

const searchSchema = z.object({
  k: screenKeyParam,
})

/**
 * TV 大屏：/display?k=<screen_key>
 *
 * 不走受保护布局 —— 大屏没有侧栏、没有顶栏，也不该因为管理员登出就黑屏。
 * 授权完全靠 URL 里的 key，接口侧校验。
 */
export const Route = createFileRoute('/display')({
  validateSearch: searchSchema,
  component: DisplayRoute,
  // 大屏常年开着，不该被全局错误边界接管成「刷新重试」的页面
  errorComponent: DisplayError,
})

function DisplayError() {
  const { t } = useTranslation()
  return (
    <div className='flex min-h-screen items-center justify-center bg-[#0d1014] text-[#c9d1d9]'>
      {t('The display failed to load. Refresh the page.')}
    </div>
  )
}

function DisplayRoute() {
  const { k } = Route.useSearch()
  return <AnnouncementDisplayPage screenKey={k ?? ''} />
}

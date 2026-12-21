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
import z from 'zod'

import { DEFAULT_PRICING_PAGE_SIZE } from '../constants'

export const PRICING_PAGE_SIZES = [10, 20, 50, 100] as const

/**
 * 地址栏里的每个值都是文本，但路由的默认解析器会先 JSON.parse 一次：
 * `?search=1` 到手是数字 1，`?search=null` 是 null，`?sort=true` 是布尔。
 * 裸 `z.string()` 遇到这些标量直接抛错，`validateSearch` 失败会把整个页面
 * 打进错误边界——在模型广场搜索框输入「1」再刷新就是一个整页报错。
 *
 * 文本字段统一走这里：标量还原成用户输入的那串文字，对象/数组这类无法
 * 解释的值退回 undefined，页面按「没有这个筛选」继续渲染。
 */
export const textParam = z
  .union([z.string(), z.number(), z.boolean()])
  .nullish()
  .transform((value) => (value == null ? undefined : String(value)))
  .catch(undefined)

/**
 * 模型广场的筛选参数。列表页与详情页共用一份：详情链接要把列表的筛选
 * 原样带走，两处 schema 分叉会让同一个链接在两边解析出不同的屏。
 */
export const pricingSearchSchema = z.object({
  search: textParam,
  sort: textParam,
  vendor: textParam,
  group: textParam,
  quotaType: textParam,
  endpointType: textParam,
  tag: textParam,
  // APIDUO:plaza:BEGIN
  // 许可与商品类型：多选，逗号分隔。旧链接里的单值仍然可用。
  license: textParam,
  kind: textParam,
  // 价格与上下文区间（单选枚举，值由 constants 定义）。
  price: textParam,
  ctx: textParam,
  // APIDUO:plaza:END
  tokenUnit: z.enum(['M', 'K']).optional().catch(undefined),
  // APIDUO:plaza:BEGIN
  view: z.enum(['card', 'table']).optional().catch(undefined),
  compare: textParam,
  // 场景与左栏分面。逗号分隔，与工具栏的筛选参数同样可分享。
  scene: textParam,
  out: textParam,
  in: textParam,
  caps: textParam,
  page: z.coerce.number().int().min(1).optional().catch(undefined),
  pageSize: textParam.transform((value) =>
    PRICING_PAGE_SIZES.find(
      (size) => String(size) === value && size !== DEFAULT_PRICING_PAGE_SIZE
    )
  ),
  // APIDUO:plaza:END
  rechargePrice: z.boolean().optional().catch(undefined),
})

/** 详情页在列表筛选之外多出 tab 和 operation：分享「这个模型的 API 文档」要落得准。 */
export const modelDetailsSearchSchema = pricingSearchSchema.extend({
  operation: textParam,
  tab: z.enum(['overview', 'performance', 'api']).optional().catch(undefined),
})

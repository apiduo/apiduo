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
import { createContext, type ReactNode } from 'react'

/**
 * 站点级「优惠展示」开关：true 时隐藏定价页上的优惠票券（折扣 -80% | 2 折、
 * 加价 +60% | 1.6×、限免/活动名等）、划线标准价、分组栏的中文折数与
 * 详情页分组拆解里的活动/个人折扣说明；卡片与表格只留实付价。
 * 详情页独立的「基础价格」区块与分档计价属于定价基准，保留不动。
 *
 * 定价页与详情页从 `/api/models` 的 `plaza_hide_offer_display`
 * （`console_setting.plaza_hide_offer_display`）取值包 Provider；目录接口不可用
 * 时退回 `/api/pricing` 的同名字段。未包时默认 false，与开关上线前的行为一致。
 */
export const OfferDisplayContext = createContext(false)

/**
 * 页面级 Provider 包装：定价页与详情页的所有返回分支（加载 / 空态 / 就绪）
 * 都过这里，树形保持一致，状态切换时公共布局不会被整棵重挂。写成普通函数
 * 而不是 JSX 组件，是为了调用处既有 JSX 的缩进原样保留（合并面更小）。
 */
export function withOfferDisplay(
  hideOfferDisplay: boolean,
  children: ReactNode
) {
  return (
    <OfferDisplayContext.Provider value={hideOfferDisplay}>
      {children}
    </OfferDisplayContext.Provider>
  )
}

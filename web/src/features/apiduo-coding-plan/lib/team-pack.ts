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

/**
 * 团队共享包套餐识别约定。
 *
 * 运营约定：面向团队共享额度池的套餐标题以 `Team` 开头（如 `Team`、`TeamPlus`），
 * 或标题里带「共享包」字样。落地页把这类套餐渲染为横跨整行的共享包横幅，
 * 排在所有个人档卡片之后；标题改动后自动跟随，不需要额外的后端字段。
 */
export function isTeamPackPlan(plan: { title: string }): boolean {
  const title = plan.title.trim()
  if (!title) return false
  return /^team/i.test(title) || title.includes('共享包')
}

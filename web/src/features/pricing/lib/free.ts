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
import { QUOTA_TYPE_VALUES } from '../constants'
import type { PricingModel } from '../types'

/**
 * Whether a catalog row is listed at zero price.
 *
 * Only static list prices qualify: per-request rows with model_price 0 and
 * token rows with a zero ratio (or a zero server price view). Expression
 * priced rows depend on usage variables and are left to the evaluator, and
 * a missing price means "not configured" rather than "free".
 */
export function isFreePricingModel(model: PricingModel): boolean {
  if (model.price_missing) return false
  if (model.billing_mode === 'tiered_expr' || model.billing_expr) return false
  if (model.quota_type === QUOTA_TYPE_VALUES.REQUEST) {
    return typeof model.model_price === 'number' && model.model_price <= 0
  }
  if (model.quota_type === QUOTA_TYPE_VALUES.TOKEN) {
    const price = model.price
    if (price) {
      if (price.base_input > 0 || price.base_output > 0) return false
      if (price.base_input === 0 || price.base_output === 0) return true
    }
    return typeof model.model_ratio === 'number' && model.model_ratio <= 0
  }
  return false
}

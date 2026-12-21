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
export {
  ApiduoGlow,
  ApiduoSurface,
  APIDUO_SURFACE_ATTR,
} from './components/apiduo-glow'
export {
  DEFAULT_APIDUO_APPEARANCE,
  useApiduoAppearance,
  useApiduoHoliday,
} from './context'
export { ApiduoAppearanceProvider } from './provider'
export { ApiduoSiteTemplate } from './components/site-template'
export { useApiduoSiteTemplate, useApiduoTemplateActive } from './hooks'
export { APIDUO_SITE_TEMPLATES, type ApiduoSiteTemplateId } from './types'
export {
  APPEARANCE_PRESETS,
  matchPreset,
  presetById,
  presetToAppearance,
  type AppearancePreset,
} from './presets'
export {
  APIDUO_EFFECT_STYLES,
  type ApiduoAppearance,
  type ApiduoEffectStyle,
  type ApiduoLoginDomainRule,
} from './types'

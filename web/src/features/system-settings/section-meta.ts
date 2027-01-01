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
import type { TFunction } from 'i18next'

// Routes and the sidebar need the section order and labels before any settings page loads.
function sectionMeta<Id extends string>(
  basePath: string,
  defaultSection: NoInfer<Id>,
  titles: Record<Id, string>
) {
  const sectionIds = Object.keys(titles) as Id[]
  return {
    sectionIds,
    defaultSection,
    getSectionNavItems(t: TFunction, badges?: Partial<Record<Id, string>>) {
      return sectionIds.map((id) => ({
        title: t(titles[id]),
        url: `${basePath}/${id}`,
        badge: badges?.[id],
      }))
    },
  }
}

export const {
  sectionIds: AUTH_SECTION_IDS,
  defaultSection: AUTH_DEFAULT_SECTION,
  getSectionNavItems: getAuthSectionNavItems,
} = sectionMeta('/system-settings/auth', 'basic-auth', {
  'basic-auth': 'Basic Authentication',
  oauth: 'OAuth Integrations',
  passkey: 'Passkey Authentication',
  'bot-protection': 'Bot Protection',
  'custom-oauth': 'Custom OAuth',
})

export const {
  sectionIds: BILLING_SECTION_IDS,
  defaultSection: BILLING_DEFAULT_SECTION,
  getSectionNavItems: getBillingSectionNavItems,
} = sectionMeta('/system-settings/billing', 'quota', {
  quota: 'Quota Settings',
  currency: 'Currency & Display',
  'model-pricing': 'Model Pricing',
  'group-pricing': 'Group Pricing',
  payment: 'Payment Gateway',
  checkin: 'Check-in Rewards',
})

export const {
  sectionIds: CONTENT_SECTION_IDS,
  defaultSection: CONTENT_DEFAULT_SECTION,
  getSectionNavItems: getContentSectionNavItems,
} = sectionMeta('/system-settings/content', 'dashboard', {
  dashboard: 'Data Dashboard',
  announcements: 'Announcements',
  'api-info': 'API Addresses',
  faq: 'FAQ',
  'uptime-kuma': 'Uptime Kuma',
  chat: 'Chat Presets',
  drawing: 'Drawing',
})

export const {
  sectionIds: MODELS_SECTION_IDS,
  defaultSection: MODELS_DEFAULT_SECTION,
  getSectionNavItems: getModelsSectionNavItems,
} = sectionMeta('/system-settings/models', 'global', {
  global: 'Global Model Configuration',
  gemini: 'Gemini',
  claude: 'Claude',
  grok: 'Grok',
  'model-deployment': 'Model Deployment',
})

export const {
  sectionIds: OPERATIONS_SECTION_IDS,
  defaultSection: OPERATIONS_DEFAULT_SECTION,
  getSectionNavItems: getOperationsSectionNavItems,
} = sectionMeta('/system-settings/operations', 'behavior', {
  behavior: 'System Behavior',
  alerts: 'Model performance metrics',
  email: 'Email & Notifications',
  worker: 'Worker Proxy',
  logs: 'Log Maintenance',
  performance: 'Performance',
  'update-checker': 'System maintenance',
})

export const {
  sectionIds: POLICY_SECTION_IDS,
  defaultSection: POLICY_DEFAULT_SECTION,
  getSectionNavItems: getPolicySectionNavItems,
} = sectionMeta('/system-settings/request-policies', 'routing', {
  routing: 'Sessions and retries',
  health: 'Channel health',
})

export const {
  sectionIds: SECURITY_SECTION_IDS,
  defaultSection: SECURITY_DEFAULT_SECTION,
  getSectionNavItems: getSecuritySectionNavItems,
} = sectionMeta('/system-settings/security', 'rate-limit', {
  'rate-limit': 'Rate Limiting',
  ssrf: 'SSRF Protection',
  'token-limits': 'Token Limits',
})

export const {
  sectionIds: SITE_SECTION_IDS,
  defaultSection: SITE_DEFAULT_SECTION,
  getSectionNavItems: getSiteSectionNavItems,
} = sectionMeta('/system-settings/site', 'system-info', {
  'system-info': 'System Information',
  'header-navigation': 'Header navigation',
  'sidebar-modules': 'Sidebar modules',
  'nav-apps': 'Custom entries',
  appearance: 'Site template',
  'artifact-storage': 'Object storage',
  observability: 'Observability',
  mcp: 'MCP',
  plaza: 'Model plaza',
  'coding-plan': 'Coding Plan',
  // APIDUO:phone-auth-settings:BEGIN
  'phone-auth': 'Phone & WeChat login',
  // APIDUO:phone-auth-settings:END
  // APIDUO:contact-support:BEGIN
  'contact-support': 'Contact & customer support',
  // APIDUO:contact-support:END
})

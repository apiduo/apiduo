// APIDUO:mcp-panel:BEGIN
import { McpSection } from '@/features/mcp'
// APIDUO:mcp-panel:END
// APIDUO:mcp-panel:BEGIN
import { NavAppsSection } from '@/features/nav-apps/admin/nav-apps-section'
// APIDUO:mcp-panel:END

import { SystemInfoSection } from '../general/system-info-section'
// APIDUO:appearance:BEGIN
import { AppearanceSettingsSection } from '../integrations/appearance-settings-section'
// APIDUO:appearance:END
// APIDUO:artifact-storage:BEGIN
import { ArtifactStorageSettingsSection } from '../integrations/artifact-storage-settings-section'
// APIDUO:artifact-storage:END
import {
  parseHeaderNavModules,
  parseSidebarModulesAdmin,
  serializeHeaderNavModules,
  serializeSidebarModulesAdmin,
} from '../maintenance/config'
import { HeaderNavigationSection } from '../maintenance/header-navigation-section'
import { SidebarModulesSection } from '../maintenance/sidebar-modules-section'
import type { SiteSettings } from '../types'
import { createSectionRegistry } from '../utils/section-registry'
// APIDUO:coding-plan-settings:BEGIN
import { CodingPlanSettingsSection } from './coding-plan-settings-section'
// APIDUO:coding-plan-settings:END
// APIDUO:observability:BEGIN
import { ObservabilitySection } from './observability-section'
// APIDUO:observability:END
// APIDUO:plaza-settings:BEGIN
import { PlazaSettingsSection } from './plaza-settings-section'
// APIDUO:plaza-settings:END
// APIDUO:phone-auth-settings:BEGIN
import { PhoneAuthSettingsSection } from '@/features/apiduo-auth/admin/phone-auth-settings-section'
// APIDUO:phone-auth-settings:END
// APIDUO:contact-support:BEGIN
import { ContactSupportSettingsSection } from '@/features/contact-support/admin-entry'
// APIDUO:contact-support:END

const SITE_SECTIONS = [
  {
    id: 'system-info',
    titleKey: 'System Information',
    build: (settings: SiteSettings) => (
      <SystemInfoSection
        defaultValues={{
          SystemName: settings.SystemName,
          Logo: settings.Logo,
          Footer: settings.Footer,
          About: settings.About,
          HomePageContent: settings.HomePageContent,
          ServerAddress: settings.ServerAddress,
          TaskPublicAddress: settings.TaskPublicAddress,
          general_setting: {
            docs_link: settings['general_setting.docs_link'],
          },
          legal: {
            user_agreement: settings['legal.user_agreement'],
            privacy_policy: settings['legal.privacy_policy'],
          },
        }}
      />
    ),
  },
  {
    id: 'header-navigation',
    titleKey: 'Header navigation',
    build: (settings: SiteSettings) => {
      const headerNavConfig = parseHeaderNavModules(settings.HeaderNavModules)
      const headerNavSerialized = serializeHeaderNavModules(headerNavConfig)
      return (
        <HeaderNavigationSection
          config={headerNavConfig}
          initialSerialized={headerNavSerialized}
        />
      )
    },
  },
  {
    id: 'sidebar-modules',
    titleKey: 'Sidebar modules',
    build: (settings: SiteSettings) => {
      const sidebarConfig = parseSidebarModulesAdmin(
        settings.SidebarModulesAdmin
      )
      const sidebarSerialized = serializeSidebarModulesAdmin(sidebarConfig)
      return (
        <SidebarModulesSection
          config={sidebarConfig}
          initialSerialized={sidebarSerialized}
        />
      )
    },
  },
  // APIDUO:dynamic-nav:BEGIN
  {
    id: 'nav-apps',
    titleKey: 'Custom entries',
    build: () => <NavAppsSection />,
  },
  // APIDUO:dynamic-nav:END
  // APIDUO:appearance:BEGIN
  {
    id: 'appearance',
    titleKey: 'Site template',
    build: (settings: SiteSettings) => (
      <AppearanceSettingsSection settings={settings} />
    ),
  },
  // APIDUO:appearance:END
  // APIDUO:artifact-storage:BEGIN
  {
    id: 'artifact-storage',
    titleKey: 'Object storage',
    build: (settings: SiteSettings) => (
      <ArtifactStorageSettingsSection settings={settings} />
    ),
  },
  // APIDUO:artifact-storage:END
  // APIDUO:observability:BEGIN
  {
    id: 'observability',
    titleKey: 'Observability',
    build: () => <ObservabilitySection />,
  },
  // APIDUO:observability:END
  // APIDUO:mcp-panel:BEGIN
  {
    id: 'mcp',
    titleKey: 'MCP',
    build: () => <McpSection />,
  },
  // APIDUO:mcp-panel:END
  // APIDUO:plaza-settings:BEGIN
  {
    // Banner artwork and scene chips are the two operator surfaces of the
    // public model plaza; one page keeps the sidebar entry and the save action
    // in step. Operator-facing, so it stays in the Extensions group.
    id: 'plaza',
    titleKey: 'Model plaza',
    build: (settings: SiteSettings) => (
      <PlazaSettingsSection
        scenes={settings['console_setting.plaza_scenes']}
        bannerLight={settings['console_setting.plaza_banner_light']}
        bannerDark={settings['console_setting.plaza_banner_dark']}
        hideOfferDisplay={
          settings['console_setting.plaza_hide_offer_display'] === true
        }
      />
    ),
  },
  // APIDUO:plaza-settings:END
  // APIDUO:coding-plan-settings:BEGIN
  {
    // Coding Plan 配置（扩展组）：订阅计划上的 Coding 专属字段与全局开关。
    // 普通订阅管理照旧走 /subscriptions，这里只维护订阅套餐这一块。
    id: 'coding-plan',
    titleKey: 'Coding Plan',
    build: () => <CodingPlanSettingsSection />,
  },
  // APIDUO:coding-plan-settings:END
  // APIDUO:phone-auth-settings:BEGIN
  {
    id: 'phone-auth',
    titleKey: 'Phone & WeChat login',
    build: () => <PhoneAuthSettingsSection />,
  },
  // APIDUO:phone-auth-settings:END
  // APIDUO:contact-support:BEGIN
  {
    id: 'contact-support',
    titleKey: 'Contact & customer support',
    build: () => <ContactSupportSettingsSection />,
  },
  // APIDUO:contact-support:END
] as const

export type SiteSectionId = (typeof SITE_SECTIONS)[number]['id']

const siteRegistry = createSectionRegistry<SiteSectionId, SiteSettings>({
  sections: SITE_SECTIONS,
  defaultSection: 'system-info',
  basePath: '/system-settings/site',
  urlStyle: 'path',
})

export const SITE_SECTION_IDS = siteRegistry.sectionIds
export const SITE_DEFAULT_SECTION = siteRegistry.defaultSection
export const getSiteSectionNavItems = siteRegistry.getSectionNavItems
export const getSiteSectionContent = siteRegistry.getSectionContent
export const getSiteSectionMeta = siteRegistry.getSectionMeta

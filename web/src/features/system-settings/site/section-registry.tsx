// APIDUO:login-skin:BEGIN
import { LoginThemeSection } from '@/features/apiduo-login/login-theme-section'
// APIDUO:login-skin:END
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
import { NoticeSection } from '../maintenance/notice-section'
import { SidebarModulesSection } from '../maintenance/sidebar-modules-section'
import type { SiteSettings } from '../types'
import { createSectionRegistry } from '../utils/section-registry'
// APIDUO:observability:BEGIN
import { ObservabilitySection } from './observability-section'
// APIDUO:observability:END
// APIDUO:plaza-scenes:BEGIN
import { PlazaScenesSection } from './plaza-scenes-section'
// APIDUO:plaza-scenes:END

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
    id: 'notice',
    titleKey: 'System Notice',
    build: (settings: SiteSettings) => (
      <NoticeSection defaultValue={settings.Notice ?? ''} />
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
    titleKey: 'Appearance effects',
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
  // APIDUO:login-skin:BEGIN
  {
    id: 'login-theme',
    titleKey: 'Sign-in style',
    build: () => <LoginThemeSection />,
  },
  // APIDUO:login-skin:END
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
  // APIDUO:plaza-scenes:BEGIN
  {
    // The plaza's scene chips describe the product catalog, but the editor is
    // an operator surface apiduo added, so it belongs to the Extensions group
    // rather than to upstream's console content.
    id: 'plaza-scenes',
    titleKey: 'Model plaza scenes',
    build: (settings: SiteSettings) => (
      <PlazaScenesSection data={settings['console_setting.plaza_scenes']} />
    ),
  },
  // APIDUO:plaza-scenes:END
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

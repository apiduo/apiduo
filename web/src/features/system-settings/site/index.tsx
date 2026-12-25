import { SettingsPage } from '../components/settings-page'
import type { SiteSettings } from '../types'
import {
  SITE_DEFAULT_SECTION,
  getSiteSectionContent,
  getSiteSectionMeta,
} from './section-registry.tsx'

const defaultSiteSettings: SiteSettings = {
  Notice: '',
  // APIDUO:brand-fallback:BEGIN
  SystemName: 'Apiduo',
  // APIDUO:brand-fallback:END
  Logo: '',
  Footer: '',
  About: '',
  HomePageContent: '',
  ServerAddress: '',
  TaskPublicAddress: '',
  'general_setting.docs_link': '',
  'legal.user_agreement': '',
  'legal.privacy_policy': '',
  HeaderNavModules: '',
  SidebarModulesAdmin: '',
  // APIDUO:plaza-settings:BEGIN
  // Scenes are stored as JSON: the condition list is a small tree, not a
  // scalar. Banner URLs empty = use the hero's built-in aurora artwork.
  'console_setting.plaza_scenes': '[]',
  'console_setting.plaza_banner_light': '',
  'console_setting.plaza_banner_dark': '',
  // 加价票券（+N% | N×）默认显示：加价是相对标准价的风险提示。
  'console_setting.plaza_hide_markup_badge': false,
  // APIDUO:plaza-settings:END
  // APIDUO:artifact-storage:BEGIN
  // Off by default: an unconfigured gateway keeps proxying upstream artifacts.
  // The pool travels as JSON because the option store is a flat key/value map.
  'artifact_storage_setting.enabled': false,
  'artifact_storage_setting.targets': '',
  'artifact_storage_setting.presign_ttl_seconds': 900,
  'artifact_storage_setting.max_object_bytes': 0,
  'artifact_storage_setting.rewrite_paths': '[]',
  'artifact_storage_setting.field_names': '[]',
  // APIDUO:artifact-storage:END
  // APIDUO:appearance:BEGIN
  // Mirrors the server default so the first paint already matches what the
  // gateway will answer with.
  'apiduo_appearance_setting.template': 'classic',
  'apiduo_appearance_setting.enabled': true,
  'apiduo_appearance_setting.style': 'flow',
  'apiduo_appearance_setting.color': '',
  'apiduo_appearance_setting.speed_ms': 3200,
  'apiduo_appearance_setting.ring_px': 1.5,
  'apiduo_appearance_setting.tail_deg': 120,
  'apiduo_appearance_setting.glow': true,
  'apiduo_appearance_setting.holiday': '',
  'apiduo_appearance_setting.holiday_from': '',
  'apiduo_appearance_setting.holiday_to': '',
  'apiduo_appearance_setting.login_slogan': '',
  'apiduo_appearance_setting.login_subtitle': '',
  'apiduo_appearance_setting.login_domain_slogan': '',
  'apiduo_appearance_setting.login_domain': '',
  'apiduo_appearance_setting.login_domain_url': '',
  'apiduo_appearance_setting.login_domain_enabled': true,
  'apiduo_appearance_setting.login_domain_rules': '',
  // APIDUO:appearance:END
}

export function SiteSettings() {
  return (
    <SettingsPage
      routePath='/_authenticated/system-settings/site/$section'
      defaultSettings={defaultSiteSettings}
      defaultSection={SITE_DEFAULT_SECTION}
      getSectionContent={getSiteSectionContent}
      getSectionMeta={getSiteSectionMeta}
    />
  )
}

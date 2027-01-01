/* APIDUO:frontend-split:BEGIN */
import { lazy, Suspense, useCallback, useEffect, useRef } from 'react'
/* APIDUO:frontend-split:END */
import { useTranslation } from 'react-i18next'

/* APIDUO:frontend-split:BEGIN */
import { HtmlContent } from '@/components/html-content'
/* APIDUO:frontend-split:END */
import { Footer } from '@/components/layout/components/footer'
/* APIDUO:frontend-split:BEGIN */
import { PublicLayout } from '@/components/layout/components/public-layout'
import { LoadingState } from '@/components/loading-state'
/* APIDUO:frontend-split:END */
import { useTheme } from '@/context/theme-provider'
import { isLikelyHtml } from '@/lib/content-format'
import { useAuthStore } from '@/stores/auth-store'

import { CTA, Features, Hero, HowItWorks, Stats } from './components'
import { useHomePageContent } from './hooks'
/* APIDUO:contact-support:BEGIN */
import { ContactPublicBlock } from '@/features/contact-support'
/* APIDUO:contact-support:END */

/* APIDUO:frontend-split:BEGIN */
const RichContent = lazy(() =>
  import('@/components/rich-content').then((module) => ({
    default: module.RichContent,
  }))
)
/* APIDUO:frontend-split:END */

export function Home() {
  const { i18n, t } = useTranslation()
  const iframeRef = useRef<HTMLIFrameElement>(null)
  const { resolvedTheme } = useTheme()
  const { auth } = useAuthStore()
  const isAuthenticated = !!auth.user
  const { content, isLoaded, isUrl } = useHomePageContent()

  const syncIframePreferences = useCallback(() => {
    try {
      iframeRef.current?.contentWindow?.postMessage(
        { themeMode: resolvedTheme },
        '*'
      )
      iframeRef.current?.contentWindow?.postMessage(
        { lang: i18n.language },
        '*'
      )
    } catch {
      // Cross-origin frames may reject access while navigating.
    }
  }, [i18n.language, resolvedTheme])

  useEffect(() => {
    if (isUrl) {
      syncIframePreferences()
    }
  }, [isUrl, syncIframePreferences])

  if (!isLoaded) {
    return (
      <PublicLayout showMainContainer={false}>
        <main className='flex min-h-screen items-center justify-center'>
          <div className='text-muted-foreground'>{t('Loading...')}</div>
        </main>
      </PublicLayout>
    )
  }

  if (content) {
    if (isUrl) {
      return (
        <PublicLayout showMainContainer={false}>
          {/*
            allow-top-navigation-by-user-activation: the custom home page URL is
            admin-configured (trusted); this lets its target="_top" nav/menu links
            navigate the top-level window on user click. The default sandbox blocks
            this on desktop, while some mobile browsers allow it via allow-popups,
            causing inconsistent behavior. This token only permits user-activated
            top-level navigation and does NOT grant same-origin access.
          */}
          <iframe
            ref={iframeRef}
            src={content}
            className='h-screen w-full border-none'
            title={t('Custom Home Page')}
            sandbox='allow-forms allow-popups allow-popups-to-escape-sandbox allow-scripts allow-top-navigation-by-user-activation'
            onLoad={syncIframePreferences}
          />
        </PublicLayout>
      )
    }

    const contentIsHtml = isLikelyHtml(content)

    if (contentIsHtml) {
      return (
        <PublicLayout showMainContainer={false}>
          {/* APIDUO:frontend-split:BEGIN */}
          <HtmlContent
            variant='isolated'
            content={content}
            className='custom-home-content'
          />
          {/* APIDUO:frontend-split:END */}
        </PublicLayout>
      )
    }

    return (
      <PublicLayout>
        <div className='mx-auto max-w-6xl px-4 py-8'>
          {/* APIDUO:frontend-split:BEGIN */}
          <Suspense fallback={<LoadingState />}>
            <RichContent
              mode='markdown'
              content={content}
              className='custom-home-content'
            />
          </Suspense>
          {/* APIDUO:frontend-split:END */}
        </div>
      </PublicLayout>
    )
  }

  return (
    <PublicLayout showMainContainer={false}>
      <Hero isAuthenticated={isAuthenticated} />
      <Stats />
      <Features />
      <HowItWorks />
      <CTA isAuthenticated={isAuthenticated} />
      {/* APIDUO:contact-support:BEGIN */}
      <ContactPublicBlock placement='home' />
      {/* APIDUO:contact-support:END */}
      <Footer />
    </PublicLayout>
  )
}

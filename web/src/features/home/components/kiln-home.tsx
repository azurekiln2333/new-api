import { Link } from '@tanstack/react-router'
import { ArrowDown, ArrowUpRight } from 'lucide-react'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'

import { useHomeMotion } from '../hooks/use-home-motion'
import { SiteAge } from './site-age'

import '@/styles/kiln-home.css'

const KilnEffects = lazy(() => import('./kiln-effects'))

export function KilnHome(props: { isAuthenticated: boolean }) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const { siteStartedAt } = useSystemConfig()
  const heroRef = useRef<HTMLElement>(null)
  const motion = useHomeMotion()
  const [painted, setPainted] = useState(false)
  const docsUrl =
    (status?.docs_link as string | undefined) || 'https://docs.newapi.pro'

  useEffect(() => {
    let secondFrame = 0
    const firstFrame = window.requestAnimationFrame(() => {
      secondFrame = window.requestAnimationFrame(() => setPainted(true))
    })
    return () => {
      window.cancelAnimationFrame(firstFrame)
      window.cancelAnimationFrame(secondFrame)
    }
  }, [])

  return (
    <main className='kiln-home'>
      <link
        rel='stylesheet'
        href='https://fonts.googleapis.com/css2?family=Instrument+Serif:ital@0;1&family=Noto+Serif+SC:wght@400;600;700&family=JetBrains+Mono:wght@400;500&display=swap'
      />
      <section ref={heroRef} className='kiln-hero' aria-labelledby='kiln-title'>
        <div className='kiln-hero-grid' aria-hidden='true' />
        <div className='kiln-hero-topline'>
          <span className='kiln-eyebrow'>AzureKilnAPI</span>
          <span className='kiln-edition'>
            {t('Intelligence, carefully crafted')}
          </span>
        </div>

        <div className='kiln-hero-content'>
          <div className='kiln-copy'>
            <p className='kiln-kicker'>
              <span className='kiln-seal' aria-hidden='true'>
                天青
              </span>
              <span>{t('The Azure Kiln')}</span>
            </p>
            <h1 id='kiln-title' className='kiln-title'>
              <span>{t('Computation is the fire.')}</span>
              <span className='kiln-title-accent'>
                {t('Intelligence, fired to celadon.')}
              </span>
            </h1>
            <p className='kiln-description'>
              {t(
                'One API. A world of intelligence. Made for what you build next.'
              )}
            </p>
            <div className='kiln-actions'>
              <Button
                role='link'
                size='lg'
                className='kiln-primary-action'
                render={
                  <Link
                    to={props.isAuthenticated ? '/dashboard' : '/sign-in'}
                  />
                }
              >
                {t('Enter console')}
                <ArrowUpRight aria-hidden='true' />
              </Button>
              <Button
                role='link'
                variant='ghost'
                className='kiln-secondary-action'
                render={<Link to='/pricing' />}
              >
                {t('View Pricing')}
                <ArrowUpRight aria-hidden='true' />
              </Button>
            </div>
          </div>

          <div className='kiln-art' aria-hidden='true'>
            <div className='kiln-orbit kiln-orbit--outer' />
            <div className='kiln-orbit kiln-orbit--inner' />
            <div className='kiln-ceramic'>
              <div className='kiln-ceramic-well' />
              <div className='kiln-ceramic-light' />
            </div>
            <span className='kiln-art-label'>Azure / Celadon</span>
            <span className='kiln-art-mark'>青</span>
          </div>
        </div>

        <div className='kiln-hero-bottom'>
          <SiteAge startedAt={siteStartedAt} />
          <a className='kiln-explore' href='#kiln-connections'>
            {t('Explore the possibilities')}
            <ArrowDown aria-hidden='true' />
          </a>
        </div>
        {painted && motion.animate && (
          <Suspense fallback={null}>
            <KilnEffects heroRef={heroRef} pointer={motion.pointer} />
          </Suspense>
        )}
      </section>

      <section id='kiln-connections' className='kiln-connections'>
        <p className='kiln-connections-title'>
          {t('From a spark to your next creation.')}
        </p>
        <div className='kiln-resource-links'>
          {docsUrl.startsWith('http') ? (
            <a href={docsUrl} target='_blank' rel='noopener noreferrer'>
              {t('Docs')} <ArrowUpRight aria-hidden='true' />
            </a>
          ) : (
            <Link to={docsUrl}>
              {t('Docs')} <ArrowUpRight aria-hidden='true' />
            </Link>
          )}
          {!props.isAuthenticated && (
            <Link to='/sign-up'>
              {t('Create account')} <ArrowUpRight aria-hidden='true' />
            </Link>
          )}
        </div>
      </section>
    </main>
  )
}

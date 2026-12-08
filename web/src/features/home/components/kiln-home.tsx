import { Link } from '@tanstack/react-router'
import { ArrowUpRight } from 'lucide-react'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useSystemConfig } from '@/hooks/use-system-config'

import { useHomeMotion } from '../hooks/use-home-motion'
import { SiteAge } from './site-age'

import '@/styles/kiln-home.css'

const KilnEffects = lazy(() => import('./kiln-effects'))

export function KilnHome(props: { isAuthenticated: boolean }) {
  const { t } = useTranslation()
  const { siteStartedAt } = useSystemConfig()
  const heroRef = useRef<HTMLElement>(null)
  const temperatureRef = useRef<HTMLSpanElement>(null)
  const gaugeRef = useRef<HTMLSpanElement>(null)
  const stateRef = useRef<HTMLDivElement>(null)
  const motion = useHomeMotion()
  const [painted, setPainted] = useState(false)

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
        href='https://fonts.googleapis.com/css2?family=Instrument+Serif:ital@0;1&family=Noto+Serif+SC:wght@400;600;700;900&family=JetBrains+Mono:wght@400;500&display=swap'
      />
      <section ref={heroRef} className='kiln-hero' aria-labelledby='kiln-title'>
        <div className='kiln-hero-shade' aria-hidden='true' />
        <div className='kiln-hero-content'>
          <div className='kiln-copy'>
            <p className='kiln-kicker kiln-kicker--live'>
              <span className='kiln-temperature-indicator' aria-hidden='true' />
              {t('The Azure Kiln')}
            </p>
            <h1 id='kiln-title' className='kiln-title'>
              <span>{t('Computation is the fire.')}</span>
              <span className='kiln-title-accent'>
                {t('Intelligence, fired to celadon.')}
              </span>
            </h1>
            <p className='kiln-description'>
              <span>
                {t(
                  'We fire intelligence the way the old kilns fired porcelain —'
                )}
              </span>{' '}
              <em>{t('patiently, at 1280°C.')}</em>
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
                {t('View models')}
                <ArrowUpRight aria-hidden='true' />
              </Button>
              {!props.isAuthenticated && (
                <Link className='kiln-signup-action' to='/sign-up'>
                  {t('Create account')} <ArrowUpRight aria-hidden='true' />
                </Link>
              )}
            </div>
          </div>

          <aside className='kiln-readout' aria-label={t('Kiln temperature')}>
            <div className='kiln-readout-label'>{t('KILN TEMP')}</div>
            <div className='kiln-temperature' aria-live='off'>
              <span ref={temperatureRef}>1180</span>
              <small>°C</small>
            </div>
            <div
              className='kiln-gauge'
              role='meter'
              aria-label={t('Kiln temperature')}
              aria-valuemin={1000}
              aria-valuemax={1300}
              aria-valuenow={1180}
            >
              <span ref={gaugeRef} />
            </div>
            <div ref={stateRef} className='kiln-state'>
              {t('Glaze stable · STABLE')}
            </div>
          </aside>
        </div>

        <div className='kiln-hero-bottom'>
          <SiteAge startedAt={siteStartedAt} />
          <p className='kiln-pointer-hint'>
            {motion.pointer
              ? t('Move to warm the glaze · click to stoke the kiln')
              : t('The Azure Kiln')}
          </p>
        </div>
        {painted && motion.animate && (
          <Suspense fallback={null}>
            <KilnEffects
              heroRef={heroRef}
              pointer={motion.pointer}
              temperatureRef={temperatureRef}
              gaugeRef={gaugeRef}
              stateRef={stateRef}
            />
          </Suspense>
        )}
      </section>
    </main>
  )
}

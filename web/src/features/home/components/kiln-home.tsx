import { Link } from '@tanstack/react-router'
import { ArrowUpRight } from 'lucide-react'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'

import { useHomeMotion } from '../hooks/use-home-motion'

import '@/styles/kiln-home.css'

const KilnEffects = lazy(() => import('./kiln-effects'))

export function KilnHome(props: { showGuestActions: boolean }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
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
    <main className='kiln-home' lang={locale}>
      <link
        rel='stylesheet'
        href='https://fonts.googleapis.com/css2?family=DM+Serif+Display:ital@0;1&family=Noto+Serif+SC:wght@400;600;700;900&family=IBM+Plex+Mono:wght@400;500&display=swap'
      />
      <section ref={heroRef} className='kiln-hero' aria-labelledby='kiln-title'>
        <div className='kiln-hero-shade' aria-hidden='true' />
        <div className='kiln-hero-content'>
          <div className='kiln-copy'>
            <h1 id='kiln-title' className='kiln-title'>
              <span>{t('Route intelligence through the kiln.')}</span>
              <span className='kiln-title-accent'>
                {t('Forge every request with intent.')}
              </span>
            </h1>
            <p className='kiln-description'>
              <span>{t('We shape each request like a fresh vessel —')}</span>{' '}
              <em>{t('steady hands, at 1278°C.')}</em>
            </p>
            <div className='kiln-actions'>
              <Button
                role='link'
                size='lg'
                className='kiln-primary-action'
                render={
                  <Link
                    to={props.showGuestActions ? '/sign-in' : '/dashboard'}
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
              {props.showGuestActions && (
                <Link className='kiln-signup-action' to='/sign-up'>
                  {t('Create account')} <ArrowUpRight aria-hidden='true' />
                </Link>
              )}
            </div>
          </div>

          <aside className='kiln-readout' aria-label={t('Kiln temperature')}>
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
              {t('Kiln steady · READY')}
            </div>
          </aside>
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

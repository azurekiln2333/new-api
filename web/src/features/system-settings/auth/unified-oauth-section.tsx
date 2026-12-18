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
import { useState, type ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import { FormDirtyIndicator } from '../components/form-dirty-indicator'
import { FormNavigationGuard } from '../components/form-navigation-guard'
import { SettingsPagePanel } from '../components/settings-page-context'
import { CustomOAuthSection } from './custom-oauth/custom-oauth-section'
import { OAuthDomainsSection } from './oauth-domains-section'
import { OAuthSection } from './oauth-section'

type UnifiedOAuthSectionProps = ComponentProps<typeof OAuthSection> & {
  allowedOrigins: string
}

export function UnifiedOAuthSection(props: UnifiedOAuthSectionProps) {
  const { t } = useTranslation()
  const [activeTab, setActiveTab] = useState('integrations')
  const [customVisited, setCustomVisited] = useState(false)
  const [integrationsDirty, setIntegrationsDirty] = useState(false)
  const [domainsDirty, setDomainsDirty] = useState(false)

  return (
    <>
      <FormDirtyIndicator isDirty={integrationsDirty || domainsDirty} />
      <FormNavigationGuard when={integrationsDirty || domainsDirty} />
      <Tabs
        value={activeTab}
        onValueChange={(value) => {
          setActiveTab(value)
          if (value === 'custom') setCustomVisited(true)
        }}
        className='min-w-0'
      >
        <div className='min-w-0 overflow-x-auto pb-1'>
          <TabsList aria-label={t('OAuth')} className='w-full min-w-max'>
            <TabsTrigger value='integrations'>
              {t('OAuth Integrations')}
            </TabsTrigger>
            <TabsTrigger value='domains'>
              {t('OAuth login domains')}
            </TabsTrigger>
            <TabsTrigger value='custom'>{t('Custom OAuth')}</TabsTrigger>
          </TabsList>
        </div>
        <TabsContent value='integrations' keepMounted>
          <SettingsPagePanel active={activeTab === 'integrations'}>
            <OAuthSection
              defaultValues={props.defaultValues}
              serverAddress={props.serverAddress}
              onDirtyChange={setIntegrationsDirty}
            />
          </SettingsPagePanel>
        </TabsContent>
        <TabsContent value='domains' keepMounted>
          <SettingsPagePanel active={activeTab === 'domains'}>
            <OAuthDomainsSection
              allowedOrigins={props.allowedOrigins}
              serverAddress={props.serverAddress}
              onDirtyChange={setDomainsDirty}
            />
          </SettingsPagePanel>
        </TabsContent>
        <TabsContent value='custom' keepMounted={customVisited}>
          <SettingsPagePanel active={activeTab === 'custom'}>
            <CustomOAuthSection serverAddress={props.serverAddress} />
          </SettingsPagePanel>
        </TabsContent>
      </Tabs>
    </>
  )
}

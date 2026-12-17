import { api } from '@/lib/api'
import { authRequestOptions, authResult } from '@/lib/secure-verification'

import type { CNBOrganization, CNBRegistrationRotation } from './cnb-types'

export async function getCNBOrganizations(signal?: AbortSignal) {
  const result = await authResult<{ items: CNBOrganization[] }>(
    api.get('/api/account/cnb/orgs', { signal })
  )
  return result.items
}

export async function rotateCNBRegistrationToken(
  id: number,
  expectedRevision: string,
  proof: string,
  signal?: AbortSignal
) {
  return authResult<CNBRegistrationRotation>(
    api.post(
      `/api/account/cnb/orgs/${id}/rotate`,
      { expected_revision: expectedRevision },
      {
        ...authRequestOptions,
        signal,
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': proof },
      }
    )
  )
}

export async function probeCNBWorkspace(id: number, signal?: AbortSignal) {
  return authResult<CNBOrganization>(
    api.post(`/api/account/cnb/orgs/${id}/probe`, {}, { signal })
  )
}

export async function refreshCNBOrganizationQuota(
  id: number,
  signal?: AbortSignal
) {
  return authResult<CNBOrganization>(
    api.post(`/api/account/cnb/orgs/${id}/quota/refresh`, {}, { signal })
  )
}

export async function setCNBOrganizationEnabled(
  id: number,
  enabled: boolean,
  signal?: AbortSignal
) {
  return authResult<CNBOrganization>(
    api.patch(
      `/api/account/cnb/orgs/${id}/enabled`,
      { enabled },
      { ...authRequestOptions, signal }
    )
  )
}

export interface CNBWorkspaceRegistrationAcknowledgement {
  ok: true
  account_id: number
  org: string
  endpoint: string
  registered_at: number
  revision: string
}

/**
 * The public callback has its own raw acknowledgement contract and intentionally
 * does not use authResult's dashboard success/data envelope.
 */
export async function registerCNBWorkspace(
  registrationToken: string,
  uri: string,
  signal?: AbortSignal
) {
  const response = await api.post<CNBWorkspaceRegistrationAcknowledgement>(
    '/api/account/cnb/register',
    { uri },
    {
      signal,
      headers: { 'X-Reg-Token': registrationToken },
      skipBusinessError: true,
      skipErrorHandler: true,
      singleUseAuthorization: true,
    }
  )
  return response.data
}

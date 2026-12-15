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
import { createHash } from 'node:crypto'

import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  auditRowId,
  clearAudit,
  deleteAuditEvidence,
  decodeAuditEvidenceBody,
  filenameFromDisposition,
  getAuditEvidence,
  getAuditDetail,
  normalizeChangedSettings,
  updateAuditRetention,
} from '../api'

afterEach(() => vi.restoreAllMocks())

describe('audit API contracts', () => {
  it('reads detail by the encoded string event id with raw inclusion requested', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { event_id: 'evt/one' } },
    })
    await expect(
      getAuditDetail('evt/one', { includeRaw: true })
    ).resolves.toMatchObject({
      event_id: 'evt/one',
      changed_settings: [],
      raw_request: null,
    })
    expect(get).toHaveBeenCalledWith(
      '/api/security-audit/logs/evt%2Fone',
      expect.objectContaining({ params: { include_raw: 1 } })
    )
  })

  it('posts a confirmed clear once with its single-use proof header', async () => {
    const result = { deleted: 6, tombstone_event_id: 'evt-tomb' }
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: result },
    })
    await expect(clearAudit('clear-proof')).resolves.toEqual(result)
    expect(post).toHaveBeenCalledExactlyOnceWith(
      '/api/security-audit/clear',
      { confirm: true },
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'clear-proof' },
        singleUseAuthorization: true,
      })
    )
  })

  it('sends explicit keep-forever retention with its single-use proof', async () => {
    const result = { retention_days: 0, applied: true }
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: result },
    })
    await expect(updateAuditRetention(0, 'retention-proof')).resolves.toEqual(
      result
    )
    expect(put).toHaveBeenCalledExactlyOnceWith(
      '/api/security-audit/settings/retention',
      { retention_days: 0 },
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'retention-proof' },
        singleUseAuthorization: true,
      })
    )
  })

  it('rejects a failed clear response instead of reporting success', async () => {
    vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: false, message: 'Verification expired' },
    })
    await expect(clearAudit('expired-proof')).rejects.toThrow(
      'Verification expired'
    )
  })
})

describe('retained audit evidence API', () => {
  const bytes = Buffer.from([0, 255, 13, 10, 123, 34, 120, 34, 58, 49, 125])
  const evidence = {
    request_id: 'req/evidence-1',
    user_id: 12,
    username: 'alice',
    token_id: 34,
    token_name: 'production token',
    ip: '203.0.113.9',
    model_name: 'gpt-4o-mini',
    channel_id: 56,
    created_at: 1788600600,
    method: 'POST',
    route: '/v1/chat/completions',
    headers: { 'content-type': 'application/json' },
    reason: 'review flagged',
    sha256: createHash('sha256').update(bytes).digest('hex'),
    body_base64: bytes.toString('base64'),
    body_available: true,
  }

  it('reads retained evidence uncached and verifies exact decoded body bytes', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: evidence },
    })

    const result = await getAuditEvidence('req/evidence-1')

    expect(result).toMatchObject(evidence)
    expect([...decodeAuditEvidenceBody(result!) ]).toEqual([...bytes])
    expect(get).toHaveBeenCalledExactlyOnceWith(
      '/api/security-audit/evidence/req%2Fevidence-1',
      expect.objectContaining({
        disableDuplicate: true,
        skipErrorHandler: true,
        headers: { 'Cache-Control': 'no-store' },
      })
    )
  })

  it('returns null when the evidence API says the request has no retained evidence', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: null },
    })
    await expect(getAuditEvidence('req-no-evidence')).resolves.toBeNull()
  })

  it('rejects corrupt or non-canonical evidence bytes before display or export', () => {
    expect(() => decodeAuditEvidenceBody({
      ...evidence,
      body_base64: `${evidence.body_base64.slice(0, -4)}AAAA`,
    })).toThrow('Audit evidence integrity check failed')
    expect(() => decodeAuditEvidenceBody({
      ...evidence,
      body_base64: '%%%not-base64%%%',
    })).toThrow('Audit evidence integrity check failed')
  })

  it('deletes evidence with its request-bound single-use proof', async () => {
    const response = { deleted: true }
    const remove = vi.spyOn(api, 'delete').mockResolvedValue({
      data: { success: true, data: response },
    })
    await expect(deleteAuditEvidence('req/evidence-1', 'evidence-proof')).resolves.toEqual(response)
    expect(remove).toHaveBeenCalledExactlyOnceWith(
      '/api/security-audit/evidence/req%2Fevidence-1',
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'evidence-proof' },
        singleUseAuthorization: true,
        disableDuplicate: true,
      })
    )
  })
})

describe('filenameFromDisposition', () => {
  it.each([
    [
      'attachment; filename="security-audit-20260904153000.csv"',
      'security-audit-20260904153000.csv',
    ],
    ["attachment; filename*=UTF-8''security-audit.csv", 'security-audit.csv'],
    [
      'attachment; filename=security-audit-20260904153000.ndjson',
      'security-audit-20260904153000.ndjson',
    ],
  ])('reads %s', (header, expected) => {
    expect(filenameFromDisposition(header)).toBe(expected)
  })

  it('returns an empty name when the header is absent or unusable', () => {
    expect(filenameFromDisposition(null)).toBe('')
    expect(filenameFromDisposition('attachment')).toBe('')
  })
})

describe('normalizeChangedSettings', () => {
  it('keeps secrets without values and drops unchanged keys', () => {
    expect(
      normalizeChangedSettings([
        { key: 'a', before: '1', after: '2' },
        { key: 'b', before: 'same', after: 'same' },
        { key: 'secret', before: null, after: null, secret: true },
      ])
    ).toEqual([
      { key: 'a', before: '1', after: '2' },
      { key: 'secret', before: null, after: null, secret: true },
    ])
  })

  it('treats a missing list as empty', () => {
    expect(normalizeChangedSettings(undefined)).toEqual([])
  })
})

describe('auditRowId', () => {
  it('uses the string event id without substituting a database row id', () => {
    expect(auditRowId({ event_id: 'evt-1' } as never)).toBe('evt-1')
    expect(auditRowId({ event_id: '', id: 12 } as never)).toBe('')
  })
})

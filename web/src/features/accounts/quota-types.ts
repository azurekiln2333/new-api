// Frozen design: p2-import-quota-http-v1.md. These optional wire fields are
// additive to the legacy Claude/Codex snapshot; backend rollout is independent.
export interface AccountQuotaWireBucket {
  id: string
  kind: 'rolling_percent' | 'credits' | 'core_hours' | 'tokens' | 'tool_usage'
  label: string
  unit: string
  state: 'known' | 'unknown' | 'partial' | 'unlimited'
  total?: number | null
  used?: number | null
  remaining?: number | null
  frozen?: number | null
  utilization?: number | null
  reset_at?: number | null
  expires_at?: number | null
}

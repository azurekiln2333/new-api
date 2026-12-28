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
// Maps backend system task type constants to i18n source keys. Unknown/future
// types fall back to their raw identifier so the panel never shows blank.
export const SYSTEM_TASK_TYPE_LABEL: Record<string, string> = {
  node_update: 'Node manual update',
  log_cleanup: 'Log cleanup',
  channel_test: 'Batch channel test',
  channel_balance: 'Batch balance update',
  model_update: 'Batch upstream model update',
  midjourney_poll: 'Drawing task polling',
  async_task_poll: 'Async task polling',
  system_task_cleanup: 'Task history cleanup',
  sync_options: 'Settings sync',
  sync_channels: 'Channel sync',
  sync_authz: 'Permission sync',
  sync_plugins: 'Plugin sync',
  sync_oauth_providers: 'Login provider sync',
  sync_models: 'Model sync',
  sync_subscription_plans: 'Subscription plan sync',
  channel_checkin: 'Channel check-in',
  channel_checkin_wake: 'Scheduled channel check-ins',
  channel_fingerprint: 'Channel fingerprint check',
  fingerprint_bank_update: 'Fingerprint bank update',
  account_usage_refresh: 'Account usage refresh',
  account_quota_refresh: 'Account quota refresh',
  cpa_usage_refresh: 'CPA usage refresh',
  instance_dns: 'Instance DNS rotation',
  usage_projection_recovery: 'Usage statistics recovery',
  usage_statistics_verify: 'Usage statistics check',
  usage_event_archive: 'Usage event archive',
  legacy_acknowledgement_cleanup: 'Old acknowledgement cleanup',
  request_error_monitor_cleanup: 'Request error record cleanup',
}

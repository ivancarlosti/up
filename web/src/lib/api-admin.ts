import { del, get, post, put } from './http'
import type {
  AdminSettings,
  APIToken,
  ClusterNode,
  ClusterSettings,
  ClusterStatus,
  ExpirySettings,
  ExpirySettingsResponse,
  ExpiryTargetRefreshResult,
  ExpiryTargetsResponse,
  ExpiryTargetKind,
  HeartbeatPurgeResult,
  HeartbeatRetentionStats,
  IPRule,
  LighthouseHistoryResponse,
  LighthouseMonitorsResponse,
  LighthousePurgeResult,
  LighthouseRunResult,
  LighthouseSettings,
  LighthouseSettingsPayload,
  LighthouseSettingsResponse,
  PeerStatusReport,
  RecaptchaSettings,
  StatusPage,
  StatusPageCloneOptions,
  StatusPageMonitorItem,
  StatusPageGroupLink,
  StatusPageSubscriberList,
  SyncPublishReport,
  WhoisParser,
  WhoisParserPayload,
  WhoisParsersResetResult,
  WhoisTestResult,
} from './types'
import type { SystemAlertDefaults } from './types-systems'

/** Admin API client: status pages, cluster, runtime settings and security. */
export const adminApi = {
  statusPages: () => get<StatusPage[]>('/api/status-pages'),
  statusPage: (id: number) => get<{ page: StatusPage; monitors: StatusPageMonitorItem[] }>(`/api/status-pages/${id}`),
  createStatusPage: (payload: Partial<StatusPage> & { monitor_ids?: number[] }) =>
    post<StatusPage>('/api/status-pages', payload),
  updateStatusPage: (id: number, payload: Partial<StatusPage>) => put<StatusPage>(`/api/status-pages/${id}`, payload),
  deleteStatusPage: (id: number) => del<void>(`/api/status-pages/${id}`),
  /** The copy carries a fresh identity and starts with subscriptions off. */
  cloneStatusPage: (id: number, options: StatusPageCloneOptions) =>
    post<StatusPage>(`/api/status-pages/${id}/clone`, options),
  statusPageMonitors: (id: number) => get<StatusPageMonitorItem[]>(`/api/status-pages/${id}/monitors`),
  setStatusPageMonitors: (id: number, monitorIds: number[]) =>
    put<StatusPageMonitorItem[]>(`/api/status-pages/${id}/monitors`, { monitor_ids: monitorIds }),
  // The page order is the concatenation of the sections as the dialog shows them:
  // the explicit monitors, then one block per linked group (see AdminStatusPagesView).
  setStatusPageOrder: (id: number, monitorIds: number[]) =>
    put<StatusPageMonitorItem[]>(`/api/status-pages/${id}/order`, { monitor_ids: monitorIds }),
  statusPageGroups: (id: number) =>
    get<StatusPageGroupLink[]>(`/api/status-pages/${id}/groups`).then((data) => data ?? []),
  setStatusPageGroups: (id: number, groupIds: number[]) =>
    put<StatusPageGroupLink[]>(`/api/status-pages/${id}/groups`, {
      groups: groupIds.map((group_id) => ({ group_id })),
    }).then((data) => data ?? []),
  /** The opt-in subscribers of a page, newest first (admin only). */
  statusPageSubscribers: (id: number, query?: { page?: number; size?: number; q?: string }) =>
    get<StatusPageSubscriberList>(`/api/status-pages/${id}/subscribers`, query),
  deleteStatusPageSubscriber: (id: number, subscriberId: number) =>
    del<void>(`/api/status-pages/${id}/subscribers/${subscriberId}`),
  publicStatusPage: (slug: string) => get<StatusPage>(`/api/public/status/${slug}`),

  clusterStatus: () => get<ClusterStatus>('/api/cluster/status'),
  /** peerStatus is the local synchronisation view: cursor, checksums, conflicts. */
  peerStatus: () => get<PeerStatusReport>('/api/cluster/sync/status'),
  /**
   * publishExisting republishes the configuration this node already holds but never
   * emitted: the rows written while it was not federated. Needed because the peer's
   * manifest is enumerated from the outbox, so an empty one looks like an empty node
   * and nothing is ever pulled. Publishes nothing that is already published.
   */
  publishExisting: () => post<SyncPublishReport>('/api/cluster/sync/publish'),
  clusterNodes: () => get<ClusterNode[]>('/api/cluster/nodes'),
  clusterSettings: () => get<ClusterSettings>('/api/cluster/settings'),
  updateClusterSettings: (payload: Partial<ClusterSettings>) => put<ClusterSettings>('/api/cluster/settings', payload),
  clusterPrivateKey: () => get<{ private_key: string; node_id: string; node_name: string }>('/api/cluster/private-key'),
  regenerateClusterKey: () => post<{ private_key: string; message: string }>('/api/cluster/private-key/regenerate'),
  joinCluster: (payload: { primary_url: string; private_key: string; node_id?: string; node_name?: string }) =>
    post<{ joined: boolean; message: string; status: ClusterStatus }>('/api/cluster/join', payload),
  leaveCluster: (nodeId?: string) => post<ClusterStatus>('/api/cluster/leave', { node_id: nodeId ?? '' }),
  /** Moves the primary role; an empty id means this node. Shared mode only. */
  setClusterPrimary: (nodeId?: string) => post<ClusterStatus>('/api/cluster/primary', { node_id: nodeId ?? '' }),
  clusterHeartbeat: () => post<{ online: ClusterNode[]; offline: ClusterNode[] }>('/api/cluster/heartbeat'),

  adminSettings: () => get<AdminSettings>('/api/admin/settings'),
  updateAdminSettings: (payload: {
    default_locale?: string
    default_theme?: string
    time_format?: string
    /** IANA zone shared by the daily certificate/domain and web performance jobs. */
    timezone?: string
    app_name?: string
    heartbeat_retention_days?: number
    uptime_window_hours?: number
    /** The rule set a new machine starts with (Admin > Settings). */
    system_alert_defaults?: SystemAlertDefaults
  }) =>
    put<void>('/api/admin/settings', payload),

  /**
   * Login protection (Google reCAPTCHA) shared by the login form and the public
   * subscription form. Both keys or neither: an empty pair switches it off.
   */
  recaptchaSettings: () => get<RecaptchaSettings>('/api/admin/recaptcha'),
  updateRecaptchaSettings: (payload: {
    client_id: string
    client_secret: string
    min_score: number
  }) => put<RecaptchaSettings>('/api/admin/recaptcha', payload),

  /** History housekeeping: what is stored and the explicit purge action. */
  heartbeatRetention: () => get<HeartbeatRetentionStats>('/api/admin/maintenance/heartbeats'),
  purgeHeartbeats: (days?: number) =>
    post<HeartbeatPurgeResult>('/api/admin/maintenance/heartbeats/purge', days === undefined ? {} : { days }),

  /** Daily certificate/domain expiration job and the per-TLD WHOIS rules. */
  expirySettings: () => get<ExpirySettingsResponse>('/api/admin/expiry'),
  updateExpirySettings: (payload: ExpirySettings) => put<ExpirySettings>('/api/admin/expiry', payload),
  runExpiryNow: () => post<{ ran: boolean; at: string }>('/api/admin/expiry/run'),
  /** The deduplicated worklist of the job (what a run would look up). */
  expiryTargets: () => get<ExpiryTargetsResponse>('/api/admin/expiry/targets'),
  /** Refreshes ONE target of the worklist ("check now" for a row). */
  refreshExpiryTarget: (payload: { kind: ExpiryTargetKind; target: string }) =>
    post<ExpiryTargetRefreshResult>('/api/admin/expiry/targets/refresh', payload),
  createWhoisParser: (payload: WhoisParserPayload) => post<WhoisParser>('/api/admin/expiry/whois-parsers', payload),
  updateWhoisParser: (id: number, payload: WhoisParserPayload) =>
    put<WhoisParser>(`/api/admin/expiry/whois-parsers/${id}`, payload),
  deleteWhoisParser: (id: number) => del<void>(`/api/admin/expiry/whois-parsers/${id}`),
  /** Restores the built-in TLD rules, erasing every customization. */
  resetWhoisParsers: () => post<WhoisParsersResetResult>('/api/admin/expiry/whois-parsers/reset'),
  testWhoisParser: (payload: WhoisParserPayload & { domain?: string; raw?: string }) =>
    post<WhoisTestResult>('/api/admin/expiry/whois-parsers/test', payload),

  // Web performance (Google Lighthouse through PageSpeed Insights).
  lighthouseSettings: () => get<LighthouseSettingsResponse>('/api/admin/lighthouse'),
  updateLighthouseSettings: (payload: LighthouseSettingsPayload) =>
    put<LighthouseSettings>('/api/admin/lighthouse', payload),
  /** Measures every deduplicated url+strategy target without waiting for the schedule. */
  runLighthouseNow: () => post<{ ran: boolean; at: string }>('/api/admin/lighthouse/run'),
  /** The monitors that measure their page, with their last stored score. */
  lighthouseMonitors: () => get<LighthouseMonitorsResponse>('/api/admin/lighthouse/monitors'),
  /** Measures ONE monitor now ("run now" for a row). */
  runLighthouseMonitor: (id: number) => post<LighthouseRunResult>(`/api/admin/lighthouse/monitors/${id}/run`),
  /**
   * The runs of one monitor (the chart data, oldest first). `limit` keeps only
   * the newest N runs: an hourly monitor collects a day of points in a day, so
   * the dialog asks for the last few hundred instead of everything.
   */
  lighthouseHistory: (id: number, limit?: number) =>
    get<LighthouseHistoryResponse>(
      `/api/admin/lighthouse/monitors/${id}/history${limit ? `?limit=${limit}` : ''}`,
    ),
  /** Deletes the history older than the retention (or than `days`). */
  purgeLighthouse: (days?: number) => post<LighthousePurgeResult>('/api/admin/lighthouse/purge', { days }),

  tokens: () => get<APIToken[]>('/api/tokens'),
  createToken: (payload: { name: string; scopes: string[]; expires_in_days?: number }) =>
    post<APIToken>('/api/tokens', payload),
  updateToken: (id: number, payload: { name?: string; scopes?: string[]; expires_at?: string }) =>
    put<APIToken>(`/api/tokens/${id}`, payload),
  revokeToken: (id: number) => post<void>(`/api/tokens/${id}/revoke`),
  deleteToken: (id: number) => del<void>(`/api/tokens/${id}`),
  ipRules: () => get<{ rules: IPRule[]; client_ip: string; bypassed: boolean }>('/api/ip-rules'),
  createIPRule: (payload: Partial<IPRule>) => post<IPRule>('/api/ip-rules', payload),
  updateIPRule: (id: number, payload: Partial<IPRule>) => put<IPRule>(`/api/ip-rules/${id}`, payload),
  deleteIPRule: (id: number) => del<void>(`/api/ip-rules/${id}`),
}

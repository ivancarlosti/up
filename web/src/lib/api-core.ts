import { buildURL, del, get, post, put } from './http'
import type { Query } from './http'
import type {
  ApplyResult,
  ApplyTemplateOptions,
  BootStatus,
  BulkOptions,
  BulkReport,
  BulkTagOptions,
  BulkTagReport,
  DashboardResponse,
  Heartbeat,
  Identity,
  Monitor,
  MonitorCloneOptions,
  MonitorGroup,
  MonitorGroupCloneOptions,
  MonitorGroupPayload,
  MonitorPayload,
  MonitorReportResponse,
  MonitorStatusHistory,
  MonitorTemplate,
  MonitorTemplateCloneOptions,
  MonitorTemplatePayload,
  MonitorType,
  TagUsage,
  TemplateLinkResult,
  TemplateLinkScope,
  Notification,
  NotificationLog,
  PublicSettings,
  SessionResponse,
  UptimeStats,
} from './types'

/** Core API client: bootstrap, authentication, monitors and notifications. */
export const coreApi = {
  settings: () => get<PublicSettings>('/api/settings'),
  /**
   * boot reports the progress of the backend while it prepares the database.
   *
   * It is the only endpoint that answers 200 during the boot (the others answer
   * 503 with a boot error code), which is what the boot screen polls. It stays
   * useful afterwards: it also reports a database that died while the process
   * was serving.
   */
  boot: () => get<BootStatus>('/api/boot'),
  /**
   * retryBoot asks the backend to retry the boot step that is failing right now
   * instead of waiting for its next attempt: the "try now" button of the boot
   * screen.
   *
   * Re-reading boot() would not do it - the backend waits between attempts on
   * its own schedule, so a read can only report the same failure. This endpoint
   * is what skips that wait. It exists only on the engine that answers while the
   * API is not ready, and its answer carries the same payload as boot(), so the
   * caller repaints from it.
   */
  retryBoot: () => post<BootStatus>('/api/boot/retry'),
  /**
   * health is the liveness probe of an instance that is already serving: it
   * pings the database and answers 503 with a classified code when it stopped
   * answering. It carries the same fields as boot().
   */
  health: () => get<BootStatus>('/api/health'),
  session: () => get<SessionResponse>('/api/auth/session'),
  login: (email: string, password: string, recaptchaToken?: string) =>
    post<{ authenticated: boolean; identity: Identity }>('/api/auth/login', {
      email,
      password,
      recaptcha_token: recaptchaToken ?? '',
    }),
  logout: () => post<void>('/api/auth/logout'),
  /**
   * subscribeStatusPage starts the double opt-in of an address. The server
   * answers the same way for a new, a pending and an existing subscription;
   * the confirmation link decides whether the address becomes active.
   */
  subscribeStatusPage: (slug: string, payload: { email: string; locale: string; recaptcha_token?: string }) =>
    post<{ ok: boolean }>(`/api/public/status/${encodeURIComponent(slug)}/subscribe`, {
      ...payload,
      recaptcha_token: payload.recaptcha_token ?? '',
    }),
  oidcLoginURL: (redirect = '/') => buildURL('/api/auth/oidc/login', { redirect }),
  /**
   * oidcLogoutURL clears the local session and then hands the browser over to
   * the identity provider, which drops its own session as well. Without it the
   * next "Sign in with Keycloak" would silently reuse the same account.
   */
  oidcLogoutURL: (redirect = '/login') => buildURL('/api/auth/oidc/logout', { redirect }),

  dashboard: (query?: Query) => get<DashboardResponse>('/api/dashboard', query),

  monitors: (query?: Query) => get<Monitor[]>('/api/monitors', query),
  monitor: (id: number) => get<Monitor>(`/api/monitors/${id}`),
  createMonitor: (payload: MonitorPayload) => post<Monitor>('/api/monitors', payload),
  updateMonitor: (id: number, payload: MonitorPayload) => put<Monitor>(`/api/monitors/${id}`, payload),
  deleteMonitor: (id: number) => del<void>(`/api/monitors/${id}`),
  pauseMonitor: (id: number) => post<Monitor>(`/api/monitors/${id}/pause`),
  resumeMonitor: (id: number) => post<Monitor>(`/api/monitors/${id}/resume`),
  checkMonitor: (id: number) => post<{ queued: boolean }>(`/api/monitors/${id}/check`),
  monitorHeartbeats: (id: number, query?: Query) => get<Heartbeat[]>(`/api/monitors/${id}/heartbeats`, query),
  monitorStats: (id: number, query?: Query) =>
    get<{ stats: UptimeStats; series: Heartbeat[] }>(`/api/monitors/${id}/stats`, query),
  /** Up/down transitions and incidents of a monitor over the requested window. */
  monitorTransitions: (id: number, query?: Query) =>
    get<MonitorStatusHistory>(`/api/monitors/${id}/transitions`, query),
  /** Report data of one monitor over the configured heartbeat retention. */
  monitorReport: (id: number) => get<MonitorReportResponse>(`/api/monitors/${id}/report`),
  cloneMonitor: (id: number, options: MonitorCloneOptions) =>
    post<Monitor>(`/api/monitors/${id}/clone`, options),

  monitorGroups: () => get<MonitorGroup[]>('/api/monitor-groups'),
  monitorGroup: (id: number) => get<MonitorGroup>(`/api/monitor-groups/${id}`),
  createMonitorGroup: (payload: MonitorGroupPayload) => post<MonitorGroup>('/api/monitor-groups', payload),
  updateMonitorGroup: (id: number, payload: MonitorGroupPayload) =>
    put<MonitorGroup>(`/api/monitor-groups/${id}`, payload),
  deleteMonitorGroup: (id: number) => del<void>(`/api/monitor-groups/${id}`),
  setMonitorGroupMonitors: (id: number, monitorIds: number[]) =>
    put<MonitorGroup>(`/api/monitor-groups/${id}/monitors`, { monitor_ids: monitorIds }),
  cloneMonitorGroup: (id: number, options: MonitorGroupCloneOptions) =>
    post<MonitorGroup>(`/api/monitor-groups/${id}/clone`, options),

  monitorTemplates: () => get<MonitorTemplate[]>('/api/monitor-templates'),
  monitorTemplate: (id: number) => get<MonitorTemplate>(`/api/monitor-templates/${id}`),
  createMonitorTemplate: (payload: MonitorTemplatePayload) => post<MonitorTemplate>('/api/monitor-templates', payload),
  updateMonitorTemplate: (id: number, payload: MonitorTemplatePayload) =>
    put<MonitorTemplate>(`/api/monitor-templates/${id}`, payload),
  deleteMonitorTemplate: (id: number) => del<void>(`/api/monitor-templates/${id}`),
  cloneMonitorTemplate: (id: number, options: MonitorTemplateCloneOptions) =>
    post<MonitorTemplate>(`/api/monitor-templates/${id}/clone`, options),
  applyMonitorTemplate: (id: number, options: ApplyTemplateOptions) =>
    post<{ dry_run: boolean; results: ApplyResult[] }>(`/api/monitor-templates/${id}/apply`, options),
  /**
   * linkAllMonitorTemplate attaches the monitors in scope to the template.
   *
   * `scope` is the selection of the run: every monitor of the type, some groups
   * (by uuid) or some tags. It is remembered on the template, so the dialog
   * reopens on it. A scope with an outside (groups, tags) also detaches the
   * followers of the template that fall outside the selection.
   */
  linkAllMonitorTemplate: (id: number, dryRun = false, scope?: TemplateLinkScope) =>
    post<TemplateLinkResult>(`/api/monitor-templates/${id}/link-all`, { dry_run: dryRun, scope }),
  /**
   * monitorTags returns the tags in use with the number of monitors carrying
   * each of them, optionally narrowed to one monitor type. It is the vocabulary
   * the tag pickers offer (tags are a free form list on the monitor).
   */
  monitorTags: (type?: MonitorType) => get<TagUsage[]>('/api/monitors/tags', type ? { type } : undefined),
  bulkCreateMonitors: (options: BulkOptions) => post<BulkReport>('/api/monitors/bulk', options),
  /**
   * bulkUpdateMonitorTags adds and removes tags on a set of monitors. The
   * selection is the union of the ids, the groups and the tag it names, and
   * `dry_run` previews the before/after of every row without writing.
   */
  bulkUpdateMonitorTags: (options: BulkTagOptions) =>
    post<BulkTagReport>('/api/monitors/bulk/tags', options),

  notifications: () => get<Notification[]>('/api/notifications'),
  notification: (id: number) => get<Notification>(`/api/notifications/${id}`),
  createNotification: (payload: Partial<Notification>) => post<Notification>('/api/notifications', payload),
  updateNotification: (id: number, payload: Partial<Notification>) =>
    put<Notification>(`/api/notifications/${id}`, payload),
  deleteNotification: (id: number) => del<void>(`/api/notifications/${id}`),
  testNotification: (id: number) => post<NotificationLog>(`/api/notifications/${id}/test`),
  notificationLogs: (query?: Query) => get<NotificationLog[]>('/api/notifications/logs', query),
}

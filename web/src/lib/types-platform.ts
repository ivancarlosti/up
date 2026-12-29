/**
 * Types of the platform features: notifications, cluster, status pages, API
 * tokens, IP rules, authentication and settings.
 */

import type { AggregateStatus, FailureStrategy, Header, LighthouseInterval, LighthouseResult, LighthouseRun, LighthouseWeekday, Monitor, NotificationSenderStrategy, NodeStatus, NodeUnavailableStrategy, ThemeMode } from './types'
import type { SystemAlertDefaults, SystemAlertSpec } from './types-systems'

export interface ClusterSettings {
  id: number
  failure_strategy: FailureStrategy
  node_unavailable_strategy: NodeUnavailableStrategy
  notification_sender: NotificationSenderStrategy
  updated_at: string
}

export interface SMTPConfig {
  host: string
  port: number
  username: string
  password: string
  from: string
  to: string
  secure: boolean
  use_html: boolean
  skip_tls_verify: boolean
  subject_prefix: string
  /** Hold SMTP alerts for this many seconds and send them together (0 = off). */
  pool_window_seconds: number
}

export interface WebhookConfig {
  url: string
  method: string
  content_type: string
  headers: Header[]
  body_template: string
}

export interface SlackConfig {
  token: string
  channel: string
  bot_name: string
  icon: string
  thread_ts: string
}

export interface DiscordConfig {
  webhook_id: string
  token: string
  username: string
  avatar_url: string
  thread_id: string
}

export interface TelegramConfig {
  token: string
  chats: string
  parse_mode: string
  disable_notification: boolean
  disable_preview: boolean
}

export interface NotificationConfig {
  smtp?: SMTPConfig
  webhook?: WebhookConfig
  slack?: SlackConfig
  discord?: DiscordConfig
  telegram?: TelegramConfig
}

export type NotificationType = 'smtp' | 'webhook' | 'slack' | 'discord' | 'telegram'

export interface Notification {
  id: number
  /** Global identity (the status page stores this, not the local id). */
  uuid: string
  name: string
  type: NotificationType
  active: boolean
  is_default: boolean
  resend_interval_seconds: number
  config: NotificationConfig
  created_at: string
  updated_at: string
  monitor_ids: number[]
  system_ids: number[]
}

export interface ClusterNode {
  id: number
  name: string
  node_id: string
  api_url: string
  last_heartbeat: string | null
  status: NodeStatus
  is_primary: boolean
  created_at: string
  updated_at: string
  is_self: boolean
  version?: string
}

export interface ClusterStatus {
  enabled: boolean
  /** CLUSTER_MODE of this node: the role can be moved by hand only in shared mode. */
  mode: 'shared' | 'federated'
  node_id: string
  node_name: string
  is_primary: boolean
  private_key?: string
  settings: ClusterSettings
  nodes: ClusterNode[]
  online_nodes: number
  total_nodes: number
  offline_node_names: string[] | null
}

/**
 * PeerSyncSummary is the synchronisation health a node can see by itself.
 *
 * The failure modes of a federated cluster are quiet: a reference whose target never
 * arrived, an edit that lost the merge, a change that could not be applied, and a
 * partition that shrinks the vote denominator are all invisible in a peer table.
 */
export interface PeerSyncSummary {
  pending_links: number
  pending_links_given_up: number
  conflicts: number
  dead_letters: number
  dead_letters_skipped: number
  /** With the QUORUM strategy the denominator is the REACHABLE nodes (decision D7). */
  quorum_known: number
  quorum_reachable: number
  quorum_settled: number
}

/** PeerStatusView is one peer as this node currently sees it. */
export interface PeerStatusView {
  peer_node_id: string
  peer_name: string
  api_url: string
  peer_version: string
  protocol_version: number
  node_status: NodeStatus
  peer_status: string
  settled: boolean
  online_since: string | null
  last_seen_at: string | null
  last_success_at: string | null
  last_error: string
  last_error_at: string | null
  /** Cursor into the peer's outbox: one that stops advancing is a stalled sync. */
  last_change_id: number
  last_manifest_at: string | null
  /** False means the checksums disagree: the peer is diverging, not merely behind. */
  last_manifest_ok: boolean
}

export interface ConflictView {
  entity: string
  uuid: string
  kept_origin: string
  kept_revision: number
  lost_origin: string
  lost_revision: number
  detected_at: string
}

export interface DeadLetterView {
  change_id: number
  entity: string
  uuid: string
  attempts: number
  skipped: boolean
  last_error: string
  updated_at: string
}

/**
 * SyncPublishReport is the answer of POST /api/cluster/sync/publish (mirror of
 * services.PublishReport): how many rows of each entity the pass had to publish.
 *
 * One counter per entity on purpose: an operator whose peer is missing something
 * needs to see WHICH entity was never published, not how many rows moved.
 */
export interface SyncPublishReport {
  monitors: number
  monitor_groups: number
  monitor_templates: number
  status_pages: number
  status_page_subscribers: number
  notifications: number
  systems: number
  monitor_group_members: number
  monitor_notifications: number
  system_notifications: number
}

/** PeerStatusReport is GET /api/cluster/sync/status (the local sync view). */
export interface PeerStatusReport {
  node_id: string
  mode: string
  peer_api_enabled: boolean
  version: string
  protocol_version: number
  settle_seconds: number
  peers: PeerStatusView[]
  sync: PeerSyncSummary
  recent_conflicts: ConflictView[] | null
  recent_dead_letters: DeadLetterView[] | null
}

/**
 * How the monitors of a status page are ordered inside each of its sections
 * (mirror of models.MonitorOrderManual / Alphabetical / Type).
 */
export type StatusPageMonitorOrder = 'manual' | 'alphabetical' | 'type'

export interface StatusPage {
  id: number
  slug: string
  title: string
  description: string
  footer_text: string
  theme: ThemeMode
  is_public: boolean
  show_uptime: boolean
  show_charts: boolean
  show_tags: boolean
  /** Publishes the TLS certificate days-left badge of the monitors on the page. */
  show_cert_expiry: boolean
  /** Publishes the domain registration days-left badge of the monitors on the page. */
  show_domain_expiry: boolean
  /**
   * Period the page shows the uptime and the bars for (24, 168, 336 or 720
   * hours). 0 inherits the global window from Admin > Settings.
   */
  uptime_window_hours: number
  /**
   * How the monitors are ordered INSIDE every section of the page: the order an
   * operator dragged (`manual`), the name the page shows, or the type. The manual
   * order stays the tie-break of the other two, so it is never lost.
   */
  monitor_order: StatusPageMonitorOrder
  custom_css: string
  /** Opt-in incident e-mails for the page. */
  subscription_enabled: boolean
  /** UUID of the SMTP channel that sends the subscription mails. */
  subscription_smtp_uuid: string
  /** Minutes a monitor must stay down before the first mail leaves. */
  subscription_delay_minutes: number
  /**
   * Runtime flag of the public payload: the page can accept a subscription
   * right now (switch on + active SMTP channel). Absent on admin responses.
   */
  subscription_available?: boolean
  created_at: string
  updated_at: string
  monitors?: Monitor[]
  groups?: StatusPageGroupSection[]
  monitors_count: number
  groups_count?: number
  overall_status: AggregateStatus
  up_monitors: number
  down_monitors: number
}

/** A rendered section of the public status page (a group, or the ungrouped ones). */
export interface StatusPageGroupSection {
  name: string
  monitors: Monitor[]
}

/** A monitor group included in a status page (admin payload). */
export interface StatusPageGroupLink {
  group_id: number
  display_name?: string
  sort_order?: number
  group_name?: string
}

/** Options of a status page clone (POST /api/status-pages/:id/clone). */
export interface StatusPageCloneOptions {
  /** Title of the copy (empty means "<title> (copy)"). */
  name?: string
  /** Slug of the copy (empty means "<slug>-copy", with a counter on a collision). */
  slug?: string
  /** Keeps the explicit monitor selection, with its order and its overrides. */
  copy_monitors?: boolean
  /** Keeps the linked groups, in page order, with their display names. */
  copy_groups?: boolean
}

export interface StatusPageMonitorItem {
  id: number
  status_page_id: number
  monitor_id: number
  display_name: string
  group_name: string
  sort_order: number
  show_uptime: boolean
  show_chart: boolean
  /**
   * The row only carries the manual position of a monitor the page publishes
   * through a group: it is not part of the explicit selection.
   */
  order_only?: boolean
}

/** One opt-in subscription of a status page (admin listing). */
export interface StatusPageSubscriber {
  id: number
  uuid: string
  status_page_id: number
  email: string
  locale: string
  confirmed_at: string | null
  unsubscribed_at: string | null
  confirmation_sent_at: string | null
  created_at: string
  updated_at: string
}

export interface StatusPageSubscriberList {
  subscribers: StatusPageSubscriber[]
  total: number
  page: number
  size: number
}

export type TokenScope = 'read' | 'write'

export interface APIToken {
  id: number
  name: string
  prefix: string
  scopes: TokenScope[]
  expires_at: string | null
  last_used_at: string | null
  last_used_ip: string
  revoked_at: string | null
  created_at: string
  token?: string
}

export type IPRuleAction = 'allow' | 'deny'
export type IPRuleScope = 'all' | 'dashboard' | 'api' | 'public'

export interface IPRule {
  id: number
  cidr: string
  action: IPRuleAction
  scope: IPRuleScope
  note: string
  enabled: boolean
  created_at: string
  updated_at: string
}

export interface Identity {
  email: string
  method: string
  auth_method: string
  expires_at?: string
}

export interface PublicSettings {
  app_name: string
  version: string
  auth_method: 'none' | 'account' | 'keycloak'
  auth_enabled: boolean
  recaptcha_enabled: boolean
  recaptcha_client_id: string
  default_locale: string
  default_theme: ThemeMode
  time_format: string
  supported_locales: string[]
  supported_themes: ThemeMode[]
  supported_time_formats: string[]
  cluster_enabled: boolean
  node_id: string
  node_name: string
  /** Days of hardware history (the agent samples) kept (0 = never purge). */
  system_retention_days: number
  /** The documented default of the hardware history. */
  default_system_retention_days: number
  /** Upper bound accepted for the hardware history. */
  max_system_retention_days: number
  /** Global uptime window in hours (24, 168, 336 or 720). */
  uptime_window_hours: number
  /** Days of heartbeat history kept (0 = never purge); bounds the report export. */
  heartbeat_retention_days: number
  /** Every window the settings page offers. */
  uptime_windows: number[]
}

/** Every boot step the backend reports through GET /api/boot. */
export type BootPhase =
  | 'starting'
  | 'connecting'
  | 'migrating'
  | 'backfilling'
  | 'template_auth'
  | 'rollups'
  | 'seeding'
  | 'wiring'
  | 'scheduler'
  | 'ready'

/**
 * BootStatus is the progress of the backend process (GET /api/boot).
 *
 * The API answers 503 with a boot error code while the database is not ready
 * (see internal/boot on the backend), so the SPA asks this endpoint - it always
 * answers 200 - to know which phase it is waiting for and why it is waiting.
 */
export interface BootStatus {
  /** "ok" once the API is serving, "starting" while it prepares, "degraded" on a failure. */
  status: 'ok' | 'starting' | 'degraded'
  /** True once every service is wired and the API answers. */
  ready: boolean
  phase: BootPhase
  /** Historical field of /api/health: pending, ok, unreachable, unauthorized, missing, error. */
  database: 'pending' | 'ok' | 'unreachable' | 'unauthorized' | 'missing' | 'error' | 'unknown'
  /** Stable error code of the failure (ERR_DB_UNREACHABLE, ...). */
  code?: string
  /** Developer oriented explanation of the failure (the driver message). */
  detail?: string
  /** Failed connection attempts so far. */
  attempts?: number
  /** Backoff before the next attempt, in milliseconds. */
  next_retry_ms?: number
  /** Milliseconds since the process started booting. */
  elapsed_ms?: number
  /** Milliseconds spent in the current phase. */
  phase_ms?: number
  /** Background job still running after the boot ("rollups"). */
  maintenance?: string
  node_id?: string
  version?: string
  since?: string
  time?: string
}

export interface SessionResponse {
  authenticated: boolean
  auth_method: string
  login_enabled: boolean
  oidc_enabled: boolean
  recaptcha_enabled: boolean
  recaptcha_client_id: string
  instance_url: string
  identity?: Identity
}

export interface AdminSettings {
  default_locale: string
  default_theme: ThemeMode
  time_format: string
  /**
   * IANA zone the daily jobs schedule their run in (the certificate/domain job
   * and the web performance job share it).
   */
  timezone: string
  supported_time_formats: string[]
  app_name: string
  app_url: string
  supported_locales: string[]
  supported_themes: ThemeMode[]
  auth_method: string
  cluster_enabled: boolean
  version: string
  settings: Record<string, string>
  /** Days of heartbeat history kept (0 = never purge). */
  heartbeat_retention_days: number
  /** The documented default, shown as the placeholder. */
  default_retention_days: number
  /** Upper bound accepted by the API. */
  max_retention_days: number
  /** Days of hardware history (the agent samples) kept (0 = never purge). */
  system_retention_days: number
  /** The documented default of the hardware history. */
  default_system_retention_days: number
  /** Upper bound accepted for the hardware history. */
  max_system_retention_days: number
  /** Global uptime window in hours (24, 168, 336 or 720). */
  uptime_window_hours: number
  /** Every window the settings page offers. */
  uptime_windows: number[]
  /**
   * The rule set of the hardware alerts: what a new machine starts with and what
   * "reset to defaults" restores (models.SystemAlertDefaults).
   */
  system_alert_defaults: SystemAlertDefaults
  /** The catalogue of the rules: unit, domain and built-in default of each. */
  system_alert_specs: SystemAlertSpec[]
}

/**
 * RecaptchaSettings is the Google reCAPTCHA v3 configuration of the login form
 * and of the public subscription form (Admin > Settings, "Login protection").
 *
 * There is no explicit switch: filling both keys turns the captcha on, and the
 * API derives `enabled` from them, so the card never has to guess.
 */
export interface RecaptchaSettings {
  /** Public site key, the only half a visitor ever receives. */
  client_id: string
  /** Server side secret, used by POST /login and the subscription form. */
  client_secret: string
  /**
   * Lowest v3 score accepted (0.1–0.9, default 0.5): v3 answers with a score
   * instead of a challenge, so this number is the policy. A zero means "not
   * configured yet" and the server falls back to 0.5.
   */
  min_score: number
  enabled: boolean
}

/** Response of GET /api/admin/maintenance/heartbeats. */
export interface HeartbeatRetentionStats {
  retention_days: number
  default_days: number
  max_days: number
  total: number
  oldest: string | null
  newest: string | null
  /** Heartbeats a purge with the current policy would delete. */
  would_delete: number
  /** Timestamp of the cut-off (absent when retention is 0). */
  cutoff?: string
}

/** Response of POST /api/admin/maintenance/heartbeats/purge. */
export interface HeartbeatPurgeResult {
  deleted: number
  days: number
  before: string
}

/** ExpirySettings is the daily certificate/domain job configuration. */
export interface ExpirySettings {
  check_time: string
  check_timezone: string
  rdap_enabled: boolean
  whois_enabled: boolean
  rate_limit_ms: number
  timeout_seconds: number
}

/** WhoisParser is an operator provided rule for one TLD. */
export interface WhoisParser {
  id: number
  tld: string
  server: string
  expiry_regex: string
  date_layouts: string
  not_found_pattern: string
  min_interval_ms: number
  enabled: boolean
  note: string
  created_at: string
  updated_at: string
}

export type WhoisParserPayload = Partial<Omit<WhoisParser, 'id' | 'created_at' | 'updated_at'>>

/** Response of GET /api/admin/expiry. */
export interface ExpirySettingsResponse {
  settings: ExpirySettings
  parsers: WhoisParser[]
  defaults: ExpirySettings
  last_run_day: number
  next_run: string
}

/** Response of POST /api/admin/expiry/whois-parsers/reset. */
export interface WhoisParsersResetResult {
  parsers: WhoisParser[]
  count: number
}

/** Response of POST /api/admin/expiry/whois-parsers/test. */
export interface WhoisTestResult {
  raw: string
  ok: boolean
  not_found: boolean
  error?: string
  expires_at?: string
  days_left?: number
}

/** The two things the daily expiry job refreshes. */
export type ExpiryTargetKind = 'certificate' | 'domain'

/** One monitor of an expiry target, with the observation stored for it. */
export interface ExpiryTargetMonitor {
  id: number
  name: string
  status?: string
  days_left?: number
  expires_at?: string
  checked_at?: string
  /** Registry status list of a domain target (empty for a certificate). */
  rdap_status?: string[]
}

/**
 * ExpiryTarget is one deduplicated unit of work of the daily job: the endpoint
 * behind a TLS handshake or the registrable domain behind a registry lookup.
 */
export interface ExpiryTarget {
  kind: ExpiryTargetKind
  /** Dedup identity: "host:port|sni" for a certificate, the eTLD+1 for a domain. */
  key: string
  label: string
  address?: string
  server_name?: string
  domain?: string
  /** Manual: the target only exists because of the date typed in the monitor. */
  manual: boolean
  monitors: ExpiryTargetMonitor[]
  status?: string
  days_left?: number
  expires_at?: string
  checked_at?: string
  /** Registry status list of the most urgent monitor (domain targets only). */
  rdap_status?: string[]
}

/** Response of GET /api/admin/expiry/targets. */
export interface ExpiryTargetsResponse {
  targets: ExpiryTarget[]
  count: number
}

/** Response of POST /api/admin/expiry/targets/refresh. */
export interface ExpiryTargetRefreshResult {
  ran: boolean
  kind: ExpiryTargetKind
  target: string
  monitors: number
  at: string
}

/**
 * LighthouseSettings is the daily web performance job configuration
 * (Admin > Settings, shown again on the Web performance page).
 */
export interface LighthouseSettings {
  enabled: boolean
  check_time: string
  check_timezone: string
  /** Cadence of a monitor that does not carry one of its own. */
  interval: LighthouseInterval
  /** Weekday the weekly cadence is anchored to. */
  weekday: LighthouseWeekday
  /** Minimum delay between two PageSpeed Insights calls (0 = no delay). */
  rate_limit_ms: number
  timeout_seconds: number
  /** Google API key, empty on the anonymous quota. */
  api_key: string
}

/** Payload of PUT /api/admin/lighthouse (the retention is optional). */
export type LighthouseSettingsPayload = LighthouseSettings & { retention_days?: number }

/** What the two web performance tables hold. */
export interface LighthouseStats {
  /** How many monitors have a stored score. */
  measuring: number
  /** How many history rows exist. */
  runs: number
  oldest?: string
  newest?: string
}

/** Response of GET /api/admin/lighthouse. */
export interface LighthouseSettingsResponse {
  settings: LighthouseSettings
  defaults: LighthouseSettings
  /** Every accepted cadence, in the order the settings page offers them. */
  intervals: LighthouseInterval[]
  /** Every weekday a weekly cadence can be anchored to. */
  weekdays: LighthouseWeekday[]
  last_run_day: number
  next_run: string
  retention_days: number
  retention_max: number
  retention_default: number
  stats: LighthouseStats
}

/** Response of GET /api/admin/lighthouse/monitors. */
export interface LighthouseMonitorsResponse {
  monitors: Monitor[]
  count: number
  stats: LighthouseStats
  /**
   * Cadence of a monitor that carries none: the page renders it as the
   * effective cadence of such a monitor, which is what the backend applies.
   */
  interval_default: LighthouseInterval
  retention_days: number
  next_run: string
}

/**
 * Response of GET /api/admin/lighthouse/monitors/:id/history. The endpoint takes
 * an optional ?limit=N and returns the N newest runs, oldest first.
 */
export interface LighthouseHistoryResponse {
  monitor_id: number
  runs: LighthouseRun[]
  count: number
}

/** Response of POST /api/admin/lighthouse/monitors/:id/run. */
export interface LighthouseRunResult {
  ran: boolean
  at: string
  /** The newest observation (the endpoint always reported one). */
  result?: LighthouseResult
  /**
   * Every observation the monitor now has, keyed by run: a monitor that measures
   * both carries two entries (mobile and desktop).
   */
  results?: Record<string, LighthouseResult>
}

/** Response of POST /api/admin/lighthouse/purge. */
export interface LighthousePurgeResult {
  deleted: number
  days: number
  before: string
}

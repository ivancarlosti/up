import { formatDateTime, formatDuration, formatInterval, formatLatency, formatUptime } from './format'
import type {
  Monitor,
  MonitorIncident,
  MonitorReportResponse,
  ReportTimelineSlot,
  StatusTransition,
} from './types'

/** Translator signature compatible with the `t` of vue-i18n. */
export type ReportTranslator = (key: string, params?: Record<string, unknown>) => string

export interface ReportOptions {
  t: ReportTranslator
  locale: string
  appName: string
  version: string
  dir?: 'ltr' | 'rtl'
}

/** monitorTarget renders the probe target exactly like the single monitor page. */
export function monitorTarget(monitor: Monitor): string {
  const config = monitor.config ?? {}
  switch (monitor.type) {
    case 'tcp':
      return `${config.host ?? ''}:${config.port ?? ''}`
    case 'dns':
      return `${config.record_type ?? ''} ${config.hostname ?? ''} @${config.resolver_server ?? ''}`.trim()
    case 'ssl':
      return `${config.host ?? ''}:${config.port ?? 443}`
    default:
      return config.url ?? ''
  }
}

function escapeHtml(value: unknown): string {
  return String(value ?? '').replace(/[&<>"']/g, (character) => {
    switch (character) {
      case '&':
        return '&amp;'
      case '<':
        return '&lt;'
      case '>':
        return '&gt;'
      case '"':
        return '&quot;'
      default:
        return '&#39;'
    }
  })
}

function safeStatus(status: string | undefined): string {
  switch (status) {
    case 'up':
    case 'down':
    case 'degraded':
    case 'pending':
    case 'maintenance':
      return status
    default:
      return 'unknown'
  }
}

function statusLabel(t: ReportTranslator, status: string | undefined): string {
  return status ? t(`status.${status}`) : t('report.noData')
}

function statusDot(status: string | undefined): string {
  return `<span class="dot st-${safeStatus(status)}"></span>`
}

function statusPill(t: ReportTranslator, status: string | undefined): string {
  const tone = safeStatus(status)
  return `<span class="status-pill tone-${tone}">${statusDot(status)}${escapeHtml(statusLabel(t, status))}</span>`
}

function formatSpan(seconds: number | undefined | null): string {
  if (!seconds || seconds <= 0) return '0s'
  const formatted = formatDuration(seconds)
  return formatted === '—' ? '0s' : formatted
}

function transitionRow(t: ReportTranslator, locale: string, transition: StatusTransition): string {
  const code = transition.status_code ? String(transition.status_code) : '—'
  return `<tr>
    <td class="nowrap">${escapeHtml(formatDateTime(transition.at, locale))}</td>
    <td class="nowrap">${statusPill(t, transition.from)}<span class="arrow">→</span>${statusPill(t, transition.to)}</td>
    <td class="nowrap tabular">${escapeHtml(formatSpan(transition.duration_seconds))}</td>
    <td class="nowrap tabular">${escapeHtml(transition.checks)}</td>
    <td class="nowrap tabular">${escapeHtml(formatLatency(transition.latency_ms))}</td>
    <td class="nowrap tabular">${escapeHtml(code)}</td>
    <td class="nowrap">${escapeHtml(transition.node_id || '—')}</td>
    <td class="message-cell">${escapeHtml(transition.message || '—')}</td>
  </tr>`
}

function failureRows(t: ReportTranslator, locale: string, incident: MonitorIncident): string {
  if (!incident.failures?.length) return ''
  const rows = incident.failures
    .map(
      (failure) => `<tr>
        <td class="nowrap tabular">${escapeHtml(failure.count)}</td>
        <td class="nowrap tabular">${escapeHtml(failure.status_code || '—')}</td>
        <td class="message-cell">${escapeHtml(failure.message || '—')}</td>
        <td class="nowrap">${escapeHtml(formatDateTime(failure.first_at, locale))}</td>
        <td class="nowrap">${escapeHtml(formatDateTime(failure.last_at, locale))}</td>
      </tr>`,
    )
    .join('')
  return `<div class="subtable-wrap">
    <p class="mini-title">${escapeHtml(t('report.failuresBreakdown'))}</p>
    <table class="data compact">
      <thead><tr>
        <th>${escapeHtml(t('report.count'))}</th>
        <th>${escapeHtml(t('report.statusCode'))}</th>
        <th>${escapeHtml(t('monitorDetail.message'))}</th>
        <th>${escapeHtml(t('report.firstSeen'))}</th>
        <th>${escapeHtml(t('report.lastSeen'))}</th>
      </tr></thead>
      <tbody>${rows}</tbody>
    </table>
  </div>`
}

function incidentCard(
  t: ReportTranslator,
  locale: string,
  incident: MonitorIncident,
  index: number,
  total: number,
): string {
  const recovered = incident.recovered_at
  const recovery = recovered
    ? `<div class="detail-block recovery">
        <p class="mini-title"><span class="st-dot st-up"></span>${escapeHtml(t('report.recovery'))} · ${escapeHtml(formatDateTime(recovered, locale))}</p>
        <p class="detail-line">
          ${statusPill(t, 'up')}
          <span class="muted">${escapeHtml(t('report.latency'))}:</span> <span class="tabular">${escapeHtml(formatLatency(incident.recovery_latency_ms ?? 0))}</span>
          <span class="muted">${escapeHtml(t('report.statusCode'))}:</span> <span class="tabular">${escapeHtml(incident.recovery_status_code || '—')}</span>
          ${incident.recovery_node_id ? `<span class="muted">${escapeHtml(t('report.node'))}:</span> ${escapeHtml(incident.recovery_node_id)}` : ''}
        </p>
        <p class="message-box">${escapeHtml(incident.recovery_message || '—')}</p>
      </div>`
    : `<div class="detail-block recovery ongoing">
        <p class="mini-title"><span class="st-dot st-down"></span>${escapeHtml(t('report.ongoing'))}</p>
        <p class="detail-line muted">${escapeHtml(t('report.stillDown'))}</p>
      </div>`
  const number = total - index
  return `<article class="incident ${incident.ongoing ? 'is-ongoing' : ''}">
    <div class="incident-head">
      <div class="incident-title">
        <span class="badge ${incident.ongoing ? 'tone-down' : 'tone-neutral'}">${escapeHtml(t('report.outage'))} #${number}</span>
        ${incident.ongoing ? `<span class="badge tone-down">${escapeHtml(t('report.ongoing'))}</span>` : ''}
        <span class="incident-when">${escapeHtml(formatDateTime(incident.started_at, locale))}${recovered ? ` → ${escapeHtml(formatDateTime(recovered, locale))}` : ''}</span>
      </div>
      <div class="incident-metrics">
        <span><strong class="tabular">${escapeHtml(formatSpan(incident.duration_seconds))}</strong> ${escapeHtml(t('report.duration'))}</span>
        <span><strong class="tabular">${escapeHtml(incident.failed_checks)}</strong> ${escapeHtml(t('report.failedCheckCount'))}</span>
      </div>
    </div>
    <div class="incident-body">
      <div class="detail-block failure">
        <p class="mini-title"><span class="st-dot st-down"></span>${escapeHtml(t('report.failure'))} · ${escapeHtml(formatDateTime(incident.started_at, locale))}</p>
        <p class="detail-line">
          ${statusPill(t, 'down')}
          <span class="muted">${escapeHtml(t('report.latency'))}:</span> <span class="tabular">${escapeHtml(formatLatency(incident.latency_ms))}</span>
          <span class="muted">${escapeHtml(t('report.statusCode'))}:</span> <span class="tabular">${escapeHtml(incident.status_code || '—')}</span>
          ${incident.node_id ? `<span class="muted">${escapeHtml(t('report.node'))}:</span> ${escapeHtml(incident.node_id)}` : ''}
        </p>
        <p class="message-box">${escapeHtml(incident.message || '—')}</p>
      </div>
      ${recovery}
      ${failureRows(t, locale, incident)}
    </div>
  </article>`
}

function timelineHtml(t: ReportTranslator, locale: string, timeline: ReportTimelineSlot[]): string {
  if (!timeline.length) return `<p class="empty">${escapeHtml(t('report.noData'))}</p>`
  const bars = timeline
    .map((slot, index) => {
      const status = slot.status || ''
      const label = status
        ? statusLabel(t, status)
        : t('report.noData')
      const start = formatDateTime(slot.start, locale)
      const end = formatDateTime(slot.end, locale)
      const title = `${start} – ${end} · ${label}`
      const align = index === 0 ? 'first' : index === timeline.length - 1 ? 'last' : ''
      return `<span class="slot st-${safeStatus(status)} ${align}" title="${escapeHtml(title)}"></span>`
    })
    .join('')
  return `<div class="timeline">
    <div class="timeline-track">${bars}</div>
    <div class="timeline-labels">
      <span>${escapeHtml(formatDateTime(timeline[0]?.start, locale))}</span>
      <span>${escapeHtml(formatDateTime(timeline[timeline.length - 1]?.end, locale))}</span>
    </div>
    <div class="legend">
      <span>${statusDot('up')}${escapeHtml(t('report.legendUp'))}</span>
      <span>${statusDot('down')}${escapeHtml(t('report.legendDown'))}</span>
      <span>${statusDot('pending')}${escapeHtml(t('report.legendPending'))}</span>
      <span>${statusDot('maintenance')}${escapeHtml(t('report.legendMaintenance'))}</span>
      <span>${statusDot('unknown')}${escapeHtml(t('report.legendEmpty'))}</span>
    </div>
  </div>`
}

function detailsHtml(t: ReportTranslator, locale: string, monitor: Monitor): string {
  const rows: [string, string][] = []
  rows.push([t('report.type'), escapeHtml(monitor.type)])
  rows.push([t('report.target'), escapeHtml(monitorTarget(monitor) || '—')])
  rows.push([t('report.state'), escapeHtml(monitor.active ? t('report.active') : t('report.paused'))])
  rows.push([t('common.description'), escapeHtml(monitor.description || '—')])
  rows.push([t('report.group'), escapeHtml(monitor.group_name || t('monitor.noGroup'))])
  if (monitor.template_name) rows.push([t('report.template'), escapeHtml(monitor.template_name)])
  rows.push([t('common.tags'), escapeHtml(monitor.tags || '—')])
  rows.push([t('report.interval'), escapeHtml(formatInterval(monitor.interval_seconds))])
  rows.push([t('report.timeout'), `${escapeHtml(monitor.timeout_seconds)}s`])
  rows.push([t('report.retries'), escapeHtml(monitor.retries)])
  rows.push([t('report.createdAt'), escapeHtml(formatDateTime(monitor.created_at, locale))])
  rows.push([t('report.lastCheck'), escapeHtml(formatDateTime(monitor.last_check_at, locale))])
  if (monitor.certificate) {
    rows.push([
      t('report.certificate'),
      `${escapeHtml(monitor.certificate.subject)} · ${escapeHtml(t('certificate.daysLeft', { days: monitor.certificate.days_left }))}`,
    ])
  }
  if (monitor.domain) {
    rows.push([
      t('report.domain'),
      `${escapeHtml(monitor.domain.domain)} · ${
        monitor.domain.status === 'ok'
          ? escapeHtml(t('domain.daysLeft', { days: monitor.domain.days_left }))
          : escapeHtml(monitor.domain.status)
      }`,
    ])
  }
  const cells = rows
    .map(
      ([label, value]) => `<div class="detail-item">
        <dt>${escapeHtml(label)}</dt>
        <dd>${value}</dd>
      </div>`,
    )
    .join('')
  const votes = monitor.votes ?? []
  const votesTable = votes.length
    ? `<div class="subtable-wrap">
        <p class="mini-title">${escapeHtml(t('report.votes'))}</p>
        <table class="data compact">
          <thead><tr>
            <th>${escapeHtml(t('monitorDetail.node'))}</th>
            <th>${escapeHtml(t('common.status'))}</th>
            <th>${escapeHtml(t('common.latency'))}</th>
            <th>${escapeHtml(t('monitorDetail.message'))}</th>
          </tr></thead>
          <tbody>${votes
            .map(
              (vote) => `<tr>
                <td>${escapeHtml(vote.node_name || vote.node_id)}${vote.online ? '' : ` <span class="muted">(${escapeHtml(t('monitorDetail.offline'))})</span>`}</td>
                <td>${statusPill(t, vote.status)}</td>
                <td class="nowrap tabular">${escapeHtml(formatLatency(vote.latency_ms))}</td>
                <td class="message-cell">${escapeHtml(vote.message || '—')}</td>
              </tr>`,
            )
            .join('')}</tbody>
        </table>
      </div>`
    : ''
  return `<dl class="detail-grid">${cells}</dl>${votesTable}`
}

/**
 * renderMonitorReport builds the self contained, print ready HTML of a monitor
 * report. The stylesheet is inline so the opened tab can be printed (or saved as
 * PDF) and downloaded as one file without any external asset.
 */
export function renderMonitorReport(data: MonitorReportResponse, options: ReportOptions): string {
  const { t, locale, appName, version, dir = 'ltr' } = options
  const { monitor, report } = data
  const stats = report.stats
  const summary = report.summary
  const generatedAt = new Date().toISOString()
  const periodDescription =
    report.retention_days > 0
      ? t('report.periodRetention', { days: report.retention_days })
      : t('report.periodAll')
  const periodRange = t('report.periodRange', {
    from: formatDateTime(report.since, locale),
    to: formatDateTime(report.until, locale),
  })
  const currentSince = report.current_since
    ? t('report.currentSince', { time: formatDateTime(report.current_since, locale) })
    : ''

  const metrics: [string, string, string][] = [
    [t('report.uptime'), formatUptime(stats.uptime), t('monitorDetail.samples', { count: stats.total })],
    [
      t('report.checks'),
      String(stats.total),
      t('report.checksBreakdown', { up: stats.up, down: stats.down, pending: stats.pending }),
    ],
    [t('report.avgLatency'), formatLatency(stats.avg_ms), t('report.p95Value', { value: formatLatency(stats.p95_ms) })],
    [
      t('report.minMax'),
      `${formatLatency(stats.min_ms)} / ${formatLatency(stats.max_ms)}`,
      t('report.p95Value', { value: formatLatency(stats.p95_ms) }),
    ],
    [
      t('report.outages'),
      String(summary.outages),
      t('report.failedChecksCount', { count: summary.failed_checks }),
    ],
    [
      t('report.downtime'),
      formatSpan(summary.downtime_seconds),
      t('report.longestOutageValue', { value: formatSpan(summary.longest_outage_seconds) }),
    ],
    [
      t('report.avgRecovery'),
      formatSpan(summary.average_recovery_seconds),
      t('report.recoveries', { count: summary.outages - report.incidents.filter((incident) => incident.ongoing).length }),
    ],
    [
      t('report.transitionsCountLabel'),
      String(summary.transitions),
      t('report.currentStatusValue', { status: statusLabel(t, report.current_status) }),
    ],
  ]
  const metricCards = metrics
    .map(
      ([label, value, caption]) => `<div class="metric">
        <p class="metric-label">${escapeHtml(label)}</p>
        <p class="metric-value tabular">${escapeHtml(value)}</p>
        <p class="metric-caption">${escapeHtml(caption)}</p>
      </div>`,
    )
    .join('')

  const incidents = report.incidents.length
    ? report.incidents.map((incident, index) => incidentCard(t, locale, incident, index, report.incidents.length)).join('')
    : `<p class="empty success">${escapeHtml(t('report.noIncidents'))}</p>`

  const transitions = report.transitions.length
    ? `<div class="table-wrap">
        <table class="data">
          <thead><tr>
            <th>${escapeHtml(t('report.when'))}</th>
            <th>${escapeHtml(t('report.transition'))}</th>
            <th>${escapeHtml(t('report.previousDuration'))}</th>
            <th>${escapeHtml(t('report.checksInState'))}</th>
            <th>${escapeHtml(t('report.latency'))}</th>
            <th>${escapeHtml(t('report.statusCode'))}</th>
            <th>${escapeHtml(t('report.node'))}</th>
            <th>${escapeHtml(t('monitorDetail.message'))}</th>
          </tr></thead>
          <tbody>${report.transitions.map((transition) => transitionRow(t, locale, transition)).join('')}</tbody>
        </table>
      </div>`
    : `<p class="empty">${escapeHtml(t('report.noTransitions'))}</p>`

  const tags = monitor.tags
    ? monitor.tags
        .split(',')
        .map((tag) => tag.trim())
        .filter(Boolean)
        .map((tag) => `<span class="badge tone-neutral">${escapeHtml(tag)}</span>`)
        .join('')
    : ''

  const title = `${monitor.name} · ${t('report.title')}`
  const filename = `up-report-${monitor.id}-${monitor.name.replace(/[^a-zA-Z0-9._-]+/g, '-').replace(/^-+|-+$/g, '') || 'monitor'}.html`
  const filenameJson = JSON.stringify(filename)

  return `<!doctype html>
<html lang="${escapeHtml(locale)}" dir="${escapeHtml(dir)}">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>${escapeHtml(title)}</title>
<style>
  :root {
    --bg: #f3f5f9; --paper: #ffffff; --text: #111827; --muted: #6b7280;
    --border: #e5e7eb; --soft: #f8fafc; --primary: #4f46e5;
    --up: #16a34a; --down: #dc2626; --degraded: #d97706;
    --pending: #64748b; --maintenance: #0284c7; --unknown: #cbd5e1;
  }
  * { box-sizing: border-box; }
  html, body { margin: 0; padding: 0; }
  body {
    background: var(--bg); color: var(--text);
    font-family: ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif;
    font-size: 13px; line-height: 1.5; -webkit-font-smoothing: antialiased;
  }
  .toolbar {
    position: sticky; top: 0; z-index: 10; display: flex; align-items: center; justify-content: space-between;
    gap: 12px; padding: 10px 20px; background: rgba(255,255,255,.94); border-bottom: 1px solid var(--border);
    backdrop-filter: blur(8px);
  }
  .toolbar-title { font-size: 12px; font-weight: 600; color: var(--muted); }
  .toolbar-actions { display: flex; gap: 8px; }
  button {
    font: inherit; font-size: 12px; font-weight: 500; border-radius: 8px; padding: 7px 12px; cursor: pointer;
    border: 1px solid var(--border); background: #fff; color: var(--text);
  }
  button.primary { background: var(--primary); border-color: var(--primary); color: #fff; }
  button:hover { filter: brightness(.97); }
  .paper { max-width: 1080px; margin: 24px auto 48px; padding: 0 20px; }
  .card {
    background: var(--paper); border: 1px solid var(--border); border-radius: 14px;
    box-shadow: 0 1px 2px rgba(15,23,42,.04); padding: 22px; margin-bottom: 18px;
  }
  .report-head { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 16px; align-items: flex-start; }
  .brand { display: inline-flex; align-items: center; gap: 8px; font-size: 12px; color: var(--muted); }
  .brand-mark {
    display: inline-flex; align-items: center; justify-content: center; width: 26px; height: 26px;
    border-radius: 8px; background: var(--primary); color: #fff; font-size: 11px; font-weight: 700;
  }
  h1 { margin: 10px 0 4px; font-size: 24px; line-height: 1.2; letter-spacing: -.02em; }
  .target { margin: 0; color: var(--muted); font-size: 12px; word-break: break-all; }
  .head-badges { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-top: 10px; }
  .head-meta { text-align: end; display: flex; flex-direction: column; align-items: flex-end; gap: 6px; }
  .generated { font-size: 11px; color: var(--muted); }
  .period { font-size: 12px; color: var(--text); font-weight: 500; }
  .period-sub { font-size: 11px; color: var(--muted); }
  .section-head { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 8px; align-items: baseline; margin-bottom: 14px; }
  h2 { margin: 0; font-size: 14px; font-weight: 600; letter-spacing: -.01em; }
  .section-desc { margin: 4px 0 0; font-size: 11px; color: var(--muted); }
  .metric-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(155px, 1fr)); gap: 12px; }
  .metric { border: 1px solid var(--border); border-radius: 10px; padding: 12px 14px; background: var(--paper); }
  .metric-label { margin: 0; font-size: 10px; font-weight: 600; text-transform: uppercase; letter-spacing: .05em; color: var(--muted); }
  .metric-value { margin: 7px 0 0; font-size: 21px; font-weight: 650; line-height: 1.1; }
  .metric-caption { margin: 6px 0 0; font-size: 11px; color: var(--muted); }
  .tabular { font-variant-numeric: tabular-nums; }
  .status-pill {
    display: inline-flex; align-items: center; gap: 5px; padding: 2px 8px; border-radius: 999px;
    font-size: 11px; font-weight: 600; border: 1px solid transparent; white-space: nowrap;
  }
  .tone-up { background: rgba(22,163,74,.12); color: var(--up); }
  .tone-down { background: rgba(220,38,38,.11); color: var(--down); }
  .tone-degraded { background: rgba(217,119,6,.15); color: var(--degraded); }
  .tone-pending { background: rgba(100,116,139,.13); color: var(--pending); }
  .tone-maintenance { background: rgba(2,132,199,.13); color: var(--maintenance); }
  .tone-unknown, .tone-neutral { background: var(--soft); color: var(--muted); border-color: var(--border); }
  .badge {
    display: inline-flex; align-items: center; gap: 4px; padding: 2px 8px; border-radius: 999px;
    font-size: 11px; font-weight: 500; border: 1px solid transparent; white-space: nowrap;
  }
  .dot, .st-dot { display: inline-block; width: 7px; height: 7px; border-radius: 999px; flex: 0 0 auto; background: var(--unknown); }
  .st-up { background-color: var(--up); }
  .st-down { background-color: var(--down); }
  .st-degraded { background-color: var(--degraded); }
  .st-pending { background-color: var(--pending); }
  .st-maintenance { background-color: var(--maintenance); }
  .st-unknown, .st- { background-color: var(--unknown); }
  .timeline-track {
    display: flex; align-items: stretch; gap: 2px; height: 34px; padding: 3px;
    border-radius: 8px; background: var(--soft); border: 1px solid var(--border);
  }
  .timeline-track .slot { flex: 1 1 0; min-width: 2px; border-radius: 2px; background: var(--unknown); }
  .timeline-track .slot.st- { background: #e2e8f0; }
  .timeline-labels { display: flex; justify-content: space-between; margin-top: 6px; font-size: 10px; color: var(--muted); }
  .legend { display: flex; flex-wrap: wrap; gap: 14px; margin-top: 12px; font-size: 11px; color: var(--muted); }
  .legend span { display: inline-flex; align-items: center; gap: 5px; }
  .incident { border: 1px solid var(--border); border-radius: 12px; padding: 16px; margin-bottom: 12px; background: var(--paper); }
  .incident:last-child { margin-bottom: 0; }
  .incident.is-ongoing { border-color: rgba(220,38,38,.35); }
  .incident-head { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 10px; align-items: center; margin-bottom: 12px; }
  .incident-title { display: flex; flex-wrap: wrap; align-items: center; gap: 7px; }
  .incident-when { font-size: 12px; color: var(--muted); }
  .incident-metrics { display: flex; gap: 14px; font-size: 11px; color: var(--muted); }
  .incident-metrics strong { color: var(--text); font-weight: 600; }
  .incident-body { display: grid; gap: 10px; }
  .detail-block { border-radius: 10px; background: var(--soft); padding: 12px 14px; border: 1px solid var(--border); }
  .detail-block.failure { border-color: rgba(220,38,38,.2); }
  .detail-block.recovery { border-color: rgba(22,163,74,.2); }
  .mini-title { margin: 0 0 8px; display: flex; align-items: center; gap: 6px; font-size: 11px; font-weight: 600; color: var(--text); }
  .detail-line { margin: 0 0 8px; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; font-size: 11px; }
  .muted { color: var(--muted); }
  .message-box {
    margin: 0; padding: 8px 10px; border-radius: 7px; border: 1px solid var(--border); background: var(--paper);
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 11px; word-break: break-word;
  }
  .table-wrap { overflow-x: auto; }
  .subtable-wrap { margin-top: 12px; overflow-x: auto; }
  table.data { width: 100%; border-collapse: collapse; font-size: 12px; }
  table.data th {
    text-align: start; font-size: 10px; text-transform: uppercase; letter-spacing: .04em; color: var(--muted);
    font-weight: 600; padding: 8px 10px; border-bottom: 1px solid var(--border); white-space: nowrap;
  }
  table.data td { padding: 9px 10px; border-bottom: 1px solid rgba(229,231,235,.7); vertical-align: top; }
  table.data tbody tr:last-child td { border-bottom: 0; }
  table.data.compact td, table.data.compact th { padding: 7px 8px; }
  .message-cell { min-width: 220px; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 11px; word-break: break-word; }
  .nowrap { white-space: nowrap; }
  .arrow { display: inline-block; margin: 0 6px; color: var(--muted); }
  .empty { margin: 0; padding: 16px; border-radius: 10px; background: var(--soft); color: var(--muted); text-align: center; }
  .empty.success { color: var(--up); background: rgba(22,163,74,.07); }
  .detail-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px 18px; margin: 0; }
  .detail-item dt { font-size: 10px; font-weight: 600; text-transform: uppercase; letter-spacing: .04em; color: var(--muted); }
  .detail-item dd { margin: 3px 0 0; font-size: 12px; word-break: break-word; }
  footer { text-align: center; font-size: 11px; color: var(--muted); padding: 8px 0 24px; }
  @media (max-width: 640px) {
    .toolbar { padding: 8px 12px; flex-wrap: wrap; }
    .paper { margin-top: 14px; padding: 0 12px; }
    .card { padding: 16px; }
    .head-meta { text-align: start; align-items: flex-start; }
  }
  @media print {
    @page { margin: 12mm; }
    body { background: #fff; font-size: 11px; -webkit-print-color-adjust: exact; print-color-adjust: exact; }
    .toolbar { display: none !important; }
    .paper { max-width: none; margin: 0; padding: 0; }
    .card { box-shadow: none; border-radius: 10px; padding: 16px; break-inside: avoid-page; }
    .incident { break-inside: avoid-page; }
    .timeline-track, .status-pill, .badge, .dot, .st-dot, .slot { -webkit-print-color-adjust: exact; print-color-adjust: exact; }
  }
</style>
</head>
<body>
<div class="toolbar">
  <span class="toolbar-title">${escapeHtml(appName)} · ${escapeHtml(t('report.title'))}</span>
  <div class="toolbar-actions">
    <button type="button" onclick="window.print()">${escapeHtml(t('report.print'))}</button>
    <button type="button" class="primary" onclick="downloadReport()">${escapeHtml(t('report.download'))}</button>
  </div>
</div>
<main class="paper">
  <section class="card">
    <div class="report-head">
      <div>
        <span class="brand"><span class="brand-mark">${escapeHtml(appName.slice(0, 2).toUpperCase())}</span>${escapeHtml(appName)} · ${escapeHtml(t('report.title'))}</span>
        <h1>${escapeHtml(monitor.name)}</h1>
        <p class="target">${escapeHtml(monitorTarget(monitor))}</p>
        <div class="head-badges">
          ${statusPill(t, report.current_status || monitor.status)}
          <span class="badge tone-neutral">${escapeHtml(monitor.type)}</span>
          ${monitor.group_name ? `<span class="badge tone-neutral">${escapeHtml(monitor.group_name)}</span>` : ''}
          ${monitor.template_name ? `<span class="badge tone-neutral">${escapeHtml(monitor.template_name)}</span>` : ''}
          ${tags}
        </div>
        ${currentSince ? `<p class="period-sub" style="margin:10px 0 0">${escapeHtml(currentSince)}</p>` : ''}
      </div>
      <div class="head-meta">
        <span class="generated">${escapeHtml(t('report.generatedAt', { time: formatDateTime(generatedAt, locale) }))}</span>
        <span class="period">${escapeHtml(periodDescription)}</span>
        <span class="period-sub">${escapeHtml(periodRange)}</span>
      </div>
    </div>
  </section>

  <section class="card">
    <div class="section-head">
      <div>
        <h2>${escapeHtml(t('report.summary'))}</h2>
      </div>
    </div>
    <div class="metric-grid">${metricCards}</div>
  </section>

  <section class="card">
    <div class="section-head">
      <div>
        <h2>${escapeHtml(t('report.timeline'))}</h2>
        <p class="section-desc">${escapeHtml(t('report.timelineHint'))}</p>
      </div>
    </div>
    ${timelineHtml(t, locale, report.timeline)}
  </section>

  <section class="card">
    <div class="section-head">
      <div>
        <h2>${escapeHtml(t('report.incidents'))}</h2>
        <p class="section-desc">${escapeHtml(t('report.incidentsDescription'))}</p>
      </div>
      <span class="badge tone-neutral">${escapeHtml(t('report.incidentCount', { count: report.incidents.length }))}</span>
    </div>
    ${incidents}
  </section>

  <section class="card">
    <div class="section-head">
      <div>
        <h2>${escapeHtml(t('report.transitions'))}</h2>
        <p class="section-desc">${escapeHtml(t('report.transitionsDescription'))}</p>
      </div>
      <span class="badge tone-neutral">${escapeHtml(t('report.transitionCount', { count: report.transitions.length }))}</span>
    </div>
    ${transitions}
  </section>

  <section class="card">
    <div class="section-head">
      <div>
        <h2>${escapeHtml(t('report.monitorDetails'))}</h2>
      </div>
    </div>
    ${detailsHtml(t, locale, monitor)}
  </section>

  <footer>${escapeHtml(t('report.footer', { app: appName, version, monitor: monitor.name }))}</footer>
</main>
<script>
function downloadReport() {
  var clone = document.documentElement.cloneNode(true);
  var toolbar = clone.querySelector('.toolbar');
  if (toolbar) toolbar.remove();
  var scripts = clone.querySelectorAll('script');
  for (var i = 0; i < scripts.length; i++) scripts[i].remove();
  var html = '<!doctype html>\\n' + clone.outerHTML;
  var blob = new Blob([html], { type: 'text/html;charset=utf-8' });
  var link = document.createElement('a');
  link.href = URL.createObjectURL(blob);
  link.download = ${filenameJson};
  document.body.appendChild(link);
  link.click();
  link.remove();
  setTimeout(function () { URL.revokeObjectURL(link.href); }, 1000);
}
</script>
</body>
</html>`
}

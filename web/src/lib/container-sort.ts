import type { SortDirection } from './sort'
import { loadTableSort, toggleTableSort } from './table-sort'
import type { TableSortState } from './table-sort'

/**
 * Sorting of the two container tables.
 *
 * The same comparators serve the "all containers" tab (rows carry the name of
 * their machine) and the container list of one machine's detail page (the rows
 * are the snapshot alone). The comparator reads a structural type instead of
 * either model, so a row with or without `system_name` sorts the same way and the
 * `system` column is simply not offered where it would be empty.
 *
 * The state, the storage and the toggle follow lib/table-sort.ts, exactly like the
 * monitors and the systems tables: a column an operator picked survives a reload,
 * and a hand edited value falls back to the default instead of breaking the page.
 */

/** The columns of the "all containers" table. */
export type ContainerSortKey = 'name' | 'system' | 'uptime' | 'health' | 'update' | 'cpu' | 'memory' | 'network'

/** The columns of the container list of one machine (no `system`: they share it). */
export type SystemContainerSortKey = Exclude<ContainerSortKey, 'system'>

/** Every row the comparators accept (the snapshot alone, or with its machine). */
export interface SortableContainer {
  name: string
  /** Filled only by the "all containers" read. */
  system_name?: string
  status?: string
  health?: string
  update_available?: boolean
  cpu: number
  mem_mb: number
  net_sent: number
  net_recv: number
}

/** The sort state of the "all containers" table. */
export type ContainerSortState = TableSortState<ContainerSortKey>

/** The sort state of the container list of one machine. */
export type SystemContainerSortState = TableSortState<SystemContainerSortKey>

/** The columns accepted by loadContainerSort (guards a hand edited value). */
export const containerSortKeys: ContainerSortKey[] = [
  'name',
  'system',
  'uptime',
  'health',
  'update',
  'cpu',
  'memory',
  'network',
]

/** The columns accepted by loadSystemContainerSort. */
export const systemContainerSortKeys: SystemContainerSortKey[] = [
  'name',
  'uptime',
  'health',
  'update',
  'cpu',
  'memory',
  'network',
]

/** The key the "all containers" table remembers its sort in. */
export const containerSortStorageKey = 'up.systems.containers.sort'

/** The key the detail page remembers its container sort in. */
export const systemContainerSortStorageKey = 'up.systems.detail.containers.sort'

/** The default order: by name, ascending, like every other table of the project. */
export const defaultContainerSort: ContainerSortState = { key: 'name', direction: 'asc' }

/** The default order of the container list of one machine. */
export const defaultSystemContainerSort: SystemContainerSortState = { key: 'name', direction: 'asc' }

/**
 * containerUptimeSeconds reads the human status Docker reports as a number of seconds.
 *
 * The agent sends strings such as "Up 2 days", "Up About a minute" or
 * "Exited (0) 3 hours ago", not the state field. A container that is not
 * running has no uptime (-1) so ascending puts the stopped ones first and
 * descending puts the longest running ones first.
 */
export function containerUptimeSeconds(status?: string): number {
  const value = (status ?? '').trim().toLowerCase()
  if (value === '') return -1
  if (value === 'running' || value === 'up') return 1
  if (!value.startsWith('up')) return -1
  const text = value.slice(2).trim()
  if (text.startsWith('less than a second')) return 1
  if (text.startsWith('about a minute')) return 60
  if (text.startsWith('about an hour')) return 3600
  const match = text.match(/^(?:about )?(\d+(?:\.\d+)?)\s*(second|minute|hour|day|week|month|year)s?/)
  if (!match) return 1
  const multipliers: Record<string, number> = {
    second: 1,
    minute: 60,
    hour: 3600,
    day: 86400,
    week: 604800,
    month: 2592000,
    year: 31536000,
  }
  return Number(match[1]) * multipliers[match[2]]
}

/**
 * healthRank orders the health verdicts good to bad, with no health check last,
 * so whichever direction the operator picks the unhealthy ones stay together.
 */
function healthRank(health?: string): number {
  const value = (health ?? '').trim().toLowerCase()
  if (value === 'healthy') return 0
  if (value === 'starting') return 1
  if (value === 'unhealthy') return 2
  return 3
}

/** compareContainers orders two rows for a column. */
export function compareContainers(
  a: SortableContainer,
  b: SortableContainer,
  key: ContainerSortKey,
  direction: SortDirection,
  locale: string,
): number {
  const sign = direction === 'asc' ? 1 : -1
  const byName = () => a.name.localeCompare(b.name, locale)
  const bySystem = () => (a.system_name ?? '').localeCompare(b.system_name ?? '', locale) || byName()

  switch (key) {
    case 'system':
      return sign * bySystem()
    case 'uptime':
      return sign * (containerUptimeSeconds(a.status) - containerUptimeSeconds(b.status)) || bySystem()
    case 'health':
      return sign * (healthRank(a.health) - healthRank(b.health)) || bySystem()
    case 'update':
      return sign * (Number(Boolean(a.update_available)) - Number(Boolean(b.update_available))) || bySystem()
    case 'cpu':
      return sign * (a.cpu - b.cpu) || bySystem()
    case 'memory':
      return sign * (a.mem_mb - b.mem_mb) || bySystem()
    case 'network':
      // The column renders both directions, so the sent counter orders it first
      // and the received one breaks the ties: a machine pushing a backup shows up
      // either way.
      return sign * (a.net_sent - b.net_sent) || sign * (a.net_recv - b.net_recv) || bySystem()
    default:
      return sign * bySystem()
  }
}

/** sortContainers returns a sorted copy (the store list is never mutated). */
export function sortContainers<T extends SortableContainer>(
  rows: T[],
  key: ContainerSortKey,
  direction: SortDirection,
  locale: string,
): T[] {
  return [...rows].sort((a, b) => compareContainers(a, b, key, direction, locale))
}

/** loadContainerSort reads the stored state of the "all containers" table. */
export function loadContainerSort(): ContainerSortState {
  return loadTableSort({
    storageKey: containerSortStorageKey,
    keys: containerSortKeys,
    defaultKey: defaultContainerSort.key,
    defaultDirection: defaultContainerSort.direction,
  })
}

/** toggleContainerSort switches the column, or flips the direction of the current one. */
export function toggleContainerSort(current: ContainerSortState, key: ContainerSortKey): ContainerSortState {
  return toggleTableSort(current, key, containerSortStorageKey)
}

/** loadSystemContainerSort reads the stored state of one machine's container list. */
export function loadSystemContainerSort(): SystemContainerSortState {
  return loadTableSort({
    storageKey: systemContainerSortStorageKey,
    keys: systemContainerSortKeys,
    defaultKey: defaultSystemContainerSort.key,
    defaultDirection: defaultSystemContainerSort.direction,
  })
}

/** toggleSystemContainerSort switches the column of the detail page's list. */
export function toggleSystemContainerSort(
  current: SystemContainerSortState,
  key: SystemContainerSortKey,
): SystemContainerSortState {
  return toggleTableSort(current, key, systemContainerSortStorageKey)
}

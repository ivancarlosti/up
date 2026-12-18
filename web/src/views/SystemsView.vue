<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import {
  BellRing,
  Container as ContainerIcon,
  Copy,
  HardDrive,
  KeyRound,
  Plus,
  RefreshCw,
  Search,
  Server,
} from '@lucide/vue'
import Badge from '@/components/ui/Badge.vue'
import Button from '@/components/ui/Button.vue'
import Card from '@/components/ui/Card.vue'
import ConfirmDialog from '@/components/ui/ConfirmDialog.vue'
import Dialog from '@/components/ui/Dialog.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import Input from '@/components/ui/Input.vue'
import SortHeader from '@/components/ui/SortHeader.vue'
import SystemAlertsDialog from '@/components/systems/SystemAlertsDialog.vue'
import SystemDialog from '@/components/systems/SystemDialog.vue'
import SystemTable from '@/components/systems/SystemTable.vue'
import type { ContainerSortKey, ContainerSortState } from '@/lib/container-sort'
import { loadContainerSort, sortContainers, toggleContainerSort } from '@/lib/container-sort'
import { translateError } from '@/lib/errors'
import { formatBytes, formatDateTime, formatPercent } from '@/lib/format'
import type { SystemSortKey, SystemSortState } from '@/lib/system-sort'
import { loadSystemSort, sortSystems, systemAlerting, systemOverThreshold, toggleSystemSort } from '@/lib/system-sort'
import { containerRunning, useSystemStore } from '@/stores/systems'
import { useToastStore } from '@/stores/toast'
import type { System } from '@/lib/types-systems'

/**
 * SystemsView is the hardware monitoring page: the machines reported by the Beszel
 * agents, every container of every machine, and the SMART reports.
 *
 * The three tabs are one page (and one sidebar entry) because they are three views
 * of the same data: a disk belongs to a machine, a container belongs to a machine,
 * and an operator looking for "what is using the CPU" wants to move between them
 * without losing the context.
 */
const { t, locale } = useI18n()
const store = useSystemStore()
const toasts = useToastStore()

type Tab = 'systems' | 'containers' | 'smart'
const tab = ref<Tab>('systems')
const search = ref('')

/**
 * The summary boxes are filters, and they OVERLAP: a machine can be down and be
 * over its disk threshold at the same time, so the boxes are not a breakdown of
 * the same total. Clicking one filters the table to it; clicking it again clears
 * the filter, which is what makes the same seven boxes usable as the only
 * navigation of the page.
 */
type BoxKey = 'up' | 'pending' | 'down' | 'alerting' | 'cpu' | 'memory' | 'disk'
const box = ref<BoxKey | null>(null)

/** The sort of the table is remembered per browser (lib/table-sort.ts). */
const sort = ref<SystemSortState>(loadSystemSort())

/** The order of the "all containers" tab, remembered separately. */
const containerSort = ref<ContainerSortState>(loadContainerSort())

const dialogOpen = ref(false)
const editing = ref<System | null>(null)
const alertsOpen = ref(false)
const alertsTarget = ref<System | null>(null)
const confirmOpen = ref(false)
const pendingRemoval = ref<System | null>(null)
const rotateOpen = ref(false)
const rotateTarget = ref<System | null>(null)
const rotatedToken = ref<string | null>(null)

const tabs = computed(() => [
  { key: 'systems' as Tab, label: t('systems.tabSystems'), icon: Server, count: store.systems.length },
  { key: 'containers' as Tab, label: t('systems.tabContainers'), icon: ContainerIcon, count: store.containers.length },
  { key: 'smart' as Tab, label: t('systems.tabSmart'), icon: HardDrive, count: store.smart.length },
])

/** matches is the search predicate shared by the three tabs. */
function matches(values: (string | undefined | null)[], term: string): boolean {
  if (!term) return true
  return values.some((value) => (value ?? '').toLowerCase().includes(term))
}

/** inBox applies the summary box that is selected (all of them when none is). */
function inBox(system: System): boolean {
  switch (box.value) {
    case 'up':
      return system.status === 'up'
    case 'pending':
      return system.status === 'pending'
    case 'down':
      return system.status === 'down'
    case 'alerting':
      return systemAlerting(system)
    case 'cpu':
      return systemOverThreshold(system, 'cpu', store.overview)
    case 'memory':
      return systemOverThreshold(system, 'memory', store.overview)
    case 'disk':
      return systemOverThreshold(system, 'disk', store.overview)
    default:
      return true
  }
}

/** filteredSystems is the search and the selected box, before the sort. */
const filteredSystems = computed(() => {
  const term = search.value.trim().toLowerCase()
  return store.systems
    .filter((system) => matches([system.name, system.host, system.hostname, system.os_name], term))
    .filter(inBox)
})

/** sortedSystems is what the table renders. */
const sortedSystems = computed(() =>
  sortSystems(filteredSystems.value, sort.value.key, sort.value.direction, {
    locale: locale.value,
    overview: store.overview,
  }),
)

/** boxes is the summary row: the number of machines each box would show. */
const boxes = computed(() => [
  { key: 'up' as BoxKey, label: t('systems.summaryUp'), count: store.upCount, tone: 'text-status-up' },
  { key: 'pending' as BoxKey, label: t('systems.summaryPending'), count: store.pendingCount, tone: 'text-status-degraded' },
  { key: 'down' as BoxKey, label: t('systems.summaryDown'), count: store.downCount, tone: 'text-status-down' },
  { key: 'alerting' as BoxKey, label: t('systems.summaryAlerting'), count: store.alertingCount, tone: 'text-status-down' },
  { key: 'cpu' as BoxKey, label: t('systems.summaryHighCpu'), count: store.highCpuCount, tone: 'text-status-degraded' },
  { key: 'memory' as BoxKey, label: t('systems.summaryHighMemory'), count: store.highMemoryCount, tone: 'text-status-degraded' },
  { key: 'disk' as BoxKey, label: t('systems.summaryHighDisk'), count: store.highDiskCount, tone: 'text-status-degraded' },
])

/** toggleBox selects a box, or clears it when it is already selected. */
function toggleBox(key: BoxKey): void {
  box.value = box.value === key ? null : key
}

/** clearFilters drops the search and the selected box in one click. */
function clearFilters(): void {
  search.value = ''
  box.value = null
}

/** sortBy asks the table for a new order (and remembers it). */
function sortBy(key: SystemSortKey): void {
  sort.value = toggleSystemSort(sort.value, key)
}

const filteredContainers = computed(() => {
  const term = search.value.trim().toLowerCase()
  return store.containers.filter((container) =>
    matches([container.name, container.image, container.system_name, container.status], term),
  )
})

/** sortedContainers is what the containers tab renders. */
const sortedContainers = computed(() =>
  sortContainers(filteredContainers.value, containerSort.value.key, containerSort.value.direction, locale.value),
)

/** sortContainersBy asks the containers table for a new order (and remembers it). */
function sortContainersBy(key: ContainerSortKey): void {
  containerSort.value = toggleContainerSort(containerSort.value, key)
}

const filteredSmart = computed(() => {
  const term = search.value.trim().toLowerCase()
  return store.smart.filter(
    (report) =>
      matches([report.system_name], term) ||
      Object.values(report.disks ?? {}).some((disk) =>
        matches([disk.model_name, disk.serial_number, disk.disk_name], term),
      ),
  )
})

/** smartVariant colours a disk health verdict. */
function smartVariant(status?: string): 'success' | 'danger' | 'warning' {
  const verdict = (status ?? '').toUpperCase()
  if (verdict === 'PASSED' || verdict === 'OK' || verdict === 'GOOD') return 'success'
  if (verdict === '') return 'warning'
  return 'danger'
}

/**
 * healthVariant colours a container health verdict.
 *
 * It is a different vocabulary from S.M.A.R.T. (Docker says healthy / starting /
 * unhealthy), so folding the two into one helper painted every healthy container
 * red.
 */
function healthVariant(health?: string): 'success' | 'danger' | 'warning' {
  const verdict = (health ?? '').toLowerCase()
  if (verdict === 'healthy') return 'success'
  if (verdict === 'starting') return 'warning'
  return 'danger'
}
/** loadTab fetches what the active tab shows. */
async function loadTab(): Promise<void> {
  if (tab.value === 'containers') return store.loadContainers()
  if (tab.value === 'smart') return store.loadSmart()
  await Promise.all([store.load(), store.loadOverview()])
}

function switchTab(next: Tab): void {
  tab.value = next
  search.value = ''
  box.value = null
  store.stopPolling()
  void loadTab()
  store.startPolling(next)
}

function openCreate(): void {
  editing.value = null
  dialogOpen.value = true
}

function openEdit(system: System): void {
  editing.value = system
  dialogOpen.value = true
}

function askRemoval(system: System): void {
  pendingRemoval.value = system
  confirmOpen.value = true
}

async function confirmRemoval(): Promise<void> {
  const system = pendingRemoval.value
  if (!system) return
  try {
    await store.remove(system.id)
    toasts.success(t('systems.deleted', { name: system.name }))
  } catch (cause) {
    toasts.error(t('systems.deleteFailed'), translateError(cause))
  } finally {
    confirmOpen.value = false
    pendingRemoval.value = null
  }
}

function askRotate(system: System): void {
  rotateTarget.value = system
  rotatedToken.value = null
  rotateOpen.value = true
}

/** openAlerts opens the alert dialog of one machine (rules and channels). */
function openAlerts(system: System): void {
  alertsTarget.value = system
  alertsOpen.value = true
}

/** openAlertsForSystem opens the alerts dialog from a container row. */
function openAlertsForSystem(systemId: number, systemName: string): void {
  const system = store.systems.find((candidate) => candidate.id === systemId)
    ?? ({ id: systemId, name: systemName } as System)
  openAlerts(system)
}

/** confirmRotate replaces the token and shows it once. */
async function confirmRotate(): Promise<void> {
  const system = rotateTarget.value
  if (!system) return
  try {
    const rotated = await store.rotateToken(system.id)
    rotatedToken.value = rotated.token ?? null
    toasts.success(t('systems.tokenRotated'))
  } catch (cause) {
    toasts.error(t('systems.rotateFailed'), translateError(cause))
  }
}

onMounted(async () => {
  // The counters come with the page so the tab labels never advertise an empty
  // instance while the data is one click away.
  await Promise.all([loadTab(), store.loadCounters()])
  store.startPolling('systems')
})

/** copyRotated copies the freshly rotated token (it is shown once). */
async function copyRotated(): Promise<void> {
  if (!rotatedToken.value) return
  try {
    await navigator.clipboard.writeText(rotatedToken.value)
    toasts.success(t('common.copied'))
  } catch {
    toasts.error(t('common.copyFailed'))
  }
}

onBeforeUnmount(() => store.stopPolling())
</script>

<template>
  <div class="space-y-5">
    <header class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-lg font-semibold tracking-tight">{{ t('systems.title') }}</h1>
        <p class="mt-1 text-xs text-muted-foreground">{{ t('systems.subtitle') }}</p>
      </div>
      <div class="flex items-center gap-2">
        <Button variant="outline" size="sm" :loading="store.loading" @click="loadTab">
          <RefreshCw class="h-3.5 w-3.5" aria-hidden="true" />
          {{ t('common.refresh') }}
        </Button>
        <Button size="sm" @click="openCreate">
          <Plus class="h-3.5 w-3.5" aria-hidden="true" />
          {{ t('systems.addSystem') }}
        </Button>
      </div>
    </header>

    <!-- The tabs are buttons, not routes: the three views share the search box and
         the refresh, and switching between them must not reload the page. -->
    <div class="flex flex-wrap items-center gap-2 border-b border-border pb-2">
      <button
        v-for="item in tabs"
        :key="item.key"
        type="button"
        :class="[
          'inline-flex items-center gap-2 rounded-md px-3 py-1.5 text-sm transition-colors',
          tab === item.key ? 'bg-accent font-medium text-foreground' : 'text-muted-foreground hover:bg-accent/60',
        ]"
        @click="switchTab(item.key)"
      >
        <component :is="item.icon" class="h-4 w-4" aria-hidden="true" />
        {{ item.label }}
        <span class="rounded-full bg-muted px-1.5 text-[11px] text-muted-foreground">{{ item.count }}</span>
      </button>
    </div>

    <!-- One search box for the three tabs, in the toolbar of the page rather than
         inside the tab strip: it filters whatever view is open. -->
    <div class="flex flex-wrap items-center gap-2">
      <div class="relative w-full sm:max-w-xs">
        <Search class="pointer-events-none absolute inset-y-0 start-2 my-auto h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
        <Input v-model="search" class="ps-7" :placeholder="t('common.search')" />
      </div>
      <p v-if="tab === 'systems' && (search || box)" class="text-xs text-muted-foreground">
        {{ t('systems.filteredCount', { count: sortedSystems.length, total: store.systems.length }) }}
        <button type="button" class="ms-1 underline hover:text-foreground" @click="clearFilters">
          {{ t('systems.clearFilters') }}
        </button>
      </p>
    </div>

    <p v-if="store.lastError" class="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
      {{ store.lastError }}
    </p>

    <!-- Machines ------------------------------------------------------- -->
    <section v-if="tab === 'systems'" class="space-y-4">
      <!-- The seven boxes are the filters of the table, and they overlap on
           purpose: "down" and "high disk" can hold at the same time. -->
      <div class="grid gap-2 grid-cols-2 sm:grid-cols-4 xl:grid-cols-7">
        <button
          v-for="item in boxes"
          :key="item.key"
          type="button"
          :aria-pressed="box === item.key"
          :class="[
            'rounded-lg border px-3 py-2 text-start transition-colors',
            box === item.key
              ? 'border-primary bg-accent'
              : 'border-border bg-card hover:bg-accent/60',
          ]"
          @click="toggleBox(item.key)"
        >
          <span class="block truncate text-[11px] text-muted-foreground">{{ item.label }}</span>
          <span :class="['mt-0.5 block text-xl font-semibold tabular-nums', item.tone]">{{ item.count }}</span>
        </button>
      </div>

      <SystemTable
        :systems="sortedSystems"
        :sort="sort"
        :overview="store.overview"
        :loading="store.loading"
        @sort="sortBy"
        @edit="openEdit"
        @rotate="askRotate"
        @remove="askRemoval"
        @alerts="openAlerts"
        @create="openCreate"
      />
    </section>

    <!-- Containers ----------------------------------------------------- -->
    <Card v-else-if="tab === 'containers'" :padded="false">
      <EmptyState
        v-if="!store.loading && filteredContainers.length === 0"
        :title="t('systems.containersEmptyTitle')"
        :description="t('systems.containersEmptyDescription')"
      />
      <div v-else class="overflow-x-auto">
        <table class="w-full text-sm">
          <thead class="border-b border-border text-start text-[11px] uppercase tracking-wide text-muted-foreground">
            <tr>
              <SortHeader
                class="px-4 py-2"
                :label="t('systems.container')"
                column="name"
                :active="containerSort.key"
                :direction="containerSort.direction"
                @toggle="sortContainersBy('name')"
              />
              <SortHeader
                class="px-4 py-2"
                :label="t('systems.system')"
                column="system"
                :active="containerSort.key"
                :direction="containerSort.direction"
                @toggle="sortContainersBy('system')"
              />
              <SortHeader
                class="px-4 py-2"
                :label="t('systems.uptimeColumn')"
                column="uptime"
                :active="containerSort.key"
                :direction="containerSort.direction"
                @toggle="sortContainersBy('uptime')"
              />
              <SortHeader
                class="px-4 py-2"
                :label="t('systems.state')"
                column="health"
                :active="containerSort.key"
                :direction="containerSort.direction"
                @toggle="sortContainersBy('health')"
              />
              <SortHeader
                class="px-4 py-2"
                :label="t('systems.update')"
                column="update"
                :active="containerSort.key"
                :direction="containerSort.direction"
                @toggle="sortContainersBy('update')"
              />
              <SortHeader
                class="px-4 py-2"
                label="CPU"
                column="cpu"
                align="end"
                :active="containerSort.key"
                :direction="containerSort.direction"
                @toggle="sortContainersBy('cpu')"
              />
              <SortHeader
                class="px-4 py-2"
                :label="t('systems.memory')"
                column="memory"
                align="end"
                :active="containerSort.key"
                :direction="containerSort.direction"
                @toggle="sortContainersBy('memory')"
              />
              <SortHeader
                class="px-4 py-2"
                :label="t('systems.network')"
                column="network"
                align="end"
                :active="containerSort.key"
                :direction="containerSort.direction"
                @toggle="sortContainersBy('network')"
              />
              <th class="px-4 py-2 text-end font-medium">{{ t('common.actions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="container in sortedContainers" :key="`${container.system_id}-${container.name}`" class="border-b border-border/60 last:border-0">
              <td class="px-4 py-2">
                <RouterLink
                  :to="{ name: 'system-detail', params: { id: container.system_id } }
                  "
                  class="font-medium hover:underline"
                >
                  {{ container.name }}
                </RouterLink>
                <p class="truncate text-[11px] text-muted-foreground">{{ container.image }}</p>
              </td>
              <td class="px-4 py-2 text-xs text-muted-foreground">{{ container.system_name }}</td>
              <td class="px-4 py-2">
                <Badge :variant="containerRunning(container.status) ? 'success' : 'secondary'">
                  {{ container.status || t('common.unknown') }}
                </Badge>
              </td>
              <td class="px-4 py-2">
                <Badge v-if="container.health" :variant="healthVariant(container.health)">
                  {{ container.health }}
                </Badge>
                <span v-else class="text-xs text-muted-foreground">—</span>
              </td>
              <td class="px-4 py-2">
                <Badge v-if="container.update_available" variant="warning">{{ t('systems.updateAvailable') }}</Badge>
                <span v-else class="text-xs text-muted-foreground">—</span>
              </td>
              <td class="px-4 py-2 text-end tabular-nums">{{ formatPercent(container.cpu) }}</td>
              <td class="px-4 py-2 text-end tabular-nums">{{ formatBytes(container.mem_mb * 1024 * 1024) }}</td>
              <td class="px-4 py-2 text-end tabular-nums text-xs text-muted-foreground">
                {{ formatBytes(container.net_sent) }} / {{ formatBytes(container.net_recv) }}
              </td>
              <td class="px-4 py-2">
                <div class="flex items-center justify-end gap-1">
                  <Button
                    variant="ghost"
                    size="icon"
                    :aria-label="t('systems.alertsButton')"
                    :title="t('systems.alertsButton')"
                    @click="openAlertsForSystem(container.system_id, container.system_name ?? '')"
                  >
                    <BellRing class="h-3.5 w-3.5" aria-hidden="true" />
                  </Button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </Card>

    <!-- S.M.A.R.T. ----------------------------------------------------- -->
    <section v-else class="space-y-3">
      <EmptyState
        v-if="!store.loading && filteredSmart.length === 0"
        :title="t('systems.smartEmptyTitle')"
        :description="t('systems.smartEmptyDescription')"
      />
      <Card v-for="report in filteredSmart" :key="report.system_id" :padded="false">
        <div class="flex items-center justify-between gap-3 border-b border-border px-4 py-3">
          <div>
            <RouterLink
              :to="{ name: 'system-detail', params: { id: report.system_id } }"
              class="text-sm font-semibold hover:underline"
            >
              {{ report.system_name }}
            </RouterLink>
            <p class="text-[11px] text-muted-foreground">
              {{ t('systems.smartCollected', { time: formatDateTime(report.collected_at, locale) }) }}
              <span v-if="!report.complete"> · {{ t('systems.smartPartial') }}</span>
            </p>
          </div>
          <Badge variant="secondary">{{ t('systems.disks', { count: Object.keys(report.disks ?? {}).length }) }}</Badge>
        </div>
        <div class="divide-y divide-border/60">
          <div
            v-for="(disk, device) in report.disks ?? {}"
            :key="device"
            class="flex flex-wrap items-center justify-between gap-3 px-4 py-2 text-xs"
          >
            <div class="min-w-0">
              <p class="font-medium">{{ disk.model_name || device }}</p>
              <p class="text-[11px] text-muted-foreground">
                {{ device }}<span v-if="disk.serial_number"> · {{ disk.serial_number }}</span>
                <span v-if="disk.capacity"> · {{ formatBytes(disk.capacity) }}</span>
              </p>
            </div>
            <div class="flex items-center gap-2">
              <span v-if="disk.temperature" class="text-[11px] text-muted-foreground">{{ disk.temperature }} °C</span>
              <Badge :variant="smartVariant(disk.status)">{{ disk.status || t('common.unknown') }}</Badge>
            </div>
          </div>
        </div>
      </Card>
    </section>

    <SystemDialog v-model="dialogOpen" :system="editing" @saved="loadTab" />

    <SystemAlertsDialog v-model="alertsOpen" :system="alertsTarget" />

    <ConfirmDialog
      v-model="confirmOpen"
      :title="t('systems.deleteTitle')"
      :description="t('systems.deleteDescription', { name: pendingRemoval?.name ?? '' })"
      :confirm-label="t('common.delete')"
      destructive
      @confirm="confirmRemoval"
    />

    <Dialog v-model="rotateOpen" :title="t('systems.rotateTitle')" :description="t('systems.rotateDescription')">
      <div class="space-y-3">
        <p class="text-xs text-muted-foreground">{{ t('systems.rotateHelp') }}</p>
        <div v-if="rotatedToken" class="flex items-start gap-2">
          <code class="flex-1 break-all rounded bg-muted px-2 py-1 font-mono text-[11px]">{{ rotatedToken }}</code>
          <Button variant="outline" size="icon" :aria-label="t('common.copy')" @click="copyRotated">
            <Copy class="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        </div>
        <p v-if="rotatedToken" class="text-[11px] text-destructive">{{ t('systems.tokenWarning') }}</p>
      </div>
      <template #footer>
        <Button variant="ghost" @click="rotateOpen = false">{{ t('common.close') }}</Button>
        <Button v-if="!rotatedToken" :loading="store.saving" @click="confirmRotate">
          <KeyRound class="h-3.5 w-3.5" aria-hidden="true" />
          {{ t('systems.rotateToken') }}
        </Button>
      </template>
    </Dialog>
  </div>
</template>

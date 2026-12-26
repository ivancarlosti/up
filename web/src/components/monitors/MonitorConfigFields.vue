<script setup lang="ts">
import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Plus, Trash2 } from '@lucide/vue'
import Button from '@/components/ui/Button.vue'
import Input from '@/components/ui/Input.vue'
import Label from '@/components/ui/Label.vue'
import Select from '@/components/ui/Select.vue'
import Switch from '@/components/ui/Switch.vue'
import Textarea from '@/components/ui/Textarea.vue'
import type { Header, MonitorConfig, MonitorType, ResponseHeaderRule } from '@/lib/types'

/**
 * MonitorConfigFields renders the probe options of a monitor type. It is shared
 * by the monitor form and by the template form (a template is a monitor without
 * a target), which is why `withTarget` and `withAuth` exist: a template carries
 * neither the URL/host/hostname nor the HTTP credentials, because both belong to
 * the monitor (see `stripMonitorAuth` in `@/lib/monitor-config`).
 *
 * The component mutates `config` in place: the object comes from a reactive form
 * of the parent, so a copy would break the two way binding.
 */
const props = withDefaults(
  defineProps<{
    type: MonitorType
    config: MonitorConfig
    withTarget?: boolean
    withAuth?: boolean
  }>(),
  { withTarget: true, withAuth: true },
)
const { t } = useI18n()

const type = computed(() => props.type)
const config = computed(() => props.config)

const allMethodOptions = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'].map((value) => ({ value, label: value }))
const methodOptions = computed(() => {
  // HEAD has no response body: it is only allowed on a keyword monitor when the
  // body keyword is absent (header/status-only check).
  if (type.value === 'keyword' && (config.value.keyword ?? '').trim() !== '') {
    return allMethodOptions.filter((option) => option.value !== 'HEAD')
  }
  return allMethodOptions
})
const encodingOptions = ['json', 'form', 'xml', 'raw'].map((value) => ({ value, label: value }))
const recordTypeOptions = ['A', 'AAAA', 'CNAME', 'MX', 'TXT', 'NS', 'SOA'].map((value) => ({ value, label: value }))
const authOptions = computed(() => [
  { value: 'none', label: t('monitor.authNone') },
  { value: 'basic', label: t('monitor.authBasic') },
  { value: 'bearer', label: t('monitor.authBearer') },
])
/**
 * Address family offered for every type (mirrors `models.IPFamilies`).
 * `auto` is the default: the dialer resolves the name and chooses the family
 * itself (happy eyeballs), so a target whose other family is dead still looks
 * healthy. `alternate` is the opt-in that rotates IPv4/IPv6 between executions
 * and therefore reports such a target down.
 */
const ipFamilyOptions = computed(() => [
  { value: 'auto', label: t('monitor.ipFamilyAuto') },
  { value: 'alternate', label: t('monitor.ipFamilyAlternate') },
  { value: 'ipv4', label: t('monitor.ipFamilyIPV4') },
  { value: 'ipv6', label: t('monitor.ipFamilyIPV6') },
])

function addHeader(): void {
  if (!config.value.headers) config.value.headers = []
  config.value.headers.push({ key: '', value: '' } as Header)
}

function removeHeader(index: number): void {
  config.value.headers?.splice(index, 1)
}

const headerRuleMatchOptions = computed(() => [
  { value: 'present', label: t('monitor.headerRulePresent') },
  { value: 'equals', label: t('monitor.headerRuleEquals') },
  { value: 'contains', label: t('monitor.headerRuleContains') },
  { value: 'regex', label: t('monitor.headerRuleRegex') },
  { value: 'url_host', label: t('monitor.headerRuleURLHost') },
])

const hasHeaderRules = computed(() =>
  (config.value.header_rules ?? []).some((rule) => (rule.header ?? '').trim() !== ''),
)

function addHeaderRule(): void {
  if (!config.value.header_rules) config.value.header_rules = []
  config.value.header_rules.push({ header: '', match: 'equals', value: '', invert: false } as ResponseHeaderRule)
}

function removeHeaderRule(index: number): void {
  config.value.header_rules?.splice(index, 1)
}

// If the operator types a body keyword while HEAD is selected, switch to GET:
// HEAD has no body to search and the backend refuses that combination.
watch(
  () => [type.value, config.value.keyword] as const,
  () => {
    if (type.value === 'keyword' && (config.value.keyword ?? '').trim() !== '' && config.value.method === 'HEAD') {
      config.value.method = 'GET'
    }
  },
)
</script>

<template>
  <!-- HTTP(s) / Keyword -->
  <section v-if="type === 'http' || type === 'keyword'" class="grid gap-3 border-t border-border pt-4 sm:grid-cols-2">
    <div v-if="withTarget" class="grid gap-1 sm:col-span-2">
      <Label for="monitor-url" required>{{ t('monitor.url') }}</Label>
      <Input id="monitor-url" v-model="config.url" placeholder="https://example.com/health" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-method">{{ t('monitor.method') }}</Label>
      <Select id="monitor-method" v-model="config.method" :options="methodOptions" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-encoding">{{ t('monitor.encoding') }}</Label>
      <Select id="monitor-encoding" v-model="config.encoding" :options="encodingOptions" />
    </div>
    <div class="grid gap-1 sm:col-span-2">
      <Label for="monitor-body">{{ t('monitor.body') }}</Label>
      <Textarea id="monitor-body" v-model="config.body" :rows="3" />
    </div>

    <div class="grid gap-2 sm:col-span-2">
      <Label>{{ t('monitor.headers') }}</Label>
      <div v-for="(header, index) in config.headers ?? []" :key="index" class="flex items-center gap-2">
        <Input v-model="header.key" :placeholder="t('monitor.headerKey')" />
        <Input v-model="header.value" :placeholder="t('monitor.headerValue')" />
        <Button variant="ghost" size="icon" @click="removeHeader(index)">
          <Trash2 class="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      </div>
      <Button variant="outline" size="sm" @click="addHeader">
        <Plus class="h-3.5 w-3.5" aria-hidden="true" />
        {{ t('monitor.addHeader') }}
      </Button>
    </div>

    <div v-if="withAuth" class="grid gap-1">
      <Label for="monitor-auth">{{ t('monitor.authentication') }}</Label>
      <Select id="monitor-auth" v-model="config.auth_type" :options="authOptions" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-codes">{{ t('monitor.acceptedCodes') }}</Label>
      <Input id="monitor-codes" v-model="config.accepted_status_codes" placeholder="200-299" />
      <span class="text-[11px] text-muted-foreground">{{ t('monitor.acceptedCodesHelp') }}</span>
    </div>
    <div v-if="withAuth && config.auth_type === 'basic'" class="grid gap-1">
      <Label for="monitor-user">{{ t('monitor.username') }}</Label>
      <Input id="monitor-user" v-model="config.basic_user" />
    </div>
    <div v-if="withAuth && config.auth_type === 'basic'" class="grid gap-1">
      <Label for="monitor-pass">{{ t('monitor.password') }}</Label>
      <Input id="monitor-pass" v-model="config.basic_pass" type="password" />
    </div>
    <div v-if="withAuth && config.auth_type === 'bearer'" class="grid gap-1 sm:col-span-2">
      <Label for="monitor-token">{{ t('monitor.token') }}</Label>
      <Input id="monitor-token" v-model="config.bearer_token" type="password" />
    </div>

    <div v-if="type === 'keyword'" class="grid gap-1 sm:col-span-2">
      <Label
        for="monitor-keyword"
        :required="!hasHeaderRules"
        :help="hasHeaderRules ? t('monitor.keywordOptionalHelp') : ''"
      >
        {{ t('monitor.keyword') }}
      </Label>
      <Input id="monitor-keyword" v-model="config.keyword" :placeholder="t('monitor.keywordPlaceholder')" />
    </div>
    <div v-if="type === 'keyword'" class="flex flex-wrap items-center gap-4 sm:col-span-2">
      <Switch v-model="config.invert_keyword as boolean">{{ t('monitor.invertKeyword') }}</Switch>
      <Switch v-model="config.case_sensitive as boolean">{{ t('monitor.caseSensitive') }}</Switch>
    </div>

    <div v-if="type === 'http' || type === 'keyword'" class="grid gap-2 sm:col-span-2">
      <div class="flex items-center justify-between gap-2">
        <Label :help="t('monitor.headerRulesHelp')">{{ t('monitor.headerRules') }}</Label>
        <Button variant="outline" size="sm" @click="addHeaderRule">
          <Plus class="h-3.5 w-3.5" aria-hidden="true" />
          {{ t('monitor.addHeaderRule') }}
        </Button>
      </div>
      <div
        v-for="(rule, index) in config.header_rules ?? []"
        :key="index"
        class="grid items-start gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1.4fr)_auto]"
      >
        <div class="grid gap-1">
          <Label :for="`monitor-header-rule-name-${index}`">{{ t('monitor.headerRuleName') }}</Label>
          <Input :id="`monitor-header-rule-name-${index}`" v-model="rule.header" placeholder="Location" />
        </div>
        <div class="grid gap-1">
          <Label :for="`monitor-header-rule-match-${index}`">{{ t('monitor.headerRuleMatch') }}</Label>
          <Select
            :id="`monitor-header-rule-match-${index}`"
            v-model="rule.match"
            :options="headerRuleMatchOptions"
          />
        </div>
        <div class="grid gap-1">
          <Label :for="`monitor-header-rule-value-${index}`">{{ t('monitor.headerRuleValue') }}</Label>
          <Input
            :id="`monitor-header-rule-value-${index}`"
            v-model="rule.value"
            :disabled="rule.match === 'present'"
            placeholder="target.example.com"
          />
        </div>
        <div class="flex items-end gap-2">
          <div class="grid gap-1">
            <Label>{{ t('monitor.headerRuleInvert') }}</Label>
            <Switch v-model="rule.invert as boolean" />
          </div>
          <Button variant="ghost" size="icon" :aria-label="t('common.delete')" @click="removeHeaderRule(index)">
            <Trash2 class="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        </div>
      </div>
    </div>

    <div class="flex flex-wrap items-center gap-4 sm:col-span-2">
      <Switch v-model="config.ignore_tls as boolean">{{ t('monitor.ignoreTls') }}</Switch>
      <Switch v-model="config.cache_buster as boolean">{{ t('monitor.cacheBuster') }}</Switch>
      <div class="grid gap-1">
        <Label for="monitor-redirects">{{ t('monitor.maxRedirects') }}</Label>
        <Input id="monitor-redirects" v-model="config.max_redirects" type="number" min="0" max="20" class="w-24" />
      </div>
    </div>
    <p class="text-[11px] text-muted-foreground sm:col-span-2">{{ t('monitor.cacheBusterHelp') }}</p>
  </section>

  <!-- WebSocket (ws:// and wss://) -->
  <section v-else-if="type === 'websocket'" class="grid gap-3 border-t border-border pt-4 sm:grid-cols-2">
    <div v-if="withTarget" class="grid gap-1 sm:col-span-2">
      <Label for="monitor-ws-url" required>{{ t('monitor.url') }}</Label>
      <Input id="monitor-ws-url" v-model="config.url" placeholder="wss://example.com/socket" />
      <span class="text-[11px] text-muted-foreground">{{ t('monitor.wsHelp') }}</span>
    </div>

    <div class="grid gap-2 sm:col-span-2">
      <Label>{{ t('monitor.headers') }}</Label>
      <div v-for="(header, index) in config.headers ?? []" :key="index" class="flex items-center gap-2">
        <Input v-model="header.key" :placeholder="t('monitor.headerKey')" />
        <Input v-model="header.value" :placeholder="t('monitor.headerValue')" />
        <Button variant="ghost" size="icon" @click="removeHeader(index)">
          <Trash2 class="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      </div>
      <Button variant="outline" size="sm" @click="addHeader">
        <Plus class="h-3.5 w-3.5" aria-hidden="true" />
        {{ t('monitor.addHeader') }}
      </Button>
    </div>

    <div v-if="withAuth" class="grid gap-1">
      <Label for="monitor-ws-auth">{{ t('monitor.authentication') }}</Label>
      <Select id="monitor-ws-auth" v-model="config.auth_type" :options="authOptions" />
    </div>
    <div v-if="withAuth && config.auth_type === 'basic'" class="grid gap-1">
      <Label for="monitor-ws-user">{{ t('monitor.username') }}</Label>
      <Input id="monitor-ws-user" v-model="config.basic_user" />
    </div>
    <div v-if="withAuth && config.auth_type === 'basic'" class="grid gap-1">
      <Label for="monitor-ws-pass">{{ t('monitor.password') }}</Label>
      <Input id="monitor-ws-pass" v-model="config.basic_pass" type="password" />
    </div>
    <div v-if="withAuth && config.auth_type === 'bearer'" class="grid gap-1 sm:col-span-2">
      <Label for="monitor-ws-token">{{ t('monitor.token') }}</Label>
      <Input id="monitor-ws-token" v-model="config.bearer_token" type="password" />
    </div>

    <div class="grid gap-1">
      <Label for="monitor-ws-send">{{ t('monitor.tcpSend') }}</Label>
      <Input id="monitor-ws-send" v-model="config.send" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-ws-expect">{{ t('monitor.tcpExpect') }}</Label>
      <Input id="monitor-ws-expect" v-model="config.expect" />
    </div>
    <div class="flex flex-wrap items-center gap-4 sm:col-span-2">
      <Switch v-model="config.ignore_tls as boolean">{{ t('monitor.ignoreTls') }}</Switch>
    </div>
  </section>

  <!-- TCP -->
  <section v-else-if="type === 'tcp'" class="grid gap-3 border-t border-border pt-4 sm:grid-cols-2">
    <div v-if="withTarget" class="grid gap-1">
      <Label for="monitor-host" required>{{ t('monitor.tcpHost') }}</Label>
      <Input id="monitor-host" v-model="config.host" placeholder="db.internal" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-port" :required="withTarget">{{ t('monitor.tcpPort') }}</Label>
      <Input id="monitor-port" v-model="config.port" type="number" min="1" max="65535" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-send">{{ t('monitor.tcpSend') }}</Label>
      <Input id="monitor-send" v-model="config.send" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-expect">{{ t('monitor.tcpExpect') }}</Label>
      <Input id="monitor-expect" v-model="config.expect" />
    </div>
    <p class="text-[11px] text-muted-foreground sm:col-span-2">{{ t('monitor.tcpHelp') }}</p>
  </section>

  <!-- SSL / TLS -->
  <section v-else-if="type === 'ssl'" class="grid gap-3 border-t border-border pt-4 sm:grid-cols-2">
    <div v-if="withTarget" class="grid gap-1">
      <Label for="monitor-ssl-host" required>{{ t('monitor.sslHost') }}</Label>
      <Input id="monitor-ssl-host" v-model="config.host" placeholder="example.com" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-ssl-port" required>{{ t('monitor.sslPort') }}</Label>
      <Input id="monitor-ssl-port" v-model="config.port" type="number" min="1" max="65535" />
    </div>
    <div class="grid gap-1 sm:col-span-2">
      <Label for="monitor-ssl-sni" :help="t('monitor.sslServerNameHelp')">{{ t('monitor.sslServerName') }}</Label>
      <Input id="monitor-ssl-sni" v-model="config.server_name" :placeholder="t('monitor.sslServerNamePlaceholder')" />
    </div>
    <div class="flex items-center gap-4 sm:col-span-2">
      <Switch v-model="config.ignore_tls as boolean">{{ t('monitor.ignoreTls') }}</Switch>
      <p class="text-[11px] text-muted-foreground">{{ t('monitor.sslHelp') }}</p>
    </div>
  </section>

  <!-- DNS -->
  <section v-else class="grid gap-3 border-t border-border pt-4 sm:grid-cols-2">
    <div v-if="withTarget" class="grid gap-1">
      <Label for="monitor-hostname" required>{{ t('monitor.dnsHostname') }}</Label>
      <Input id="monitor-hostname" v-model="config.hostname" placeholder="example.com" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-resolver">{{ t('monitor.dnsResolver') }}</Label>
      <Input id="monitor-resolver" v-model="config.resolver_server" placeholder="1.1.1.1" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-record">{{ t('monitor.dnsRecordType') }}</Label>
      <Select id="monitor-record" v-model="config.record_type" :options="recordTypeOptions" />
    </div>
    <div class="grid gap-1">
      <Label for="monitor-expected">{{ t('monitor.dnsExpected') }}</Label>
      <Input id="monitor-expected" v-model="config.expected_value" />
    </div>
    <div class="sm:col-span-2">
      <Switch v-model="config.invert_check as boolean">{{ t('monitor.dnsInvert') }}</Switch>
      <p class="mt-1 text-[11px] text-muted-foreground">{{ t('monitor.dnsInvertHelp') }}</p>
    </div>
  </section>

  <!-- Shared by every type (it sits outside the type chain above on purpose). -->
  <section class="grid gap-3 border-t border-border pt-4 sm:grid-cols-2">
    <div class="grid gap-1">
      <Label for="monitor-ip-family" :help="t('monitor.ipFamilyHelp')">{{ t('monitor.ipFamily') }}</Label>
      <Select id="monitor-ip-family" v-model="config.ip_family" :options="ipFamilyOptions" />
    </div>
  </section>
</template>

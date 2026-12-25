<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { getStageTiming, type StageQuery, type StageSample, type StagePercentile } from '@/api/admin/ops'

const props = defineProps<{ query: StageQuery }>()
defineEmits<{ (e: 'close'): void }>()
const { t } = useI18n()
const sample = ref<StageSample | null>(null)
const summary = ref<StagePercentile[]>([])
const loading = ref(true)
const failed = ref(false)
const model = ref('')
const account = ref<number>()
const group = ref(props.query.view === 'summary' ? props.query.group_id ?? undefined : undefined)
const range = ref('')
const detail = props.query.view === 'detail'
const phases = ['read', 'prepare', 'schedule', 'retry', 'forward', 'transport', 'acquire', 'write', 'wait', 'decode', 'generate', 'flush']
const milestones = ['to_event', 'to_visible', 'to_text', 'to_flush']
const rows = computed(() => [...phases, ...milestones].map(key => ({
  key, value: sample.value?.ms[key], stats: summary.value.find(row => row.stage === key)
})))
const longest = computed(() => rows.value.filter(r => phases.includes(r.key) && (r.value ?? 0) > 0)
  .sort((a, b) => (b.value ?? 0) - (a.value ?? 0))[0])
let controller: AbortController | undefined
async function load() {
  controller?.abort()
  controller = new AbortController()
  const { signal } = controller
  loading.value = true
  failed.value = false
  try {
    const query = props.query.view === 'detail' ? props.query : {
      ...props.query, model: model.value.trim(), account_id: account.value || undefined, group_id: group.value || undefined,
      ...(range.value ? { time_range: range.value, start_time: undefined, end_time: undefined } : {})
    }
    const data = await getStageTiming(query, signal)
    if (signal.aborted) return
    if (Array.isArray(data)) summary.value = data
    else sample.value = data.sample
  } catch {
    if (!signal.aborted) failed.value = true
  } finally {
    if (!signal.aborted) loading.value = false
  }
}
onMounted(load)
onBeforeUnmount(() => controller?.abort())
</script>

<template>
  <BaseDialog :show="true" :title="t('admin.ops.stages.title')" width="wide" @close="$emit('close')">
    <div class="space-y-4 text-sm text-gray-700 dark:text-gray-200">
      <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.ops.stages.hint') }}</p>
      <p v-if="query.view === 'detail'" class="break-all font-mono text-xs">{{ query.request_id }}</p>
      <form v-else class="grid grid-cols-2 gap-2 sm:grid-cols-3" @submit.prevent="load">
        <select v-model="range" class="input" :aria-label="t('admin.ops.stages.window')">
          <option value="">{{ t('admin.ops.stages.window') }}</option>
          <option v-for="value in ['1h', '6h', '24h', '7d']" :key="value" :value="value">{{ value }}</option>
        </select>
        <input v-model.number="group" type="number" min="1" class="input" :placeholder="t('admin.ops.stages.group')" />
        <input v-model.number="account" type="number" min="1" class="input" :placeholder="t('admin.ops.stages.account')" />
        <input v-model="model" class="input" :placeholder="t('admin.ops.stages.model')" />
        <button class="btn btn-secondary btn-sm" :disabled="loading">{{ t('common.refresh') }}</button>
      </form>
      <p v-if="loading">{{ t('common.loading') }}</p>
      <div v-else-if="failed" role="alert" class="rounded-lg bg-red-50 p-3 text-red-700">
        {{ t('admin.ops.stages.failed') }}
        <button class="underline" type="button" @click="load">{{ t('common.refresh') }}</button>
      </div>
      <p v-else-if="!sample && !summary.length">{{ t('admin.ops.stages.empty') }}</p>
      <template v-else>
        <div v-if="sample" class="rounded-lg bg-gray-50 p-3 dark:bg-dark-700">
          {{ t('admin.ops.stages.meta', { bytes: sample.bytes, forwards: sample.forwards, sends: sample.sends, connections: sample.connections }) }} ·
          {{ sample.reused == null ? '—' : t(sample.reused ? 'admin.ops.stages.reused' : 'admin.ops.stages.fresh') }}
          <p v-if="longest" class="mt-1 font-medium text-primary-600 dark:text-primary-400">
            {{ t('admin.ops.stages.longest', { name: t(`admin.ops.stages.${longest.key}`), ms: longest.value }) }}
          </p>
        </div>
        <div class="overflow-x-auto">
          <table class="w-full text-right text-xs tabular-nums">
            <thead><tr>
              <th class="py-2 text-left">{{ t('admin.ops.stages.phase') }}</th>
              <th v-if="detail">ms</th>
              <template v-else><th v-for="label in ['N', 'P50', 'P90', 'P99']" :key="label" class="px-1">{{ label }}</th></template>
            </tr></thead>
            <tbody>
              <tr v-for="row in rows" :key="row.key" class="border-t border-gray-100 dark:border-dark-700" :class="{ 'font-semibold': milestones.includes(row.key) }">
                <td class="py-2 text-left">{{ t(`admin.ops.stages.${row.key}`) }}</td>
                <td v-if="detail">{{ row.value ?? '—' }}</td>
                <template v-else>
                  <td>{{ row.stats?.count ?? 0 }}</td><td>{{ row.stats?.p50 ?? '—' }}</td><td>{{ row.stats?.p90 ?? '—' }}</td><td>{{ row.stats?.p99 ?? '—' }}</td>
                </template>
              </tr>
            </tbody>
          </table>
        </div>
        <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.ops.stages.note') }}</p>
      </template>
    </div>
  </BaseDialog>
</template>

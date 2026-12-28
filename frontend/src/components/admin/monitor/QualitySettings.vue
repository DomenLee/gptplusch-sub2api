<template>
  <fieldset class="space-y-3 rounded-xl border border-gray-200 p-4 dark:border-dark-700">
    <legend class="px-1 text-sm font-semibold">{{ t('channelStatus.quality.settings') }}</legend>
    <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('channelStatus.quality.setup') }}</p>
    <p v-if="!groups" role="alert" class="text-xs text-amber-700">{{ t('channelStatus.quality.loadGroups') }}</p>
    <div v-else class="grid max-h-52 gap-2 overflow-y-auto sm:grid-cols-2">
      <label v-for="group in groups" :key="group.id" class="flex items-center gap-2 text-sm">
        <input
          type="checkbox" class="rounded border-gray-300 text-primary-600"
          :checked="selected.includes(group.id)"
          :disabled="selected.length >= 32 && !selected.includes(group.id)"
          @change="toggle(group.id)"
        />
        <span class="truncate">{{ group.name }}</span>
        <small class="text-gray-400">#{{ group.id }}</small>
      </label>
    </div>
    <div class="flex flex-wrap items-center gap-3 text-xs">
      <span>{{ t('channelStatus.quality.selected', { count: selected.length }) }}</span>
      <button type="button" class="text-primary-600" @click="update(null)">{{ t('channelStatus.quality.reset') }}</button>
      <button type="button" class="text-primary-600" @click="update([])">{{ t('channelStatus.quality.clear') }}</button>
    </div>
    <p v-if="groups && model.group_ids === null && !selected.length" role="alert" class="text-xs text-amber-700 dark:text-amber-400">
      {{ t('channelStatus.quality.noDefault') }}
    </p>
    <p v-if="groups && loaded && missing.length" role="alert" class="text-xs text-amber-700 dark:text-amber-400">
      {{ t('channelStatus.quality.noBinding', { names: missing.join('、') }) }}
    </p>
    <p v-if="failed" role="alert" class="text-xs text-amber-700">{{ t('channelStatus.quality.loadJudge') }}</p>
    <label class="block space-y-1 text-sm">
      <span class="font-medium">{{ t('channelStatus.quality.judge') }}</span>
      <select v-model.number="judge" class="input w-full" :disabled="!judge && !judges.length">
        <option :value="0">{{ t('channelStatus.quality.manual') }}</option>
        <option v-if="judge && !currentJudge" :value="judge" disabled>{{ t('channelStatus.quality.checkJudge') }} #{{ judge }}</option>
        <option v-for="m in judges" :key="m.id" :value="m.id">
          {{ groupLabel(m.quality_group_id!) }} · {{ m.name }} #{{ m.id }} · {{ m.pelican_judge_model }}
        </option>
      </select>
    </label>
    <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('channelStatus.quality.judgeHint') }}</p>
    <p v-if="loaded && !currentJudge && (judge || !judges.length)" :role="judge ? 'alert' : undefined" class="text-xs text-amber-700 dark:text-amber-400">
      {{ t('channelStatus.quality.noJudge', { id: judge ? `#${judge}` : '' }) }}
    </p>
    <p v-if="conflicts.length" role="alert" class="text-xs text-amber-700 dark:text-amber-400">
      {{ t('channelStatus.quality.judgeConflict', { names: conflicts.join('、') }) }}
    </p>
  </fieldset>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { list, type ChannelMonitor } from '@/api/admin/channelMonitor'
import type { ChannelQualitySettings } from '@/api/admin/settings'
import type { AdminGroup } from '@/types'

const { t } = useI18n()
const props = defineProps<{ groups: AdminGroup[] | null }>()
const model = defineModel<ChannelQualitySettings>({ required: true })
const monitors = ref<ChannelMonitor[]>([])
const failed = ref(false)
const loaded = ref(false)
const selected = computed(() => model.value.group_ids ?? (props.groups || [])
  .filter(g => ['pro3x不降智', '不降智ultrafastpro3x'].includes(g.name.toLowerCase().replace(/[\s_·/()（）【】[\]-]/g, '')))
  .map(g => g.id))
function groupLabel(id: number) {
  return `${props.groups?.find(g => g.id === id)?.name ?? ''} #${id}`
}
const missing = computed(() => selected.value.filter(id => !monitors.value.some(m => m.quality_group_id === id)).map(groupLabel))
// Eligibility comes from verified local key bindings, never the card's display name.
const judges = computed(() => loaded.value ? monitors.value.filter(m => m.pelican_judge_model) : [])
const judge = computed({
  get: () => model.value.pelican_judge_id ?? 0,
  set: (id: number) => { model.value = { ...model.value, pelican_judge_id: id } },
})
const currentJudge = computed(() => judges.value.find(m => m.id === judge.value))
const conflicts = computed(() => {
  const reviewer = currentJudge.value
  if (!reviewer) return []
  return selected.value.filter(id => {
    const target = monitors.value.find(m => m.quality_group_id === id)
    return id === reviewer.quality_group_id || target?.primary_model?.trim().toLowerCase() === reviewer.pelican_judge_model
  }).map(groupLabel)
})
function update(ids: number[] | null) {
  model.value = { ...model.value, group_ids: ids }
}
function toggle(id: number) {
  update(selected.value.includes(id) ? selected.value.filter(x => x !== id) : [...selected.value, id])
}
const controller = new AbortController()
onUnmounted(() => controller.abort())
onMounted(async () => {
  try {
    let received = 0
    for (let page = 1; !controller.signal.aborted; page++) {
      const data = await list({ provider: 'openai', enabled: true, quality_bindings: true, page, page_size: 100 }, { signal: controller.signal })
      if (controller.signal.aborted) return
      received += data.items.length
      monitors.value.push(...data.items.filter(m => m.quality_group_id && m.check_mode !== 'quota'))
      if (!data.items.length || !data.total || received >= data.total) break
    }
    monitors.value.sort((a, b) => a.id - b.id)
    loaded.value = true
  } catch {
    if (!controller.signal.aborted) failed.value = true
  }
})
</script>

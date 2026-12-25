<template>
  <section class="mb-5 space-y-3 text-sm">
    <h3 class="font-semibold">{{ t('channelStatus.quality.history') }}</h3>
    <p v-if="current.failed || failed" role="alert" class="rounded-lg bg-amber-50 p-2 text-amber-800">
      {{ t('channelStatus.quality.loadImage', { name }) }}
    </p>
    <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
      <figure v-for="item in images" :key="item.key" class="rounded-xl border border-gray-200 p-2 dark:border-dark-700">
        <figcaption class="mb-2 text-xs">
          {{ t(`channelStatus.quality.${item.key}`) }}
          <span v-if="item.at"> · {{ formatDateTimeToMinute(new Date(item.at * 1000).toISOString()) }}</span>
        </figcaption>
        <img v-if="item.data" :src="`data:image/png;base64,${item.data}`" class="max-h-64 w-full rounded-lg object-contain" :alt="t(`channelStatus.quality.${item.key}`)" />
        <p v-else class="py-6 text-center text-xs text-gray-500">{{ t(`channelStatus.quality.${item.key}Empty`) }}</p>
      </figure>
    </div>
    <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('channelStatus.quality.method') }}</p>
    <div class="max-h-64 overflow-auto rounded-lg border border-gray-100 dark:border-dark-700">
      <table class="w-full whitespace-nowrap text-left text-xs tabular-nums">
        <thead class="sticky top-0 bg-gray-50 dark:bg-dark-800">
          <tr>
            <th class="p-2">{{ t('channelStatus.quality.time') }}</th>
            <th v-for="key in qualityTasks" :key="key" class="p-2">{{ t(`channelStatus.quality.${key}`) }}</th>
            <th class="p-2">{{ t('channelStatus.quality.result') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in detail.history" :key="row.checked_at" :class="{ 'bg-primary-50 dark:bg-primary-900/20': stamp(row) === current.sample_at }">
            <td class="p-2">
              <button v-if="row.has_image" type="button" class="text-primary-600 underline dark:text-primary-400" :disabled="loading" @click="select(row)">
                {{ formatDateTimeToMinute(row.checked_at!) }}
              </button>
              <span v-else-if="row.checked_at">{{ formatDateTimeToMinute(row.checked_at) }}</span>
            </td>
            <td v-for="key in qualityTasks" :key="key" class="p-2" :class="{ 'text-amber-700 dark:text-amber-400': row.streak?.[key] || row.failures?.[key] }">
              {{ row.failures?.[key] ? t(`channelStatus.quality.${row.failures[key]}`) : (row.scores?.[key] ?? '—') }}
            </td>
            <td class="p-2">{{ t(`channelStatus.quality.${row.status}`) }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { qualityTasks, status, type ChannelQuality, type QualityDetail } from '@/api/channelMonitor'
import { formatDateTimeToMinute } from '@/utils/format'

const props = defineProps<{ detail: QualityDetail; id: number; name: string }>()
const { t } = useI18n()
const current = ref(props.detail)
const failed = ref(false)
const loading = ref(false)
const images = computed(() => [
  { key: 'sample', data: current.value.image, at: current.value.sample_at },
  { key: 'reference', data: current.value.reference, at: current.value.reference_at },
])
function stamp(row: ChannelQuality) {
  return Math.floor(Date.parse(row.checked_at || '') / 1000)
}
async function select(row: ChannelQuality) {
  loading.value = true
  failed.value = false
  try {
    const { quality } = await status(props.id, stamp(row))
    if (!quality?.image || quality.sample_at !== stamp(row)) failed.value = true
    else current.value = quality
  } catch {
    failed.value = true
  } finally {
    loading.value = false
  }
}
</script>

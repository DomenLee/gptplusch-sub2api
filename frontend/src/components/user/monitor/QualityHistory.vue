<template>
  <section class="mb-5 space-y-3 text-sm">
    <h3 class="font-semibold">{{ t('channelStatus.quality.history') }}</h3>
    <p v-if="detail.failed" role="alert" class="rounded-lg bg-amber-50 p-2 text-amber-800">
      {{ t('channelStatus.quality.loadImage', { name }) }}
    </p>
    <h4 class="text-xs font-medium">{{ t('channelStatus.quality.recent') }}</h4>
    <div v-if="recent.length" class="grid grid-cols-1 gap-3 sm:grid-cols-3">
      <figure v-for="item in recent" :key="item.at" class="rounded-xl border border-gray-200 p-2 dark:border-dark-700">
        <figcaption class="mb-2 text-xs">
          {{ formatStamp(item.at) }}
        </figcaption>
        <img v-if="item.image" :src="`data:image/png;base64,${item.image}`" class="max-h-64 w-full rounded-lg object-contain" :alt="`${t('channelStatus.quality.sample')} · ${formatStamp(item.at)}`" />
        <p v-else class="py-6 text-center text-xs" :class="item.failure ? 'text-amber-700 dark:text-amber-400' : 'text-gray-500'" :role="item.failure ? 'alert' : undefined">
          {{ item.failure ? t(`channelStatus.quality.${item.failure}`) : t('channelStatus.quality.sampleEmpty') }}
        </p>
        <PelicanReview v-if="item.pelican_review && (!item.failure || item.failure !== item.pelican_review.failure)" :review="item.pelican_review" />
      </figure>
    </div>
    <p v-else class="text-xs text-gray-500">{{ t('channelStatus.quality.sampleEmpty') }}</p>
    <p v-if="failedAt !== null" role="alert" class="rounded-lg bg-amber-50 p-2 text-amber-800">
      {{ t('channelStatus.quality.loadSample', { name, time: formatStamp(failedAt) }) }}
    </p>
    <figure v-if="selected?.image" class="rounded-xl border border-gray-200 p-2 dark:border-dark-700">
      <figcaption class="mb-2 text-xs">{{ t('channelStatus.quality.sample') }} · {{ formatStamp(selected.at) }}</figcaption>
      <img :src="`data:image/png;base64,${selected.image}`" class="max-h-80 w-full rounded-lg object-contain" :alt="`${t('channelStatus.quality.sample')} · ${formatStamp(selected.at)}`" />
      <PelicanReview v-if="selected.pelican_review" :review="selected.pelican_review" />
    </figure>
    <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('channelStatus.quality.method') }}</p>
    <div class="max-h-64 overflow-auto rounded-lg border border-gray-100 dark:border-dark-700">
      <table class="w-full whitespace-nowrap text-left text-xs tabular-nums">
        <thead class="sticky top-0 bg-gray-50 dark:bg-dark-800">
          <tr>
            <th class="p-2">{{ t('channelStatus.quality.time') }}</th>
            <th v-for="key in qualityTasks" :key="key" class="p-2">{{ t(`channelStatus.quality.${key}`) }}</th>
            <th class="p-2">{{ t('channelStatus.quality.composite') }}</th>
            <th class="p-2">{{ t('channelStatus.quality.result') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in detail.history" :key="row.checked_at" :class="{ 'bg-primary-50 dark:bg-primary-900/20': stamp(row) === selected?.at }">
            <td class="p-2">
              <button v-if="row.has_image" type="button" class="text-primary-600 underline dark:text-primary-400" :disabled="loading" @click="select(row)">
                {{ formatDateTimeToMinute(row.checked_at!) }}
              </button>
              <span v-else-if="row.checked_at">{{ formatDateTimeToMinute(row.checked_at) }}</span>
            </td>
            <td v-for="key in qualityTasks" :key="key" class="p-2" :class="{ 'text-amber-700 dark:text-amber-400': row.streak?.[key] || row.failures?.[key] }">
              <template v-if="key === 'pelican'">
                <span v-if="row.pelican_review?.score != null">{{ row.pelican_review.score }}</span>
                <span v-else-if="row.pelican_review?.failure" class="text-amber-700 dark:text-amber-400">{{ t(`channelStatus.quality.${row.pelican_review.failure}`) }}</span>
                <template v-else>{{ row.has_image ? t('channelStatus.quality.imageReady') : row.failures?.pelican ? t(`channelStatus.quality.${row.failures.pelican}`) : '—' }}</template>
              </template>
              <template v-else>
                {{ row.failures?.[key] ? t(`channelStatus.quality.${row.failures[key]}`) : (row.scores?.[key] ?? '—') }}
              </template>
            </td>
            <td class="p-2">{{ row.score?.toFixed(1) ?? '—' }}</td>
            <td class="p-2">{{ t(`channelStatus.quality.${row.status}`) }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { qualityTasks, status, type ChannelQuality, type QualityDetail, type QualityImage } from '@/api/channelMonitor'
import { formatDateTimeToMinute } from '@/utils/format'
import PelicanReview from './PelicanReview.vue'

const props = defineProps<{ detail: QualityDetail; id: number; name: string }>()
const { t } = useI18n()
const selected = ref<QualityImage>()
const failedAt = ref<number | null>(null)
const loading = ref(false)
const recent = computed(() => [...(props.detail.recent ?? [])].sort((a, b) => b.at - a.at).slice(0, 3))
let controller: AbortController | undefined
function reset() {
  controller?.abort()
  selected.value = undefined
  failedAt.value = null
  loading.value = false
}
watch(() => [props.id, props.detail], reset)
onBeforeUnmount(() => controller?.abort())
function formatStamp(at: number) {
  return formatDateTimeToMinute(new Date(at * 1000).toISOString())
}
function stamp(row: ChannelQuality) {
  return Math.floor(Date.parse(row.checked_at || '') / 1000)
}
async function select(row: ChannelQuality) {
  controller?.abort()
  const at = stamp(row)
  failedAt.value = null
  selected.value = undefined
  const local = recent.value.find(image => image.at === at && image.image)
  if (local) {
    selected.value = local
    loading.value = false
    return
  }
  controller = new AbortController()
  const { signal } = controller
  loading.value = true
  try {
    const { quality } = await status(props.id, at, { signal })
    if (signal.aborted) return
    if (!quality?.image || quality.sample_at !== at) failedAt.value = at
    else selected.value = { at, image: quality.image, pelican_review: row.pelican_review }
  } catch {
    if (!signal.aborted) failedAt.value = at
  } finally {
    if (!signal.aborted) loading.value = false
  }
}
</script>

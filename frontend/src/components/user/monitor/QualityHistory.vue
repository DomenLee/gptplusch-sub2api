<template>
  <section class="mb-5 space-y-3 text-sm">
    <h3 class="font-semibold">{{ t('channelStatus.quality.history') }}</h3>
    <p v-if="viewDetail.failed" role="alert" class="rounded-lg bg-amber-50 p-2 text-amber-800">
      {{ t('channelStatus.quality.loadImage', { name }) }}
    </p>
    <p v-if="auth.isAdmin" class="text-xs text-gray-500">{{ t('channelStatus.quality.regenerateHint') }}</p>
    <p v-if="notice" :role="regenerateFailed ? 'alert' : 'status'" class="sticky top-0 z-10 rounded-lg bg-primary-50 p-2 text-primary-800 dark:bg-dark-800 dark:text-primary-300">{{ notice }}</p>
    <p v-if="pollFailed" role="alert" class="sticky top-0 z-10 rounded-lg bg-amber-50 p-2 text-amber-800">{{ t('channelStatus.quality.syncFailed', { name }) }}</p>
    <p v-for="row in sharedPending" :key="row.checked_at" role="status" class="rounded-lg bg-primary-50 p-2 text-primary-800 dark:bg-dark-800 dark:text-primary-300">{{ t('channelStatus.quality.regenerateRunning', { name, time: formatStamp(stamp(row)) }) }}</p>
    <h4 class="text-xs font-medium">{{ t('channelStatus.quality.recent') }}</h4>
    <div v-if="recent.length" class="grid grid-cols-1 gap-3 sm:grid-cols-3">
      <figure v-for="item in recent" :key="item.at" class="rounded-xl border border-gray-200 p-2 dark:border-dark-700">
        <figcaption class="mb-2 text-xs">
          {{ formatStamp(item.at) }}
        </figcaption>
        <p v-if="isGenerating(item.at)" role="status" class="py-6 text-center">{{ t('channelStatus.quality.regenerating') }}</p>
        <img v-else-if="item.image" :src="`data:image/png;base64,${item.image}`" class="max-h-64 w-full rounded-lg object-contain" :alt="`${t('channelStatus.quality.sample')} · ${formatStamp(item.at)}`" />
        <p v-else class="py-6 text-center text-xs" :class="item.failure ? 'text-amber-700 dark:text-amber-400' : 'text-gray-500'" :role="item.failure ? 'alert' : undefined">
          {{ item.failure ? t(`channelStatus.quality.${item.failure}`) : t('channelStatus.quality.sampleEmpty') }}
        </p>
        <button v-if="auth.isAdmin" type="button" class="mt-2 text-primary-600 underline disabled:opacity-50" :disabled="regenerating !== null || isGenerating(item.at)" @click="regenerate(item.at)">{{ t(isGenerating(item.at) ? 'channelStatus.quality.regenerating' : 'channelStatus.quality.regenerate') }}</button>
        <PelicanReview v-if="!isGenerating(item.at) && item.pelican_review && (!item.failure || item.failure !== item.pelican_review.failure)" :review="item.pelican_review" />
      </figure>
    </div>
    <p v-else class="text-xs text-gray-500">{{ t('channelStatus.quality.sampleEmpty') }}</p>
    <p v-if="failedAt !== null" role="alert" class="rounded-lg bg-amber-50 p-2 text-amber-800">
      {{ t('channelStatus.quality.loadSample', { name, time: formatStamp(failedAt) }) }}
    </p>
    <figure v-if="selected && (selected.image || isGenerating(selected.at))" class="rounded-xl border border-gray-200 p-2 dark:border-dark-700">
      <figcaption class="mb-2 text-xs">{{ t('channelStatus.quality.sample') }} · {{ formatStamp(selected.at) }}</figcaption>
      <p v-if="isGenerating(selected.at)" role="status" class="py-6 text-center">{{ t('channelStatus.quality.regenerating') }}</p>
      <img v-else-if="selected.image" :src="`data:image/png;base64,${selected.image}`" class="max-h-80 w-full rounded-lg object-contain" :alt="`${t('channelStatus.quality.sample')} · ${formatStamp(selected.at)}`" />
      <PelicanReview v-if="!isGenerating(selected.at) && selected.pelican_review" :review="selected.pelican_review" />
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
            <th v-if="auth.isAdmin" class="p-2">{{ t('channelStatus.quality.regenerate') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in viewDetail.history" :key="row.checked_at" :class="{ 'bg-primary-50 dark:bg-primary-900/20': stamp(row) === selected?.at }">
            <td class="p-2">
              <button v-if="row.has_image" type="button" class="text-primary-600 underline dark:text-primary-400" :disabled="loading || regenerating !== null" @click="select(row)">
                {{ formatDateTimeToMinute(row.checked_at!) }}
              </button>
              <span v-else-if="row.checked_at">{{ formatDateTimeToMinute(row.checked_at) }}</span>
            </td>
            <td v-for="key in qualityTasks" :key="key" class="p-2" :class="{ 'text-amber-700 dark:text-amber-400': row.streak?.[key] || row.failures?.[key] }">
              <template v-if="key === 'pelican'">
                <span v-if="isGenerating(stamp(row))" role="status">{{ t('channelStatus.quality.regenerating') }}</span>
                <span v-else-if="row.pelican_review?.score != null">{{ row.pelican_review.score }}</span>
                <span v-else-if="row.pelican_review?.failure" class="text-amber-700 dark:text-amber-400">{{ t(`channelStatus.quality.${row.pelican_review.failure}`) }}</span>
                <template v-else>{{ row.has_image ? t('channelStatus.quality.imageReady') : row.failures?.pelican ? t(`channelStatus.quality.${row.failures.pelican}`) : '—' }}</template>
              </template>
              <template v-else>
                {{ row.failures?.[key] ? t(`channelStatus.quality.${row.failures[key]}`) : (row.scores?.[key] ?? '—') }}
              </template>
            </td>
            <td class="p-2">{{ isGenerating(stamp(row)) ? '—' : row.score?.toFixed(1) ?? '—' }}</td>
            <td class="p-2">{{ t(`channelStatus.quality.${row.status}`) }}</td>
            <td v-if="auth.isAdmin" class="p-2">
              <button v-if="row.checked_at" type="button" class="text-primary-600 underline disabled:opacity-50" :disabled="regenerating !== null || isGenerating(stamp(row))" @click="regenerate(stamp(row))">{{ t(isGenerating(stamp(row)) ? 'channelStatus.quality.regenerating' : 'channelStatus.quality.regenerate') }}</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { qualityTasks, status, syncQuality, type ChannelQuality, type QualityDetail, type QualityImage } from '@/api/channelMonitor'
import { formatDateTimeToMinute } from '@/utils/format'
import { useAuthStore } from '@/stores/auth'
import { regeneratePelican } from '@/api/admin/channelMonitor'
import PelicanReview from './PelicanReview.vue'

const props = defineProps<{ detail: QualityDetail; id: number; name: string }>()
const { t } = useI18n()
const auth = useAuthStore()
const refreshed = ref<QualityDetail>()
const viewDetail = computed(() => refreshed.value ?? props.detail)
const regenerating = ref<number | null>(null)
const notice = ref('')
const regenerateFailed = ref(false)
let regenerateController: AbortController | undefined
const selected = ref<QualityImage>()
const failedAt = ref<number | null>(null)
const loading = ref(false)
const recent = computed(() => [...(viewDetail.value.recent ?? [])].sort((a, b) => b.at - a.at).slice(0, 3))
let controller: AbortController | undefined
let pollController: AbortController | undefined
let pollTimer: ReturnType<typeof setInterval> | undefined
const pollFailed = ref(false)
const sharedPending = computed(() => (viewDetail.value.history ?? []).filter(row => row.regenerating && stamp(row) !== regenerating.value))
function isGenerating(at: number) {
  return regenerating.value === at || !!viewDetail.value.history?.some(row => stamp(row) === at && row.regenerating) || !!viewDetail.value.recent?.some(image => image.at === at && image.regenerating)
}
async function sync() {
  if (pollController || regenerating.value !== null || document.visibilityState === 'hidden') return
  const request = new AbortController()
  pollController = request
  const at = selected.value?.at ?? 0
  try {
    const { quality } = await syncQuality(props.id, at, request.signal)
    if (request.signal.aborted) return
    if (!quality?.history) throw new Error('refresh')
    refreshed.value = quality
    pollFailed.value = !!quality.failed
    if (selected.value?.at === at && quality.sample_at === at) {
      const row = quality.history?.find(row => stamp(row) === at)
      selected.value = { at, image: quality.image, regenerating: row?.regenerating, pelican_review: row?.pelican_review }
    }
  } catch {
    if (!request.signal.aborted) pollFailed.value = true
  } finally {
    if (pollController === request) pollController = undefined
  }
}
onMounted(() => { pollTimer = setInterval(() => { void sync() }, 3000) })
function reset() {
  controller?.abort()
  regenerateController?.abort()
  pollController?.abort()
  pollController = undefined
  pollFailed.value = false
  refreshed.value = undefined
  regenerating.value = null
  notice.value = ''
  selected.value = undefined
  failedAt.value = null
  loading.value = false
}
watch(() => [props.id, props.detail], reset)
onBeforeUnmount(() => { controller?.abort(); regenerateController?.abort(); pollController?.abort(); clearInterval(pollTimer) })
function formatStamp(at: number) {
  return formatDateTimeToMinute(new Date(at * 1000).toISOString())
}
function stamp(row: ChannelQuality) {
  return Math.floor(Date.parse(row.checked_at || '') / 1000)
}
async function regenerate(at: number) {
  if (!auth.isAdmin || regenerating.value !== null || isGenerating(at)) return
  pollController?.abort()
  pollController = undefined
  controller?.abort()
  loading.value = false
  regenerateController = new AbortController()
  const { signal } = regenerateController
  regenerating.value = at
  regenerateFailed.value = false
  notice.value = t('channelStatus.quality.regenerateRunning', { name: props.name, time: formatStamp(at) })
  let saved = false
  try {
    const image = await regeneratePelican(props.id, at, signal)
    if (signal.aborted) return
    saved = true
    selected.value = image
    failedAt.value = null
    const { quality } = await status(props.id, at, { signal })
    if (signal.aborted) return
    if (!quality || quality.failed) throw new Error('refresh')
    refreshed.value = quality
    notice.value = t('channelStatus.quality.regenerateDone', { name: props.name, time: formatStamp(at) })
    if (image.pelican_review?.failure) {
      regenerateFailed.value = true
      notice.value += ` · ${t('channelStatus.quality.noScore')} · ${t(`channelStatus.quality.${image.pelican_review.failure}`)}`
    }
  } catch (error: unknown) {
    if (signal.aborted) return
    regenerateFailed.value = true
    const reason = (error as { response?: { data?: { message?: string } } })?.response?.data?.message
    notice.value = t(saved ? 'channelStatus.quality.regenerateRefresh' : 'channelStatus.quality.regenerateError', { name: props.name, time: formatStamp(at) })
    if (!saved && reason) notice.value += ` · ${reason}`
  } finally {
    if (!signal.aborted) regenerating.value = null
  }
}
async function select(row: ChannelQuality) {
  controller?.abort()
  const at = stamp(row)
  failedAt.value = null
  selected.value = undefined
  if (isGenerating(at)) {
    selected.value = { at, regenerating: true }
    loading.value = false
    return
  }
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
    const current = quality?.history?.find(item => stamp(item) === at)
    if (current?.regenerating) {
      refreshed.value = quality
      selected.value = { at, regenerating: true }
    } else if (!quality?.image || quality.sample_at !== at) failedAt.value = at
    else selected.value = { at, image: quality.image, pelican_review: current?.pelican_review ?? row.pelican_review }
  } catch {
    if (!signal.aborted) failedAt.value = at
  } finally {
    if (!signal.aborted) loading.value = false
  }
}
</script>

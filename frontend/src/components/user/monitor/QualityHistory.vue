<template>
  <section class="mb-5 space-y-3 text-sm">
    <div v-if="notice || pollFailed || failedAt !== null" class="sticky top-0 z-20 max-h-40 space-y-1 overflow-auto break-words bg-white dark:bg-dark-800">
      <p v-if="notice" :role="regenerateFailed ? 'alert' : 'status'" class="rounded-lg p-2" :class="noticeTone">{{ notice }}</p>
      <p v-if="pollFailed" role="alert" class="rounded-lg bg-amber-50 p-2 text-amber-800">{{ t('channelStatus.quality.syncFailed', { name }) }}</p>
      <p v-if="failedAt !== null" role="alert" class="rounded-lg bg-amber-50 p-2 text-amber-800">{{ t('channelStatus.quality.loadSample', { name, time: formatStamp(failedAt) }) }}</p>
    </div>
    <h3 class="font-semibold">{{ t('channelStatus.quality.history') }}</h3>
    <div v-if="rounds.length" class="grid grid-cols-2 gap-2 sm:grid-cols-4">
      <div v-for="metric in metrics" :key="metric.label" class="rounded-xl bg-gray-50 px-3 py-2 dark:bg-dark-900/60">
        <p class="text-xs text-gray-600 dark:text-gray-300">{{ t(`channelStatus.quality.${metric.label}`) }}</p>
        <strong class="text-xl tabular-nums" :class="metric.tone">{{ metric.value }}</strong>
        <p class="text-xs text-gray-500 dark:text-gray-400">{{ metric.note }}</p>
      </div>
    </div>
    <details class="text-xs leading-5 text-gray-600 dark:text-gray-300">
      <summary class="cursor-pointer font-medium text-primary-700 dark:text-primary-300">{{ t('channelStatus.quality.rules') }}</summary>
      <p>{{ t('channelStatus.quality.method') }}</p>
      <p>{{ t('channelStatus.quality.coverageHint') }}</p>
      <p v-if="auth.isAdmin">{{ t('channelStatus.quality.regenerateHint') }}</p>
    </details>
    <p v-if="viewDetail.scheduled" role="status" class="rounded-lg bg-blue-50 p-2 text-blue-800 dark:bg-blue-950 dark:text-blue-200">
      {{ t('channelStatus.quality.scheduled') }} · {{ progressText(viewDetail.scheduled) }}
    </p>
    <p v-if="viewDetail.failed" role="alert" class="rounded-lg bg-amber-50 p-2 text-amber-800">
      {{ t('channelStatus.quality.loadImage', { name }) }}
    </p>
    <p v-if="auth.isAdmin" class="text-xs text-gray-500">{{ t('channelStatus.quality.quotaHint') }}</p>
    <p v-for="row in sharedPending" :key="row.checked_at" role="status" class="rounded-lg bg-blue-50 p-2 text-blue-800 dark:bg-blue-950 dark:text-blue-200">{{ t('channelStatus.quality.regenerateRunning', { name, time: formatStamp(stamp(row)) }) }}</p>
    <h4 class="text-xs font-medium">{{ t('channelStatus.quality.recent') }}</h4>
    <div v-if="recent.length" class="flex snap-x snap-mandatory gap-3 overflow-x-auto pb-1 sm:grid sm:grid-cols-3">
      <figure v-for="item in recent" :key="item.at" class="flex min-w-0 basis-[86%] shrink-0 snap-start flex-col rounded-xl border border-gray-200 p-3 dark:border-dark-700">
        <figcaption class="mb-2 flex flex-wrap justify-between gap-1 text-xs font-medium">
          {{ formatStamp(item.at) }}
          <span v-if="!isGenerating(item.at) && rowAt(item.at)?.drawing_ms" class="tabular-nums text-gray-500 dark:text-gray-400">{{ duration(rowAt(item.at)?.drawing_ms) }}</span>
        </figcaption>
        <div class="sample">
          <p v-if="isGenerating(item.at)" role="status" class="flex min-h-32 flex-col items-center justify-center gap-2 text-center text-xs text-blue-700 dark:text-blue-300">
            <span aria-hidden="true" class="h-5 w-5 rounded-full border-2 border-current border-t-transparent motion-safe:animate-spin"></span>
            {{ progressText(rowAt(item.at)?.progress, item.at) }}
          </p>
          <a v-else-if="item.image" :href="`data:image/png;base64,${item.image}`" class="block h-full w-full cursor-zoom-in rounded-lg bg-white" :aria-label="`${t('channelStatus.quality.zoom')} · ${formatStamp(item.at)}`" @click.prevent="openPreview(item)">
            <img :src="`data:image/png;base64,${item.image}`" class="h-full w-full rounded-lg object-contain" :alt="`${t('channelStatus.quality.sample')} · ${formatStamp(item.at)}`" />
          </a>
          <p v-else class="py-6 text-center text-xs" :class="item.failure ? 'text-amber-700 dark:text-amber-400' : 'text-gray-500'" :role="item.failure ? 'alert' : undefined">
            {{ item.failure ? t(`channelStatus.quality.${item.failure}`) : t('channelStatus.quality.sampleEmpty') }}
            <span v-if="item.failure && !auth.isAdmin" class="mt-1 block">{{ t('channelStatus.quality.retryHint') }}</span>
          </p>
        </div>
        <details v-if="auth.isAdmin && item.failure && !isGenerating(item.at)" class="my-2 text-xs text-gray-600 dark:text-gray-300">
          <summary class="cursor-pointer">{{ t('channelStatus.quality.failureDetails') }}</summary>
          <p>{{ name }} · {{ formatStamp(item.at) }}</p>
          <p>{{ t('channelStatus.quality.duration') }}: {{ duration(rowAt(item.at)?.drawing_ms) }}</p>
        </details>
        <DrawingSource v-if="auth.isAdmin" :id="id" :at="item.at" :name="name" :generating="isGenerating(item.at)" />
        <PelicanReview v-if="!isGenerating(item.at) && item.pelican_review && (!item.failure || item.failure !== item.pelican_review.failure)" :review="item.pelican_review" />
        <p v-if="errorAt === item.at" class="my-2 break-words text-xs text-red-700 dark:text-red-300">{{ notice }}</p>
        <div class="mt-auto pt-2">
          <button v-if="auth.isAdmin" type="button" class="action w-full" :disabled="regenerating !== null || isGenerating(item.at)" @click="regenerate(item.at)">{{ t(isGenerating(item.at) ? 'channelStatus.quality.regenerating' : 'channelStatus.quality.regenerate') }}</button>
        </div>
      </figure>
    </div>
    <p v-else class="text-xs text-gray-500">{{ t('channelStatus.quality.sampleEmpty') }}</p>
    <figure v-if="selected && !preview && !recent.some(item => item.at === selected?.at && item.image) && (selected.image || isGenerating(selected.at))" class="rounded-xl border border-gray-200 p-2 dark:border-dark-700">
      <figcaption class="mb-2 text-xs">{{ t('channelStatus.quality.sample') }} · {{ formatStamp(selected.at) }}</figcaption>
      <p v-if="isGenerating(selected.at)" role="status" class="py-6 text-center">{{ t('channelStatus.quality.regenerating') }}</p>
      <a v-else-if="selected.image" :href="`data:image/png;base64,${selected.image}`" class="block cursor-zoom-in rounded-lg bg-white" :aria-label="`${t('channelStatus.quality.zoom')} · ${formatStamp(selected.at)}`" @click.prevent="openPreview(selected)">
        <img :src="`data:image/png;base64,${selected.image}`" class="max-h-80 w-full rounded-lg object-contain" :alt="`${t('channelStatus.quality.sample')} · ${formatStamp(selected.at)}`" />
      </a>
      <PelicanReview v-if="!isGenerating(selected.at) && selected.pelican_review" :review="selected.pelican_review" />
    </figure>
    <dialog ref="dialog" class="m-auto max-w-[95vw] rounded-xl bg-white p-3 backdrop:bg-black/75 dark:bg-dark-800 dark:text-gray-100" :aria-label="t('channelStatus.quality.zoom')" @keydown.left.prevent="move(-1)" @keydown.right.prevent="move(1)" @keydown.esc.stop @click.self="dialog?.close()" @close="closePreview">
      <template v-if="preview">
        <div class="mb-2 flex items-center justify-between gap-3">
          {{ formatStamp(preview.at) }}
          <button type="button" class="p-1" @click="dialog?.close()">{{ t('channelStatus.quality.closePreview') }} ×</button>
        </div>
        <div v-if="gallery.length > 1" class="mb-2 flex justify-between">
          <button class="action" type="button" @click="move(-1)">{{ t('channelStatus.quality.previous') }}</button>
          <button class="action" type="button" @click="move(1)">{{ t('channelStatus.quality.next') }}</button>
        </div>
        <img :src="`data:image/png;base64,${preview.image}`" class="max-h-[60vh] w-[80vw] max-w-5xl object-contain" :alt="t('channelStatus.quality.sample')" />
        <PelicanReview v-if="preview.pelican_review" :review="preview.pelican_review" />
      </template>
    </dialog>
    <div v-if="points.some(point => point.score != null)" class="rounded-xl border border-gray-200 p-3 text-xs dark:border-dark-700">
      <div class="flex justify-between font-medium"><span>{{ t('channelStatus.quality.trend') }}</span><span>0 – 100</span></div>
      <svg class="mt-2 h-14 w-full text-blue-700 dark:text-blue-300" viewBox="0 0 600 110" preserveAspectRatio="none" role="img" :aria-label="t('channelStatus.quality.trend')">
        <path d="M0 5H600 M0 55H600 M0 105H600" fill="none" stroke="currentColor" opacity="0.18" />
        <template v-for="(point, i) in points" :key="point.at">
          <g v-if="point.score != null">
            <line v-if="i && points[i-1].score != null && point.at - points[i-1].at < 5400" :x1="points[i-1].x" :y1="105 - (points[i-1].score ?? 0)" :x2="point.x" :y2="105 - point.score" stroke="currentColor" stroke-width="3" />
            <circle :cx="point.x" :cy="105 - point.score" r="0.5" stroke="currentColor" stroke-width="5" vector-effect="non-scaling-stroke" fill="currentColor"><title>{{ formatStamp(point.at) }} · {{ point.score }}</title></circle>
          </g>
        </template>
      </svg>
      <div class="flex justify-between tabular-nums"><span>{{ formatStamp(points[0].at) }}</span><span v-if="points.length > 1">{{ formatStamp(points[points.length - 1].at) }}</span></div>
    </div>
    <div class="history max-h-64 overflow-auto rounded-lg border border-gray-100 dark:border-dark-700">
      <table class="w-full whitespace-nowrap text-left text-xs tabular-nums">
        <thead class="sticky top-0 bg-gray-50 dark:bg-dark-800">
          <tr>
            <th class="p-2">{{ t('channelStatus.quality.time') }}</th>
            <th v-for="key in qualityTasks" :key="key" class="p-2">{{ t(`channelStatus.quality.${key}`) }}</th>
            <th class="p-2">{{ t('channelStatus.quality.duration') }}</th>
            <th class="p-2">{{ t('channelStatus.quality.composite') }}</th>
            <th class="p-2">{{ t('channelStatus.quality.result') }}</th>
            <th v-if="auth.isAdmin" class="p-2">{{ t('channelStatus.quality.regenerate') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in rounds" :data-open="expanded === stamp(row)" :key="row.checked_at" :class="{ 'bg-primary-50 dark:bg-primary-900/20': stamp(row) === selected?.at }">
            <td class="p-2">
              <button v-if="row.has_image" type="button" class="text-primary-800 underline dark:text-primary-300" :disabled="loading || regenerating !== null" @click="select(row)">
                {{ formatStamp(stamp(row)) }}
              </button>
              <span v-else-if="row.checked_at">{{ formatStamp(stamp(row)) }}</span>
            </td>
            <td v-for="key in qualityTasks" :data-label="t(`channelStatus.quality.${key}`)" class="sub p-2" :key="key" :class="{ 'text-amber-700 dark:text-amber-400': (key !== 'pelican' || !isGenerating(stamp(row))) && (row.streak?.[key] || row.failures?.[key]) }">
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
            <td class="sub p-2" :data-label="t('channelStatus.quality.duration')">
              <span v-if="isGenerating(stamp(row))" class="text-blue-700 dark:text-blue-300">{{ elapsed(row) }}</span>
              <span v-else>{{ duration(row.drawing_ms) }}</span>
            </td>
            <td class="p-2">
              {{ isGenerating(stamp(row)) ? '—' : row.score?.toFixed(1) ?? '—' }}
              <small class="block text-xs text-amber-700 dark:text-amber-400" v-if="!isGenerating(stamp(row)) && row.score != null && !complete(row)">{{ t('channelStatus.quality.threeOnly') }}</small>
            </td>
            <td class="p-2">
              <span v-if="isGenerating(stamp(row))" class="block text-blue-700 sm:hidden dark:text-blue-300">{{ t('channelStatus.quality.regenerating') }}</span>
              {{ t(`channelStatus.quality.${row.status === 'passed' && (row.failures?.pelican || row.pelican_review?.failure || isGenerating(stamp(row))) ? 'reasoningOK' : row.status}`) }}
              <span v-if="!isGenerating(stamp(row)) && (row.failures?.pelican || row.pelican_review?.failure)" class="block text-amber-700 dark:text-amber-400">
                {{ t(row.failures?.pelican ? 'channelStatus.quality.drawingFailed' : 'channelStatus.quality.reviewFailed') }}
              </span>
            </td>
            <td class="p-2 sm:hidden">
              <button type="button" class="action" :aria-expanded="expanded === stamp(row)" @click="expanded = expanded === stamp(row) ? null : stamp(row)">{{ t(expanded === stamp(row) ? 'channelStatus.quality.collapse' : 'channelStatus.quality.expand') }}</button>
            </td>
            <td v-if="auth.isAdmin" class="sub p-2">
              <button v-if="row.checked_at" type="button" class="action regenerate" :disabled="regenerating !== null || isGenerating(stamp(row))" @click="regenerate(stamp(row))">{{ t(isGenerating(stamp(row)) ? 'channelStatus.quality.regenerating' : 'channelStatus.quality.regenerate') }}</button>
              <DrawingSource v-if="row.checked_at" :id="id" :at="stamp(row)" :name="name" :generating="isGenerating(stamp(row))" />
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useNow } from '@vueuse/core'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { qualityTasks, status, syncQuality, type DrawingProgress, type ChannelQuality, type QualityDetail, type QualityImage } from '@/api/channelMonitor'
import { formatDateTimeToMinute } from '@/utils/format'
import { useAuthStore } from '@/stores/auth'
import { regeneratePelican } from '@/api/admin/channelMonitor'
import PelicanReview from './PelicanReview.vue'
import DrawingSource from './DrawingSource.vue'

const props = defineProps<{ detail: QualityDetail; id: number; name: string }>()
const { t, locale } = useI18n()
const expanded = ref<number | null>(null)
const errorAt = ref<number | null>(null)
const auth = useAuthStore()
const refreshed = ref<QualityDetail>()
const viewDetail = computed(() => refreshed.value ?? props.detail)
const regenerating = ref<number | null>(null)
const notice = ref('')
const regenerateFailed = ref(false)
const partial = ref(false)
const noticeTone = computed(() => {
  if (partial.value) return 'bg-amber-50 text-amber-800 dark:bg-amber-950 dark:text-amber-200'
  if (regenerateFailed.value) return 'bg-red-50 text-red-800 dark:bg-red-950 dark:text-red-200'
  if (regenerating.value !== null) return 'bg-blue-50 text-blue-800 dark:bg-blue-950 dark:text-blue-200'
  return 'bg-emerald-50 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-200'
})
const now = useNow({ interval: 1000 })
const started = ref(0)
const dialog = ref<HTMLDialogElement>()
const preview = ref<QualityImage>()
function closePreview() {
  preview.value = undefined
  selected.value = undefined
}
function openPreview(image: QualityImage) {
  preview.value = image
  if (!dialog.value?.open) dialog.value?.showModal?.()
}
const gallery = computed(() => {
  const images = recent.value.filter(item => item.image && !isGenerating(item.at))
  const older = selected.value
  if (older?.image && !isGenerating(older.at) && !images.some(item => item.at === older.at)) images.push(older)
  return images
})
function move(step: number) {
  const images = gallery.value
  if (images.length < 2) return
  const index = images.findIndex(item => item.at === preview.value?.at)
  preview.value = images[(index + step + images.length) % images.length]
}
function rowAt(at: number) {
  return viewDetail.value.history?.find(row => stamp(row) === at)
}
function duration(ms?: number) {
  return ms ? `${(ms / 1000).toFixed(1)}s` : '—'
}
function progressText(progress?: DrawingProgress, at?: number) {
  const start = progress?.started_ms || (at === regenerating.value ? started.value : 0)
  const parts = [t(`channelStatus.quality.${progress?.stage || 'requesting'}`)]
  if (start) parts.push(`${Math.max(0, Math.floor((now.value.getTime() - start) / 1000))}s`)
  if (auth.isAdmin && progress?.bytes) parts.push(t('channelStatus.quality.received', { size: (progress.bytes / 1024).toFixed(1) }))
  return parts.join(' · ')
}
let regenerateController: AbortController | undefined
const selected = ref<QualityImage>()
const failedAt = ref<number | null>(null)
const loading = ref(false)
const recent = computed(() => [...(viewDetail.value.recent ?? [])].sort((a, b) => b.at - a.at).slice(0, 3))
let controller: AbortController | undefined
let refreshing = false
let pollController: AbortController | undefined
let pollTimer: ReturnType<typeof setInterval> | undefined
const pollFailed = ref(false)
const sharedPending = computed(() => (viewDetail.value.history ?? []).filter(row => row.regenerating && stamp(row) !== regenerating.value))
function isGenerating(at: number) {
  return regenerating.value === at || !!viewDetail.value.history?.some(row => stamp(row) === at && row.regenerating) || !!viewDetail.value.recent?.some(image => image.at === at && image.regenerating)
}
const rounds = computed(() => [...(viewDetail.value.history ?? [])].sort((a, b) => stamp(b) - stamp(a)))
function complete(row: ChannelQuality) {
  return row.score != null && row.pelican_review?.score != null && !row.failures?.pelican && !row.pelican_review.failure && !isGenerating(stamp(row))
}
const points = computed(() => {
  const rows = rounds.value.filter(row => Number.isFinite(stamp(row))).reverse()
  if (!rows.length) return []
  const start = stamp(rows[0])
  const span = stamp(rows[rows.length - 1]) - start
  return rows.map(row => ({ at: stamp(row), score: complete(row) ? row.score : null, x: span ? 5 + 590 * (stamp(row) - start) / span : 300 }))
})
const metrics = computed(() => {
  const latest = rounds.value[0]
  if (!latest) return []
  const finished = rounds.value.filter(row => !isGenerating(stamp(row)))
  const full = finished.filter(complete)
  const scores = [latest.scores?.candy, latest.scores?.logic, latest.scores?.code]
  const mean = scores.every(n => n != null) ? scores.reduce<number>((sum, n) => sum + (n ?? 0), 0) / 3 : null
  const time = latest.checked_at ? formatStamp(stamp(latest)) : '—'
  return [
    { label: 'lastFull', tone: 'text-blue-700 dark:text-blue-300', value: full[0]?.score?.toFixed(1) ?? '—', note: full[0]?.checked_at ? formatStamp(stamp(full[0])) : '—' },
    { label: 'mean', value: mean?.toFixed(1) ?? '—', note: time },
    {
      label: 'drawingScore',
      tone: isGenerating(stamp(latest)) ? 'text-sm text-blue-700 dark:text-blue-300' : '',
      value: isGenerating(stamp(latest)) ? t('channelStatus.quality.regenerating') : latest.pelican_review?.score ?? '—',
      note: time
    },
    { label: 'coverage', value: finished.length ? `${(full.length * 100 / finished.length).toFixed(1)}%` : '—', note: `${full.length} / ${finished.length}` }
  ]
})
function elapsed(row: ChannelQuality) {
  const start = row.progress?.started_ms || (regenerating.value === stamp(row) ? started.value : 0)
  return start ? `${Math.max(0, Math.floor((now.value.getTime() - start) / 1000))}s` : '—'
}
function stopPollingRequest() {
  pollController?.abort()
  pollController = undefined
}
async function sync() {
  if (pollController || refreshing || document.visibilityState === 'hidden') return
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
  expanded.value = null
  errorAt.value = null
  refreshing = false
  if (dialog.value?.open) dialog.value.close()
  preview.value = undefined
  regenerateFailed.value = false
  partial.value = false
  controller?.abort()
  regenerateController?.abort()
  stopPollingRequest()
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
  if (!Number.isFinite(at)) return '—'
  const date = new Date(at * 1000)
  if (!locale.value.startsWith('zh')) return formatDateTimeToMinute(date, locale.value)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
}
function stamp(row: ChannelQuality) {
  return Math.floor(Date.parse(row.checked_at || '') / 1000)
}
async function regenerate(at: number) {
  if (!auth.isAdmin || regenerating.value !== null || isGenerating(at)) return
  errorAt.value = null
  stopPollingRequest()
  controller?.abort()
  loading.value = false
  regenerateController = new AbortController()
  const { signal } = regenerateController
  started.value = Date.now()
  partial.value = false
  regenerating.value = at
  regenerateFailed.value = false
  notice.value = t('channelStatus.quality.regenerateRunning', { name: props.name, time: formatStamp(at) })
  let saved = false
  try {
    const image = await regeneratePelican(props.id, at, signal)
    if (signal.aborted) return
    refreshing = true
    stopPollingRequest()
    saved = true
    selected.value = image
    failedAt.value = null
    const { quality } = await status(props.id, at, { signal })
    if (signal.aborted) return
    if (!quality || quality.failed) throw new Error('refresh')
    refreshed.value = quality
    pollFailed.value = false
    notice.value = t('channelStatus.quality.regenerateDone', { name: props.name, time: formatStamp(at) })
    if (image.pelican_review?.failure) {
      partial.value = true
      errorAt.value = at
      regenerateFailed.value = true
      notice.value += ` · ${t('channelStatus.quality.noScore')} · ${t(`channelStatus.quality.${image.pelican_review.failure}`)}`
    }
  } catch (error: unknown) {
    if (signal.aborted) return
    regenerateFailed.value = true
    errorAt.value = at
    partial.value = saved
    const failure = error as { message?: string; response?: { data?: { message?: string } } }
    const reason = failure?.response?.data?.message || failure?.message
    notice.value = t(saved ? 'channelStatus.quality.regenerateRefresh' : 'channelStatus.quality.regenerateError', { name: props.name, time: formatStamp(at) })
    if (!saved && reason) notice.value += ` · ${reason}`
  } finally {
    if (!signal.aborted) {
      refreshing = false
      regenerating.value = null
    }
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
    openPreview(local)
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
    } else if (!quality?.image || quality.sample_at !== at) {
      failedAt.value = at
    } else {
      selected.value = { at, image: quality.image, pelican_review: current?.pelican_review ?? row.pelican_review }
      if (dialog.value?.showModal) openPreview(selected.value)
    }
  } catch {
    if (!signal.aborted) failedAt.value = at
  } finally {
    if (!signal.aborted) loading.value = false
  }
}
</script>

<style scoped>
.sample {
  @apply flex aspect-[4/3] items-center justify-center rounded-lg bg-gray-50 dark:bg-dark-900/60;
}
.action {
  @apply rounded-lg border border-gray-300 px-2 py-1.5 text-xs font-medium text-gray-800 hover:bg-gray-100 disabled:opacity-50 dark:border-dark-600 dark:text-gray-100 dark:hover:bg-dark-700;
}
@media (max-width: 639px) {
  .history { max-height: none; }
  thead { display: none; }
  table, tbody { display: block; }
  tr {
    display: grid;
    grid-template-columns: 1.4fr 1fr 1fr auto;
    align-items: center;
    white-space: normal;
    border-bottom: 1px solid #94a3b840;
  }
  td { min-width: 0; overflow-wrap: anywhere; }
  .sub { display: none; }
  tr[data-open="true"] .sub {
    display: flex;
    grid-column: 1 / -1;
    justify-content: space-between;
    order: 1;
  }
  .sub::before { content: attr(data-label); }
}
</style>

<template>
  <details class="my-2 whitespace-normal break-words text-xs text-gray-600 dark:text-gray-300" @toggle="toggle">
    <summary class="cursor-pointer">{{ t('channelStatus.quality.sourceTitle') }}</summary>
    <p>{{ name }} · {{ formatDateTimeToMinute(new Date(at * 1000)) }}</p>
    <p>{{ t('channelStatus.quality.sourceRetention') }}</p>
    <p v-if="loading" role="status">{{ t('channelStatus.quality.sourceLoading') }}</p>
    <p v-if="failed" role="alert" class="my-2 text-red-700 dark:text-red-300">
      {{ t('channelStatus.quality.sourceError', { name, time: formatDateTimeToMinute(new Date(at * 1000)) }) }}
    </p>
    <button v-if="opened" type="button" class="my-2 underline" :disabled="loading || generating" @click="load">{{ t('channelStatus.quality.sourceRefresh') }}</button>
    <p v-if="loaded && !loading && !failed && !attempts.length">{{ t('channelStatus.quality.sourceEmpty') }}</p>
    <article v-for="(attempt, index) in attempts" :key="`${attempt.created_at}-${index}`" class="my-2 rounded border border-gray-200 p-2 dark:border-dark-700">
      <p>{{ formatDateTimeToMinute(attempt.created_at) }} · {{ (attempt.drawing_ms / 1000).toFixed(1) }}s</p>
      <p :class="{ 'text-amber-700 dark:text-amber-400': attempt.failure }">{{ t(`channelStatus.quality.${attempt.failure || 'imageReady'}`) }}</p>
      <p v-if="attempt.detail" class="my-1">{{ attempt.detail }}</p>
      <p v-if="attempt.truncated" class="my-1 text-amber-700 dark:text-amber-400">{{ t('channelStatus.quality.sourceTruncated') }}</p>
      <template v-if="attempt.raw">
        <button type="button" class="my-1 underline" @click="download(attempt, index)">{{ t('channelStatus.quality.sourceDownload') }}</button>
        <pre class="max-h-60 max-w-full overflow-auto whitespace-pre-wrap break-all rounded bg-gray-50 p-2 dark:bg-dark-900">{{ attempt.raw }}</pre>
      </template>
      <p v-else>{{ t('channelStatus.quality.sourceNoText') }}</p>
    </article>
  </details>
</template>

<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { saveAs } from 'file-saver'
import { drawingAttempts, type DrawingAttempt } from '@/api/admin/channelMonitor'
import { formatDateTimeToMinute } from '@/utils/format'

const props = defineProps<{ id: number; at: number; name: string; generating?: boolean }>()
const { t } = useI18n()
const opened = ref(false)
const loading = ref(false)
const loaded = ref(false)
const failed = ref(false)
const attempts = ref<DrawingAttempt[]>([])
let controller: AbortController | undefined

async function load() {
  controller?.abort()
  if (!opened.value || props.generating) {
    loading.value = false
    return
  }
  controller = new AbortController()
  const { signal } = controller
  loading.value = true
  failed.value = false
  try {
    const rows = await drawingAttempts(props.id, props.at, signal)
    if (signal.aborted) return
    attempts.value = rows
    loaded.value = true
  } catch {
    if (!signal.aborted) failed.value = true
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

function toggle(event: Event) {
  const open = (event.target as HTMLDetailsElement).open
  if (opened.value === open) return
  opened.value = open
  void load()
}

function download(attempt: DrawingAttempt, index: number) {
  // Keep untrusted output inert when downloaded; users can inspect it in a text editor.
  saveAs(new Blob([attempt.raw], { type: 'text/plain;charset=utf-8' }), `drawing-${props.id}-${props.at}-${index + 1}.svg.txt`)
}

watch(() => [props.id, props.at], () => {
  attempts.value = []
  loaded.value = false
  failed.value = false
  void load()
})
watch(() => props.generating, () => { void load() })
onBeforeUnmount(() => controller?.abort())
</script>

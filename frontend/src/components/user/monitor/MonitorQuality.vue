<template>
  <div
    role="status"
    class="w-full text-xs text-gray-500 dark:text-gray-400"
    :class="compact ? 'mt-1.5' : 'mt-3 rounded-xl bg-gray-50 px-3 py-2.5 dark:bg-dark-900/50'"
  >
    <div class="flex flex-wrap items-center gap-x-2 gap-y-1" :class="{ 'justify-between': !compact }">
      <span v-if="!compact">{{ t('channelStatus.quality.label') }}</span>
      <span :class="tone" class="font-semibold">
        {{ t(`channelStatus.quality.${status}`) }}
        <span v-if="fresh && quality.score != null" class="tabular-nums"> · {{ quality.score.toFixed(1) }}/100</span>
        <span v-else-if="!quality.scores && !quality.failures && (status === 'passed' || status === 'suspect')">
          {{ quality.passed }}/3
        </span>
        <span v-if="fresh && quality.score != null && partial"> · {{ t('channelStatus.quality.threeOnly') }}</span>
      </span>
      <span v-if="fresh && (quality.failures?.pelican || quality.pelican_review?.failure)" class="text-amber-700 dark:text-amber-400">
        {{ t(quality.failures?.pelican ? 'channelStatus.quality.drawingFailed' : 'channelStatus.quality.reviewFailed') }}
      </span>
      <time v-if="compact && quality.checked_at" :datetime="quality.checked_at">{{ formatDateTimeToMinute(quality.checked_at) }}</time>
    </div>
    <template v-if="!compact">
      <div v-if="fresh && (quality.scores || quality.failures)" class="mt-2 grid grid-cols-2 gap-x-4 gap-y-2">
        <div v-for="key in qualityScoredTasks" :key="key" class="flex flex-wrap justify-between gap-1">
          <span>{{ t(`channelStatus.quality.${key}`) }}</span>
          <span v-if="quality.failures?.[key]" class="text-amber-700 dark:text-amber-400">
            {{ t(`channelStatus.quality.${quality.failures[key]}`) }}
          </span>
          <strong v-else class="tabular-nums" :class="quality.streak?.[key] ? 'text-amber-700 dark:text-amber-400' : 'text-gray-800 dark:text-gray-200'">
            {{ quality.scores?.[key] ?? '—' }}
          </strong>
        </div>
      </div>
      <p v-if="fresh && quality.pelican_review" class="mt-2">
        <strong v-if="quality.pelican_review.score != null" class="tabular-nums text-gray-800 dark:text-gray-200">
          {{ t('channelStatus.quality.imageScore', { score: quality.pelican_review.score }) }}
        </strong>
        <span v-else role="alert" class="text-amber-700 dark:text-amber-400">
          {{ t('channelStatus.quality.noScore') }} · {{ t(`channelStatus.quality.${quality.pelican_review.failure || 'reviewer'}`) }}
        </span>
      </p>
      <p v-else-if="fresh && (quality.scores || quality.failures)" class="mt-2">
        {{ t('channelStatus.quality.drawingOnly') }}
        <span v-if="quality.failures?.pelican" class="text-amber-700 dark:text-amber-400">
          · {{ t(`channelStatus.quality.${quality.failures.pelican}`) }}
        </span>
      </p>
      <div v-if="fresh && quality.score != null" class="mt-2 h-1 overflow-hidden rounded bg-gray-200 dark:bg-dark-700">
        <div class="h-full rounded" :class="status === 'passed' && !partial ? 'bg-emerald-500' : 'bg-amber-500'" :style="{ width: `${quality.score}%` }"></div>
      </div>
      <div class="mt-2 flex flex-wrap items-center justify-between gap-1">
        <time v-if="quality.checked_at" :datetime="quality.checked_at">{{ formatDateTimeToMinute(quality.checked_at) }}</time>
        <span v-if="quality.checked_at" class="font-medium text-primary-600 dark:text-primary-400">{{ t('channelStatus.quality.details') }} →</span>
      </div>
      <span v-if="status === 'rechecking'" class="mt-1 block">{{ t('channelStatus.quality.retry') }}</span>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useNow } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { qualityScoredTasks, type ChannelQuality } from '@/api/channelMonitor'
import { formatDateTimeToMinute } from '@/utils/format'

const props = defineProps<{ quality: ChannelQuality; compact?: boolean }>()
const { t } = useI18n()
const now = useNow({ interval: 60_000 })
const status = computed(() => {
  const { checked_at, status } = props.quality
  if (props.quality.regenerating) return 'regenerating'
  if (checked_at && now.value.getTime() - Date.parse(checked_at) > 65 * 60_000) return 'stale'
  return status
})
const fresh = computed(() => status.value !== 'stale' && status.value !== 'regenerating')
const partial = computed(() => props.quality.score != null && props.quality.pelican_review?.score == null)
const tone = computed(() => {
  if (status.value === 'passed' && partial.value) return 'text-gray-700 dark:text-gray-200'
  if (status.value === 'passed') return 'text-emerald-700 dark:text-emerald-400'
  if (status.value === 'suspect') return 'text-red-700 dark:text-red-400'
  if (['drawing', 'rechecking', 'weak', 'incomplete'].includes(status.value)) return 'text-amber-700 dark:text-amber-400'
  return 'text-gray-600 dark:text-gray-300'
})
</script>

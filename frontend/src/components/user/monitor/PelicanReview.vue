<template>
  <div class="mt-2 break-words text-xs leading-5 text-gray-600 dark:text-gray-300">
    <template v-if="review.score != null">
      <strong class="tabular-nums text-gray-900 dark:text-gray-100">{{ t('channelStatus.quality.imageScore', { score: review.score }) }}</strong>
      <p v-if="review.issues?.length" class="text-amber-700 dark:text-amber-400">
        {{ review.issues.map(issue => t(`channelStatus.quality.issues.${issue}`)).join(' · ') }}
      </p>
      <details v-if="review.parts?.length">
        <summary class="cursor-pointer">{{ t('channelStatus.quality.breakdown') }}</summary>
        <div v-for="(key, i) in parts" :key="key" class="flex justify-between gap-1 tabular-nums">
          <span>{{ t(`channelStatus.quality.parts.${key}`) }}</span>
          <span>{{ review.parts[i] }}/20</span>
        </div>
      </details>
    </template>
    <p v-else role="alert" class="text-amber-700 dark:text-amber-400">
      {{ t('channelStatus.quality.noScore') }} · {{ t(`channelStatus.quality.${review.failure || 'reviewer'}`) }}
    </p>
    <p v-if="review.model" class="text-gray-500 dark:text-gray-400">{{ review.model }}</p>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { PelicanReview } from '@/api/channelMonitor'

defineProps<{ review: PelicanReview }>()
const { t } = useI18n()
const parts = ['bird', 'bike', 'contact', 'layout', 'color']
</script>

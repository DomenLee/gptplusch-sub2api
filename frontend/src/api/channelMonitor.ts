/**
 * User-facing Channel Monitor API endpoints
 * Read-only views for end users to inspect channel availability/status.
 */

import { apiClient } from './client'
import type { MonitorQuotaSnapshot, Provider, MonitorStatus } from './admin/channelMonitor'

export type { Provider, MonitorStatus } from './admin/channelMonitor'

export interface UserMonitorExtraModel {
  model: string
  status: MonitorStatus
  latency_ms: number | null
}

export interface MonitorTimelinePoint {
  status: MonitorStatus
  latency_ms: number | null
  ping_latency_ms: number | null
  checked_at: string
}

export const qualityTasks = ['candy', 'pelican', 'logic', 'code'] as const
export const qualityScoredTasks = ['candy', 'logic', 'code'] as const
export type QualityTask = typeof qualityTasks[number]

export interface PelicanReview {
  model?: string
  score?: number
  parts?: number[]
  issues?: string[]
  failure?: string
}

export interface DrawingProgress {
  stage: 'requesting' | 'streaming' | 'rendering' | 'checking' | 'reviewing'
  started_ms: number
  bytes: number
}

export interface ChannelQuality {
  progress?: DrawingProgress
  drawing_ms?: number
  regenerating?: boolean
  pelican_review?: PelicanReview
  group_id?: number
  score?: number
  scores?: Partial<Record<QualityTask, number>>
  failures?: Partial<Record<QualityTask, string>>
  streak?: Partial<Record<QualityTask, number>>
  has_image?: boolean
  status: 'passed' | 'incomplete' | 'rechecking' | 'drawing' | 'weak' | 'suspect' | 'pending' | 'stale' | 'timeout' | 'limited' | 'invalid' | 'configuration' | 'unavailable'
  passed: number
  checked_at?: string
}

export interface UserMonitorView {
  quality?: ChannelQuality
  id: number
  name: string
  provider: Provider
  group_name: string
  primary_model: string
  primary_status: MonitorStatus
  primary_latency_ms: number | null
  primary_ping_latency_ms: number | null
  availability_7d: number
  extra_models: UserMonitorExtraModel[]
  timeline: MonitorTimelinePoint[]
  /**
   * 主模型最近配额快照。仅当系统开启 channel_monitor_show_quota 时
   * 服务端才会下发（关闭时服务端已剥离，前端 flag 仅作纵深防御）。
   */
  latest_quota?: MonitorQuotaSnapshot | null
}

export interface UserMonitorListResponse {
  items: UserMonitorView[]
}

export interface UserMonitorModelDetail {
  model: string
  latest_status: MonitorStatus
  latest_latency_ms: number | null
  availability_7d: number
  availability_15d: number
  availability_30d: number
  avg_latency_7d_ms: number | null
}

export interface QualityDetail {
  scheduled?: DrawingProgress
  history: ChannelQuality[] | null
  recent: QualityImage[]
  image?: string
  sample_at?: number
  failed?: boolean
}

export interface QualityImage {
  regenerating?: boolean
  pelican_review?: PelicanReview
  at: number
  image?: string
  failure?: string
}

export interface UserMonitorDetail {
  quality?: QualityDetail
  id: number
  name: string
  provider: Provider
  group_name: string
  models: UserMonitorModelDetail[]
}

/**
 * List all monitor views available to the current user.
 */
export async function list(options?: { signal?: AbortSignal }): Promise<UserMonitorListResponse> {
  const { data } = await apiClient.get<UserMonitorListResponse>('/channel-monitors', {
    signal: options?.signal,
  })
  return data
}

/**
 * Get detailed status (multi-window availability + latency) for a single monitor.
 */
export async function status(id: number, sample?: number, options?: { signal?: AbortSignal }): Promise<UserMonitorDetail> {
  const { data } = await apiClient.get<UserMonitorDetail>(`/channel-monitors/${id}/status`, {
    params: sample === undefined ? undefined : { quality: 'history', sample },
    signal: options?.signal,
  })
  return data
}

export const channelMonitorUserAPI = {
  list,
  status,
}

export default channelMonitorUserAPI

/** Sync only quality state and images, without recomputing availability windows. */
export async function syncQuality(id: number, sample: number, signal?: AbortSignal): Promise<{ quality?: QualityDetail }> {
  const { data } = await apiClient.get<{ quality?: QualityDetail }>(`/channel-monitors/${id}/status`, {
    params: { quality: 'sync', sample },
    signal,
  })
  return data
}

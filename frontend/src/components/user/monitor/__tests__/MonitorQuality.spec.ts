import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import type { UserMonitorView } from '@/api/channelMonitor'
import type { QualityDetail } from '@/api/channelMonitor'
import zh from '@/i18n/locales/zh/dashboard'
import MonitorCard from '../MonitorCard.vue'
import QualityHistory from '../QualityHistory.vue'
import * as api from '@/api/channelMonitor'

vi.mock('@/utils/featureFlags', () => ({ isChannelMonitorQuotaVisible: () => false }))

const item: UserMonitorView = {
  id: 5, name: 'Pro3x', group_name: '不降智', provider: 'openai', primary_model: 'test',
  primary_status: 'operational', primary_latency_ms: 20, primary_ping_latency_ms: 10,
  availability_7d: 100, extra_models: [], timeline: [],
}

function mountCard(quality?: UserMonitorView['quality']) {
  return shallowMount(MonitorCard, {
    props: { item: { ...item, quality }, countdownSeconds: 30, window: '7d', availabilityValue: 100 },
    global: {
      plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh } })],
      stubs: { MonitorQuality: false },
    },
  })
}

afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks() })

describe('channel quality sample', () => {
  it('keeps the original card and click action when no sample is configured', async () => {
    const card = mountCard()
    expect(card.find('[role="status"]').exists()).toBe(false)
    await card.trigger('click')
    expect(card.emitted('click')).toHaveLength(1)
    card.unmount()
  })

  it('shows the score and time, then hides an old score without a reload', async () => {
    vi.useFakeTimers()
    const checked_at = new Date().toISOString()
    const card = mountCard({ status: 'passed', passed: 3, checked_at })
    expect(card.text()).toContain('3/3')
    expect(card.get('time').attributes('datetime')).toBe(checked_at)
    await vi.advanceTimersByTimeAsync(36 * 60_000)
    expect(card.text()).toContain('3/3')
    await vi.advanceTimersByTimeAsync(30 * 60_000)
    expect(card.text()).toContain('已过期')
    expect(card.text()).not.toContain('3/3')
    card.unmount()
  })

  it('distinguishes a wrong answer from a failed request', async () => {
    const checked_at = new Date().toISOString()
    const card = mountCard({ status: 'suspect', passed: 2, checked_at })
    expect(card.text()).toContain('疑似降智')
    expect(card.text()).toContain('2/3')
    await card.setProps({ item: { ...item, quality: { status: 'limited', passed: 0, checked_at } } })
    expect(card.text()).toContain('请求限流')
    expect(card.text()).not.toContain('疑似降智')
    expect(card.text()).not.toContain('0/3')
    card.unmount()
  })
})

describe('quality scores and unscored drawings', () => {
  it('shows the reviewed score, including zero, without changing the sampling status', async () => {
    const quality = { status: 'passed' as const, passed: 3, checked_at: new Date().toISOString(), scores: { candy: 100, logic: 100, code: 100 } }
    const card = mountCard({ ...quality, score: 60, pelican_review: { score: 0 } })
    expect(card.text()).toContain('鹈鹕 0/100 · 权重 40%')
    expect(card.text()).toContain('60.0/100')
    expect(card.text()).not.toContain('不参与评分')
    await card.setProps({ item: { ...item, quality: { ...quality, pelican_review: { failure: 'timeout' } } } })
    expect(card.text()).toContain('实测正常')
    expect(card.get('[role="alert"]').text()).toContain('请求超时')
    expect(card.text()).not.toContain('/100')
    card.unmount()
  })

  it('shows three scores and a separate drawing result without affecting the aggregate', async () => {
    const checked_at = new Date().toISOString()
    const scores = { candy: 100, logic: 100, code: 100 }
    const card = mountCard({ status: 'passed', passed: 3, checked_at, scores, score: 100, has_image: true })
    expect(card.text()).toContain('实测正常')
    expect(card.text()).toContain('100.0/100')
    expect(card.text()).toContain('糖果推理100')
    expect(card.text()).toContain('鹈鹕仅展示结果，不参与评分')
    await card.setProps({ item: { ...item, quality: { status: 'passed', passed: 3, checked_at, scores, score: 100, failures: { pelican: 'render' } } } })
    expect(card.text()).toContain('图片渲染失败')
    expect(card.text()).toContain('实测正常')
    expect(card.text()).not.toContain('抽检未完成')
    card.unmount()
  })
})

function mountHistory(detail: QualityDetail) {
  return mount(QualityHistory, {
    props: { id: 5, name: 'Pro3x', detail },
    global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh } })] },
  })
}
const recent = [{ at: 7200, image: 'newest' }, { at: 5400, image: 'middle' }, { at: 3600, image: 'third' }]
const history: QualityDetail['history'] = [
  { status: 'passed', passed: 3, checked_at: new Date(1800000).toISOString(), has_image: true },
]

describe('recent pelican results', () => {
  it.each([0, 1, 2, 3])('shows the available %i results immediately without an image request', (count) => {
    const fetch = vi.spyOn(api, 'status')
    const view = mountHistory({ history: [], recent: recent.slice(0, count) })
    expect(view.findAll('figure')).toHaveLength(count)
    expect(view.findAll('img').map(x => x.attributes('src'))).toEqual(recent.slice(0, count).map(x => `data:image/png;base64,${x.image}`))
    expect(view.text()).toContain('最近 3 次鹈鹕结果')
    expect(view.text()).not.toContain('历史高分')
    expect(fetch).not.toHaveBeenCalled()
    view.unmount()
  })

  it('shows the latest three attempts in descending order, including a failed attempt', () => {
    const view = mountHistory({
      recent: [{ at: 1800, image: 'older' }, { at: 3600, image: 'third' }, { at: 7200, image: 'newest' }, { at: 5400, failure: 'render' }],
      history: [{ ...history![0], scores: { candy: 100, logic: 100, code: 100, pelican: 12 } }],
    })
    expect(view.findAll('figure')).toHaveLength(3)
    expect(view.findAll('img').map(x => x.attributes('src'))).toEqual(['data:image/png;base64,newest', 'data:image/png;base64,third'])
    expect(view.findAll('figure')[1].get('[role="alert"]').text()).toContain('图片渲染失败')
    expect(view.get('tbody').text()).toContain('已生成 · 不评分')
    expect(view.get('tbody').text()).not.toContain('12')
    view.unmount()
  })

  it('pairs scores and contact issues with the right image, even for older samples', async () => {
    const review = { score: 50, model: 'gpt-6.3-astra', parts: [8, 8, 2, 14, 18], issues: ['saddle', 'pedals'] }
    const rows = [{ ...history![0], score: 80, pelican_review: review }]
    vi.spyOn(api, 'status').mockResolvedValue({ ...item, models: [], quality: { history: rows, sample_at: 1800, image: 'older' } })
    const view = mountHistory({ recent: [{ ...recent[0], pelican_review: { score: 85 } }], history: rows })
    expect(view.get('figure').text()).toContain('85/100')
    expect(view.get('tbody').text()).toContain('80.0')
    await view.get('button').trigger('click')
    await flushPromises()
    const prior = view.findAll('figure')[1]
    expect(prior.text()).toContain('50/100')
    expect(prior.text()).toContain('gpt-6.3-astra')
    expect(prior.text()).toContain('脚未踩在踏板上')
    expect(prior.get('details').text()).toContain('骑行姿态2/20')
    view.unmount()
  })

  it('keeps the recent three visible while loading an older historical image', async () => {
    const fetch = vi.spyOn(api, 'status').mockResolvedValue({ ...item, models: [], quality: { history, recent, sample_at: 1800, image: 'older' } })
    const view = mountHistory({ recent, history })
    await view.get('button').trigger('click')
    await flushPromises()
    expect(fetch).toHaveBeenCalledWith(5, 1800, { signal: expect.any(AbortSignal) })
    expect(view.findAll('img').map(x => x.attributes('src'))).toEqual(['data:image/png;base64,newest', 'data:image/png;base64,middle', 'data:image/png;base64,third', 'data:image/png;base64,older'])
    view.unmount()
  })

  it('identifies the failing historical sample and allows retry', async () => {
    const fetch = vi.spyOn(api, 'status').mockRejectedValueOnce(new Error('expired'))
      .mockResolvedValueOnce({ ...item, models: [], quality: { history, recent, sample_at: 1800, image: 'retried' } })
    const view = mountHistory({ recent, history })
    await view.get('button').trigger('click')
    await flushPromises()
    expect(view.get('[role="alert"]').text()).toContain('Pro3x')
    expect(view.get('[role="alert"]').text()).toContain(view.get('button').text())
    expect(view.get('[role="alert"]').text()).toContain('点击该时间重试')
    await view.get('button').trigger('click')
    await flushPromises()
    expect(fetch).toHaveBeenCalledTimes(2)
    expect(view.find('[role="alert"]').exists()).toBe(false)
    expect(view.findAll('img').at(-1)?.attributes('src')).toBe('data:image/png;base64,retried')
    view.unmount()
  })

  it('aborts a historical request when closing the detail', async () => {
    const fetch = vi.spyOn(api, 'status').mockImplementation(() => new Promise(() => {}))
    const view = mountHistory({ recent, history })
    await view.get('button').trigger('click')
    const signal = fetch.mock.calls[0][2]?.signal
    expect(signal?.aborted).toBe(false)
    view.unmount()
    expect(signal?.aborted).toBe(true)
  })

  it('clears selected images when switching monitors', async () => {
    vi.spyOn(api, 'status').mockResolvedValue({ ...item, models: [], quality: { history, recent, sample_at: 1800, image: 'older' } })
    const view = mountHistory({ recent, history })
    await view.get('button').trigger('click')
    await flushPromises()
    await view.setProps({ id: 6, detail: { recent: [], history: [] } })
    expect(view.find('img').exists()).toBe(false)
    view.unmount()
  })
})

const auth = vi.hoisted(() => ({ isAdmin: false }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
vi.mock('@/api/admin/channelMonitor', () => ({ regeneratePelican: vi.fn() }))
import { regeneratePelican } from '@/api/admin/channelMonitor'

describe('admin history regeneration', () => {
  afterEach(() => { auth.isAdmin = false })

  it('hides regeneration from ordinary users', () => {
    const view = mountHistory({ recent, history })
    expect(view.text()).not.toContain('重新生成')
    expect(view.text()).not.toContain('SVG 原文与生成记录')
    view.unmount()
  })

  it('regenerates the selected failed round and refreshes the image and score', async () => {
    auth.isAdmin = true
    vi.mocked(regeneratePelican).mockResolvedValue({ at: 1800, image: 'regenerated' })
    vi.spyOn(api, 'status').mockResolvedValue({ ...item, models: [], quality: { recent, history, sample_at: 1800, image: 'regenerated' } })
    const view = mountHistory({ recent: [], history: [{ ...history![0], has_image: false, failures: { pelican: 'render' } }] })
    expect(view.text()).toContain('SVG 原文与生成记录')
    await view.get('tbody .regenerate').trigger('click')
    await flushPromises()
    expect(regeneratePelican).toHaveBeenCalledWith(5, 1800, expect.any(AbortSignal))
    expect(view.get('[role="status"]').text()).toContain('Pro3x')
    expect(view.get('[role="status"]').text()).toContain('图片已更新')
    expect(view.findAll('img').at(-1)?.attributes('src')).toContain('regenerated')
    view.unmount()
  })

  it('keeps old images and displays a contextual error on failure', async () => {
    auth.isAdmin = true
    vi.mocked(regeneratePelican).mockRejectedValue(new Error('failed'))
    const view = mountHistory({ recent, history })
    await view.get('figure button').trigger('click')
    await flushPromises()
    expect(view.get('[role="alert"]').text()).toContain('Pro3x')
    expect(view.get('[role="alert"]').text()).toContain('两分钟后重试')
    expect(view.get('img').attributes('src')).toContain('newest')
    view.unmount()
  })

  it('prevents duplicate requests and cancels on closing', async () => {
    auth.isAdmin = true
    vi.mocked(regeneratePelican).mockClear().mockImplementation(() => new Promise(() => {}))
    const view = mountHistory({ recent, history })
    await view.get('figure button').trigger('click')
    await view.get('figure button').trigger('click')
    expect(regeneratePelican).toHaveBeenCalledTimes(1)
    const signal = vi.mocked(regeneratePelican).mock.calls[0][2]
    expect(signal?.aborted).toBe(false)
    view.unmount()
    expect(signal?.aborted).toBe(true)
  })
})

describe('shared generation state', () => {
  it('shows shared progress to ordinary viewers and refreshes the new image', async () => {
    vi.useFakeTimers()
    const rows = [{ ...history![0], checked_at: new Date(7200000).toISOString(), regenerating: true }]
    const fetch = vi.spyOn(api, 'syncQuality')
      .mockResolvedValueOnce({ quality: { history: rows, recent: [{ at: 7200, regenerating: true }] } })
      .mockResolvedValueOnce({ quality: { history: [{ ...rows[0], regenerating: false }], recent: [{ at: 7200, image: 'shared-new' }] } })
    const view = mountHistory({ recent, history })
    await vi.advanceTimersByTimeAsync(3000)
    await flushPromises()
    expect(view.text()).toContain('生成中')
    expect(view.get('figure').find('img').exists()).toBe(false)
    expect(view.find('figure button').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(3000)
    await flushPromises()
    expect(view.text()).not.toContain('生成中')
    expect(view.get('img').attributes('src')).toContain('shared-new')
    view.unmount()
    await vi.advanceTimersByTimeAsync(6000)
    expect(fetch).toHaveBeenCalledTimes(2)
  })

  it('shows shared progress on the channel card', () => {
    const view = mountCard({ status: 'passed', passed: 3, score: 100, regenerating: true, checked_at: new Date().toISOString() })
    expect(view.text()).toContain('生成中')
    expect(view.text()).not.toContain('100.0/100')
    view.unmount()
  })

  it('disables the same round for another administrator', () => {
    auth.isAdmin = true
    const view = mountHistory({ history: [{ ...history![0], regenerating: true }], recent: [{ at: 1800, regenerating: true }] })
    expect(view.get('figure button').attributes('disabled')).toBeDefined()
    expect(view.get('figure button').text()).toContain('生成中')
    view.unmount()
    auth.isAdmin = false
  })

  it('reports sync failures and aborts an in-flight poll on unmount', async () => {
    vi.useFakeTimers()
    const fetch = vi.spyOn(api, 'syncQuality').mockRejectedValueOnce(new Error('network'))
      .mockImplementationOnce(() => new Promise(() => {}))
    const view = mountHistory({ recent, history })
    await vi.advanceTimersByTimeAsync(3000)
    await flushPromises()
    expect(view.get('[role="alert"]').text()).toContain('Pro3x：生成状态同步失败')
    await vi.advanceTimersByTimeAsync(3000)
    const signal = fetch.mock.calls[1][2]
    view.unmount()
    expect(signal?.aborted).toBe(true)
  })
})

describe('drawing progress and history', () => {
  it.each([false, true])('limits received bytes to administrators (admin=%s)', admin => {
    auth.isAdmin = admin
    const progress = { stage: 'streaming' as const, started_ms: Date.now() - 32000, bytes: 4096 }
    const view = mountHistory({
      history: [{ ...history![0], regenerating: true, progress }],
      recent: [{ at: 1800, regenerating: true }]
    })
    expect(view.get('figure').text()).toContain('正在生成 SVG')
    expect(view.get('figure').text().includes('4.0 KB')).toBe(admin)
    auth.isAdmin = false
    expect(view.get('figure').text()).toContain('32s')
    expect(view.get('figure').text()).not.toContain('%')
    view.unmount()
  })

  it('separates drawing failure from a passing three-test score', () => {
    const view = mountHistory({
      history: [{ ...history![0], has_image: false, score: 100, drawing_ms: 30200, failures: { pelican: 'truncated' } }],
      recent: [{ at: 1800, failure: 'truncated' }]
    })
    const row = view.get('tbody').text()
    for (const label of ['推理正常', '绘图失败', '绘图内容不完整', '仅三项', '30.2s']) expect(row).toContain(label)
    expect(view.get('details').attributes('open')).toBeUndefined()
    view.unmount()
  })

  it('opens a large preview of the clicked image', async () => {
    const view = mountHistory({ recent, history })
    const dialog = view.get('dialog').element as HTMLDialogElement
    dialog.showModal = vi.fn()
    await view.get('figure a').trigger('click')
    expect(dialog.showModal).toHaveBeenCalledOnce()
    expect(view.get('dialog img').attributes('src')).toContain('newest')
    view.unmount()
  })

  it('shows the normalized API error in a red banner with the channel name', async () => {
    auth.isAdmin = true
    try {
      vi.mocked(regeneratePelican).mockRejectedValueOnce({ message: '请求超时' })
      const view = mountHistory({ recent, history })
      await view.get('figure button').trigger('click')
      await flushPromises()
      const banner = view.get('[role="alert"]')
      expect(banner.classes()).toContain('bg-red-50')
      expect(banner.text()).toContain('Pro3x')
      expect(banner.text()).toContain('请求超时')
      view.unmount()
    } finally {
      auth.isAdmin = false
    }
  })
})


describe('quality overview', () => {
  it('excludes running and partial scores from full results and includes zero', () => {
    const view = mountHistory({ recent: [], history: [
      { ...history![0], score: 0, pelican_review: { score: 0 } },
      { ...history![0], checked_at: new Date(3600000).toISOString(), score: 100 },
      { ...history![0], checked_at: new Date(7200000).toISOString(), regenerating: true, score: 99, pelican_review: { score: 99 } }
    ] })
    expect(view.text()).toContain('50.0%')
    expect(view.findAll('svg circle')).toHaveLength(1)
    expect(view.get('svg title').text()).toContain('· 0')
    view.unmount()
  })

  it('opens a recent row in the gallery without adding a fourth card', async () => {
    const view = mountHistory({ recent, history: [{ ...history![0], checked_at: new Date(7200000).toISOString() }] })
    const dialog = view.get('dialog').element as HTMLDialogElement
    dialog.showModal = vi.fn()
    await view.get('tbody button').trigger('click')
    expect(dialog.showModal).toHaveBeenCalledOnce()
    expect(view.findAll('figure')).toHaveLength(3)
    await view.get('dialog').trigger('keydown.right')
    expect(view.get('dialog img').attributes('src')).toContain('middle')
    view.unmount()
  })
})

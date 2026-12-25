import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import type { UserMonitorView } from '@/api/channelMonitor'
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

describe('four-task quality checks', () => {
  it('shows drawing degradation even with perfect candy and hides partial aggregate scores', async () => {
    const checked_at = new Date().toISOString()
    const scores = { candy: 100, logic: 100, code: 100 }
    const card = mountCard({ status: 'drawing', passed: 3, checked_at, scores: { ...scores, pelican: 35 }, score: 74 })
    expect(card.text()).toContain('绘图能力异常')
    expect(card.text()).toContain('74.0/100')
    expect(card.text()).toContain('糖果推理100')
    await card.setProps({ item: { ...item, quality: { status: 'incomplete', passed: 3, checked_at, scores, failures: { pelican: 'reviewer' } } } })
    expect(card.text()).toContain('未评分，请查看图片')
    expect(card.text()).not.toContain('/100')
    card.unmount()
  })

  it('loads the requested PNG and reports a failed comparison in the dialog', async () => {
    const fetch = vi.spyOn(api, 'status').mockResolvedValue({ ...item, models: [], quality: { history: [], sample_at: 1800, image: 'older', failed: true } })
    const view = mount(QualityHistory, {
      props: { id: 5, name: 'Pro3x', detail: { sample_at: 3600, image: 'new', reference: 'ref', reference_at: 1800, history: [
        { status: 'passed', passed: 3, checked_at: new Date(1800000).toISOString(), has_image: true },
      ] } },
      global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh } })] },
    })
    expect(view.findAll('img').map(x => x.attributes('src'))).toEqual(['data:image/png;base64,new', 'data:image/png;base64,ref'])
    await view.get('button').trigger('click')
    await flushPromises()
    expect(fetch).toHaveBeenCalledWith(5, 1800)
    expect(view.get('img').attributes('src')).toBe('data:image/png;base64,older')
    expect(view.get('[role="alert"]').text()).toContain('Pro3x')
    view.unmount()
  })
})

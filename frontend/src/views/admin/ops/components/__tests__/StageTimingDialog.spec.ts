import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import StageTimingDialog from '../StageTimingDialog.vue'
import { getStageTiming, type StageQuery } from '@/api/admin/ops'

vi.mock('@/api/admin/ops', () => ({ getStageTiming: vi.fn() }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

function open(query: StageQuery) {
  return mount(StageTimingDialog, {
    props: { query }, global: { stubs: { BaseDialog: { template: '<div><slot /></div>' } } }
  })
}

describe('StageTimingDialog', () => {
  it('keeps measured zero distinct from missing and aborts on close', async () => {
    vi.mocked(getStageTiming).mockResolvedValueOnce({ sample: {
      ms: { write: 0, wait: 50, to_text: 123 }, bytes: 10, forwards: 1, sends: 1, connections: 1, reused: true
    } })
    const query = { view: 'detail' as const, request_id: 'test', api_key_id: 7 }
    const wrapper = open(query)
    await flushPromises()
    expect(getStageTiming).toHaveBeenCalledWith(query, expect.any(AbortSignal))
    expect(wrapper.text()).toContain('admin.ops.stages.reused')
    const cells = wrapper.findAll('tbody tr').map(row => row.text())
    expect(cells).toContain('admin.ops.stages.write0')
    expect(cells).toContain('admin.ops.stages.flush—')
    wrapper.unmount()
    expect(vi.mocked(getStageTiming).mock.calls[0][1].aborted).toBe(true)
  })

  it('sends group and time filters, renders percentiles and shows a retry on failure', async () => {
    vi.mocked(getStageTiming).mockResolvedValueOnce([{ stage: 'wait', count: 12, p50: 11, p90: 123, p99: 234 }])
    const wrapper = open({ view: 'summary', group_id: 5, start_time: '2026-12-24T00:00:00Z' })
    await flushPromises()
    expect(wrapper.text()).toContain('234')
    vi.mocked(getStageTiming).mockRejectedValueOnce(new Error('offline'))
    await wrapper.get('select').setValue('7d')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(getStageTiming).toHaveBeenLastCalledWith(expect.objectContaining({ group_id: 5, time_range: '7d', start_time: undefined }), expect.anything())
    expect(wrapper.get('[role="alert"]').text()).toContain('admin.ops.stages.failed')
    wrapper.unmount()
  })
})

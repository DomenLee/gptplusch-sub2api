import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import DrawingSource from '../DrawingSource.vue'
import zh from '@/i18n/locales/zh/dashboard'
import { drawingAttempts } from '@/api/admin/channelMonitor'
import { saveAs } from 'file-saver'

vi.mock('@/api/admin/channelMonitor', () => ({ drawingAttempts: vi.fn() }))
vi.mock('file-saver', () => ({ saveAs: vi.fn() }))

const raw = '<svg onload="bad()"><script>bad()</script></svg>'
const attempt = { created_at: '2026-12-31T00:00:00Z', raw, failure: 'svgInvalid', detail: 'unsupported attribute onload', drawing_ms: 1234 }
const props = { id: 5, at: 1798675200, name: 'Test channel' }
function create() {
  return mount(DrawingSource, {
    props,
    global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh } })] },
  })
}
async function open(view: ReturnType<typeof create>) {
  view.element.open = true
  await view.trigger('toggle')
  await flushPromises()
}
afterEach(() => vi.resetAllMocks())

describe('drawing source', () => {
  it('loads on demand and renders rejected SVG as escaped text only', async () => {
    vi.mocked(drawingAttempts).mockResolvedValue([attempt])
    const view = create()
    expect(drawingAttempts).not.toHaveBeenCalled()
    await open(view)
    expect(drawingAttempts).toHaveBeenCalledWith(props.id, props.at, expect.any(AbortSignal))
    expect(view.get('pre').text()).toBe(raw)
    expect(view.find('svg').exists()).toBe(false)
    expect(view.find('script').exists()).toBe(false)
    expect(view.text()).toContain('unsupported attribute onload')
    const download = view.findAll('button').find(button => button.text().includes('下载原文'))!
    await download.trigger('click')
    expect(saveAs).toHaveBeenCalledWith(expect.any(Blob), expect.stringMatching(/\.svg\.txt$/))
    view.unmount()
  })

  it('names the failed round and offers a local retry', async () => {
    vi.mocked(drawingAttempts).mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce([])
    const view = create()
    await open(view)
    expect(view.get('[role="alert"]').text()).toContain(props.name)
    expect(view.get('[role="alert"]').text()).toContain('重试')
    await view.get('button').trigger('click')
    await flushPromises()
    expect(view.find('[role="alert"]').exists()).toBe(false)
    expect(view.text()).toContain('暂无留存记录')
    view.unmount()
  })

  it('refreshes retained attempts after generation and cancels on unmount', async () => {
    vi.mocked(drawingAttempts).mockResolvedValue([attempt])
    const view = create()
    await view.setProps({ generating: true })
    await open(view)
    expect(drawingAttempts).not.toHaveBeenCalled()
    await view.setProps({ generating: false })
    await flushPromises()
    expect(drawingAttempts).toHaveBeenCalledOnce()
    const signal = vi.mocked(drawingAttempts).mock.calls[0][2]!
    view.unmount()
    expect(signal.aborted).toBe(true)
  })
})

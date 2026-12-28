import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AccountTestModal from '../AccountTestModal.vue'

const { getAvailableModels, getAccountQuality, runAccountQuality, copyToClipboard } = vi.hoisted(() => ({
  getAvailableModels: vi.fn(),
  getAccountQuality: vi.fn(),
  runAccountQuality: vi.fn(),
  copyToClipboard: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      getAvailableModels, getAccountQuality, runAccountQuality
    }
  }
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard
  })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  const messages: Record<string, string> = {
    'admin.accounts.imagePromptDefault': 'Generate a cute orange cat astronaut sticker on a clean pastel background.'
  }
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => {
        if (key === 'admin.accounts.imageReceived' && params?.count) {
          return `received-${params.count}`
        }
        if (key === 'admin.accounts.imagePreviewAlt' && params?.index) {
          return `test-image-${params.index}`
        }
        return messages[key] || key
      }
    })
  }
})

function createStreamResponse(lines: string[]) {
  const encoder = new TextEncoder()
  const chunks = lines.map((line) => encoder.encode(line))
  let index = 0

  return {
    ok: true,
    body: {
      getReader: () => ({
        read: vi.fn().mockImplementation(async () => {
          if (index < chunks.length) {
            return { done: false, value: chunks[index++] }
          }
          return { done: true, value: undefined }
        })
      })
    }
  } as Response
}

function mountModal(account: Record<string, unknown> = {
  id: 42,
  name: 'Gemini Image Test',
  platform: 'gemini',
  type: 'apikey',
  status: 'active'
}) {
  return mount(AccountTestModal, {
    props: {
      show: false,
      account
    } as any,
    global: {
      stubs: {
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        Select: { template: '<div class="select-stub"></div>' },
        TextArea: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: '<textarea class="textarea-stub" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />'
        },
        Icon: true
      }
    }
  })
}

describe('AccountTestModal', () => {
  beforeEach(() => {
    getAvailableModels.mockResolvedValue([
      { id: 'gemini-2.0-flash', display_name: 'Gemini 2.0 Flash' },
      { id: 'gemini-2.5-flash-image', display_name: 'Gemini 2.5 Flash Image' },
      { id: 'gemini-3.1-flash-image', display_name: 'Gemini 3.1 Flash Image' }
    ])
    getAccountQuality.mockReset()
    runAccountQuality.mockReset()
    copyToClipboard.mockReset()
    Object.defineProperty(globalThis, 'localStorage', {
      value: {
        getItem: vi.fn((key: string) => (key === 'auth_token' ? 'test-token' : null)),
        setItem: vi.fn(),
        removeItem: vi.fn(),
        clear: vi.fn()
      },
      configurable: true
    })
    global.fetch = vi.fn().mockResolvedValue(
      createStreamResponse([
        'data: {"type":"test_start","model":"gemini-2.5-flash-image"}\n',
        'data: {"type":"image","image_url":"data:image/png;base64,QUJD","mime_type":"image/png"}\n',
        'data: {"type":"test_complete","success":true}\n'
      ])
    ) as any
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  const openAI = { id: 9, name: 'Test', platform: 'openai', type: 'apikey', status: 'active' }
  const quality = { quality: { checked_at: '2026-12-26T00:00:00Z', status: 'passed', score: 100 }, recent: [{ at: 1, image: 'QUJD' }] }

  it('打开只读取历史，点击才测试，过期的历史响应不覆盖新结果', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'text-model' }])
    let resolveHistory!: (value: unknown) => void
    getAccountQuality.mockReturnValue(new Promise(resolve => { resolveHistory = resolve }))
    runAccountQuality.mockResolvedValue(quality)
    const wrapper = mountModal(openAI)
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(getAccountQuality).toHaveBeenCalledWith(9, 'text-model', expect.any(AbortSignal))
    expect(runAccountQuality).not.toHaveBeenCalled()
    await wrapper.findAll('button').find(b => b.text() === 'admin.accounts.qualityTest')!.trigger('click')
    await flushPromises()
    expect(runAccountQuality).toHaveBeenCalledTimes(1)
    resolveHistory({ quality: {}, recent: [] })
    await flushPromises()
    expect(wrapper.find('img').attributes('src')).toBe('data:image/png;base64,QUJD')
  })

  it('重新打开读取已有结果，切换账号清空图片并展示读取失败提示', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'text-model' }])
    getAccountQuality.mockResolvedValueOnce(quality).mockRejectedValueOnce(new Error('offline'))
    const wrapper = mountModal(openAI)
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('img').exists()).toBe(true)
    await wrapper.setProps({ account: { ...openAI, id: 10 } } as any)
    await flushPromises()
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.get('[role="alert"]').text()).toContain('qualityLoadFailed')
    expect(runAccountQuality).not.toHaveBeenCalled()
  })

  it('展示本次评分失败及历史图片的评分模型，读取时不触发评审', async () => {
    getAvailableModels.mockResolvedValue([{ id: 'text-model' }])
    getAccountQuality.mockResolvedValueOnce({
      quality: { ...quality.quality, score: undefined, pelican_review: { failure: 'limited' } },
      recent: [
        { at: 2, image: 'QUJD', pelican_review: { failure: 'limited' } },
        { at: 1, image: 'QUJD', pelican_review: { score: 50, model: 'gpt-6.3-astra' } }
      ]
    })
    const wrapper = mountModal(openAI)
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.text()).toContain('admin.accounts.qualityPartial')
    expect(wrapper.text()).toContain('channelStatus.quality.limited')
    expect(wrapper.text()).toContain('gpt-6.3-astra')
    expect(runAccountQuality).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('影子账号和图片模型不加载质量测试', async () => {
    getAvailableModels.mockResolvedValueOnce([{ id: 'text-model' }]).mockResolvedValueOnce([{ id: 'gpt-image-1' }])
    const wrapper = mountModal({ ...openAI, parent_account_id: 1 })
    await wrapper.setProps({ show: true })
    await flushPromises()
    await wrapper.setProps({ account: { ...openAI, id: 10 } } as any)
    await flushPromises()
    expect(getAccountQuality).not.toHaveBeenCalled()
    expect(wrapper.text()).not.toContain('admin.accounts.qualityTest')
  })

  it('gemini 图片模型测试会携带提示词并渲染图片预览', async () => {
    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()

    const promptInput = wrapper.find('textarea.textarea-stub')
    expect(promptInput.exists()).toBe(true)
    await promptInput.setValue('draw a tiny orange cat astronaut')

    const buttons = wrapper.findAll('button')
    const startButton = buttons.find((button) => button.text().includes('admin.accounts.startTest'))
    expect(startButton).toBeTruthy()

    await startButton!.trigger('click')
    await flushPromises()
    await flushPromises()

    expect(global.fetch).toHaveBeenCalledTimes(1)
    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body)).toEqual({
      model_id: 'gemini-3.1-flash-image',
      prompt: 'draw a tiny orange cat astronaut'
    })

    const preview = wrapper.find('img[alt="test-image-1"]')
    expect(preview.exists()).toBe(true)
    expect(preview.attributes('src')).toBe('data:image/png;base64,QUJD')
  })

  it('grok 账号测试默认选择 Grok 模型', async () => {
    getAvailableModels.mockResolvedValue([
      { id: 'grok-4.3', display_name: 'Grok 4.3' },
      { id: 'grok-build-0.1', display_name: 'Grok Build 0.1' }
    ])
    global.fetch = vi.fn().mockResolvedValue(
      createStreamResponse([
        'data: {"type":"test_start","model":"grok-4.3"}\n',
        'data: {"type":"content","text":"ok"}\n',
        'data: {"type":"test_complete","success":true}\n'
      ])
    ) as any

    const wrapper = mountModal({
      id: 13,
      name: 'Grok Account',
      platform: 'grok',
      type: 'oauth',
      status: 'active'
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    const buttons = wrapper.findAll('button')
    const startButton = buttons.find((button) => button.text().includes('admin.accounts.startTest'))
    expect(startButton).toBeTruthy()

    await startButton!.trigger('click')
    await flushPromises()

    expect(global.fetch).toHaveBeenCalledTimes(1)
    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body)).toEqual({
      model_id: 'grok-4.3',
      prompt: '',
      mode: 'text'
    })
  })

  it('OpenAI Compact 探测会携带 compact 测试模式', async () => {
    getAvailableModels.mockResolvedValue([
      { id: 'gpt-5.4', display_name: 'GPT-5.4' }
    ])
    global.fetch = vi.fn().mockResolvedValue(
      createStreamResponse([
        'data: {"type":"test_complete","success":true}\n'
      ])
    ) as any

    const wrapper = mountModal({
      id: 42,
      name: 'OpenAI OAuth',
      platform: 'openai',
      type: 'oauth',
      status: 'active'
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    ;(wrapper.vm as any).selectedModelId = 'gpt-5.4'
    ;(wrapper.vm as any).testMode = 'compact'
    await (wrapper.vm as any).startTest()
    await flushPromises()

    expect(global.fetch).toHaveBeenCalledTimes(1)
    const [, request] = (global.fetch as any).mock.calls[0]
    expect(JSON.parse(request.body)).toMatchObject({
      model_id: 'gpt-5.4',
      prompt: '',
      mode: 'compact'
    })
  })
})

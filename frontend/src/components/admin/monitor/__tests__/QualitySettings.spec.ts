import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import type { ChannelQualitySettings } from '@/api/admin/settings'
import type { AdminGroup } from '@/types'
import zh from '@/i18n/locales/zh/dashboard'
import QualitySettings from '../QualitySettings.vue'

const { list } = vi.hoisted(() => ({ list: vi.fn() }))
vi.mock('@/api/admin/channelMonitor', () => ({ list }))

const groups = [{ id: 9, name: 'Pro3X - 不降智' }, { id: 17, name: '普通组' }] as AdminGroup[]
function panel(ids: number[] | null = null, options = groups) {
  const wrapper = mount(QualitySettings, {
    props: {
      groups: options,
      modelValue: { group_ids: ids, judge_monitor_id: 0 },
      'onUpdate:modelValue': (value: ChannelQualitySettings) => { void wrapper.setProps({ modelValue: value }) },
    },
    global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh } })] },
  })
  return wrapper
}

describe('quality group selection', () => {
  it('matches the full default group name but not a similarly named backup', async () => {
    list.mockResolvedValue({ items: [], total: 0 })
    const view = panel(null, [
      { ...groups[0], name: '不降智 Ultrafast Pro 3x' },
      { ...groups[1], name: '不降智 Ultrafast Pro 3x 备用' },
    ])
    await flushPromises()
    expect(view.findAll('input').map(x => x.element.checked)).toEqual([true, false])
    view.unmount()
  })

  it('defaults to Pro3x, supports multiple selections, keeps empty after reload and restores defaults', async () => {
    list.mockResolvedValueOnce({ items: [{ id: 2, quality_group_id: 9, primary_model: 'test' }], total: 2 })
      .mockResolvedValueOnce({ items: [{ id: 3, quality_group_id: 17, primary_model: 'judge' }], total: 2 })
      .mockResolvedValue({ items: [], total: 0 })
    const view = panel()
    await flushPromises()
    const boxes = view.findAll('input')
    expect(boxes.map(x => x.element.checked)).toEqual([true, false])
    await boxes[1].setValue(true)
    expect(view.props('modelValue').group_ids).toEqual([9, 17])
    expect(view.find('[role="alert"]').exists()).toBe(false)
    expect(view.get('select').element.value).toBe('0')
    expect(view.get('select').element.disabled).toBe(true)
    expect(view.text()).toContain('仅保留图片，不自动评分')
    await view.findAll('button')[1].trigger('click')
    expect(view.props('modelValue')).toEqual({ group_ids: [], judge_monitor_id: 0 })
    view.unmount()
    const saved = panel([])
    await flushPromises()
    expect(saved.findAll('input').every(x => !x.element.checked)).toBe(true)
    await saved.findAll('button')[0].trigger('click')
    expect(saved.props('modelValue').group_ids).toBeNull()
    expect(saved.get('[role="alert"]').text()).toContain('Pro3X - 不降智 #9')
    await saved.findAll('input')[0].setValue(false)
    expect(saved.props('modelValue').group_ids).toEqual([])
    saved.unmount()
  })

  it('preserves the legacy evaluator ID when changing groups so existing images remain accessible', async () => {
    list.mockResolvedValue({ items: [], total: 0 })
    const view = panel([])
    await view.setProps({ modelValue: { group_ids: [], judge_monitor_id: 7 } })
    await view.get('input').setValue(true)
    expect(view.props('modelValue')).toEqual({ group_ids: [9], judge_monitor_id: 7 })
    expect(view.get('select').element.value).toBe('0')
    view.unmount()
  })

  it('only offers verified self-use monitors, fixes the model and preserves the legacy ID', async () => {
    list.mockResolvedValue({ items: [
      { id: 2, quality_group_id: 9, group_name: '专属自用', primary_model: 'gpt-6.3-astra' },
      { id: 3, quality_group_id: 17, name: '评审', primary_model: 'other', pelican_judge_model: 'gpt-6.3-astra' },
    ], total: 2 })
    const view = panel([9], [groups[0], { ...groups[1], name: '专属自用' }])
    await view.setProps({ modelValue: { group_ids: [9], judge_monitor_id: 7 } })
    await flushPromises()
    const select = view.get('select')
    expect(select.findAll('option').map(o => o.element.value)).toEqual(['0', '3'])
    expect(select.text()).toContain('专属自用 #17 · 评审 #3 · gpt-6.3-astra')
    await select.setValue('3')
    expect(view.props('modelValue')).toEqual({ group_ids: [9], judge_monitor_id: 7, pelican_judge_id: 3 })
    expect(view.get('[role="alert"]').text()).toContain('Pro3X - 不降智 #9')
    await view.findAll('input')[1].setValue(true)
    expect(view.get('[role="alert"]').text()).toContain('专属自用 #17')
    await select.setValue('0')
    expect(view.props('modelValue').pelican_judge_id).toBe(0)
    expect(view.find('[role="alert"]').exists()).toBe(false)
    view.unmount()
  })

  it('identifies a missing evaluator without silently switching to a different binding', async () => {
    list.mockResolvedValue({ items: [], total: 0 })
    const view = panel([])
    await view.setProps({ modelValue: { group_ids: [], judge_monitor_id: 0, pelican_judge_id: 53 } })
    await flushPromises()
    expect(view.get('[role="alert"]').text()).toContain('#53')
    await view.get('select').setValue('0')
    expect(view.props('modelValue').pelican_judge_id).toBe(0)
    view.unmount()
  })

  it('does not enable an unrelated group or infer a binding from the card name', async () => {
    list.mockResolvedValue({ items: [{ id: 1, group_name: '普通组' }], total: 1 })
    const view = panel(null, [groups[1]])
    await flushPromises()
    expect(view.get('[role="alert"]').text()).toContain('未找到')
    await view.get('input').setValue(true)
    expect(view.get('[role="alert"]').text()).toContain('普通组 #17')
    view.unmount()
  })
})

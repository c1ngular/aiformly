// useFieldVisibility 单元测试：条件可见性判定与隐藏回调。
// 纯计算逻辑，不依赖 api 层。
import { describe, it, expect, vi } from 'vitest'
import { reactive, ref } from 'vue'
import { isFieldVisible, useFieldVisibility } from './useFieldVisibility'

const cond = (sourceId, values) => ({ visibility: { source_field_id: sourceId, values } })

describe('isFieldVisible', () => {
  it('无条件字段恒显示', () => {
    expect(isFieldVisible({}, 'x')).toBe(true)
    expect(isFieldVisible({ visibility: null }, undefined)).toBe(true)
    expect(isFieldVisible(undefined, undefined)).toBe(true)
  })

  it('源字段未填 → 条件未命中', () => {
    expect(isFieldVisible(cond(1, ['a']), undefined)).toBe(false)
    expect(isFieldVisible(cond(1, ['a']), '')).toBe(false)
    expect(isFieldVisible(cond(1, ['a']), '   ')).toBe(false)
  })

  it('单选值命中/未命中', () => {
    const f = cond(1, ['rd', 'ds'])
    expect(isFieldVisible(f, 'rd')).toBe(true)
    expect(isFieldVisible(f, 'ds')).toBe(true)
    expect(isFieldVisible(f, 'pd')).toBe(false)
  })

  it('多选值任一 token 命中即显示（与后端 Matches 同口径）', () => {
    const f = cond(1, ['rd'])
    expect(isFieldVisible(f, 'rd,ds')).toBe(true)
    expect(isFieldVisible(f, 'ds,pd')).toBe(false)
  })

  it('空取值条件恒隐藏（防御分支）', () => {
    expect(isFieldVisible(cond(1, []), 'rd')).toBe(false)
  })
})

describe('useFieldVisibility', () => {
  it('isVisible 按当前表单值派生；值变化后重新计算', async () => {
    const fields = ref([{ id: 1, visibility: null }, cond2(2, 1, ['a']), cond2(3, 1, ['b'])])
    const formModel = reactive({ 1: 'a' })
    const { isVisible } = useFieldVisibility(fields, (id) => formModel[id])
    expect(isVisible(fields.value[0])).toBe(true)
    expect(isVisible(fields.value[1])).toBe(true)
    expect(isVisible(fields.value[2])).toBe(false)
    formModel[1] = 'b'
    await Promise.resolve()
    expect(isVisible(fields.value[1])).toBe(false)
    expect(isVisible(fields.value[2])).toBe(true)
  })

  it('字段由可见转隐藏时触发 onHidden，反向不触发', async () => {
    const fields = ref([{ id: 1, visibility: null }, cond2(2, 1, ['a'])])
    const formModel = reactive({ 1: 'a' })
    const onHidden = vi.fn()
    useFieldVisibility(fields, (id) => formModel[id], onHidden)
    formModel[1] = 'b'
    await Promise.resolve()
    expect(onHidden).toHaveBeenCalledTimes(1)
    expect(onHidden).toHaveBeenCalledWith(2)
    formModel[1] = 'a'
    await Promise.resolve()
    expect(onHidden).toHaveBeenCalledTimes(1)
  })

  it('无 onHidden 时不绑定副作用', () => {
    const fields = ref([{ id: 1, visibility: null }])
    const { visibleIds } = useFieldVisibility(fields, () => undefined)
    expect(visibleIds.value.has(1)).toBe(true)
  })
})

function cond2(id, sourceId, values) {
  return { id, visibility: { source_field_id: sourceId, values } }
}

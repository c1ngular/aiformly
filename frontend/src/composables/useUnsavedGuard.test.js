// useUnsavedGuard 单元测试：确认弹窗的 Promise 语义与受控关闭拦截。
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref, computed } from 'vue'

const destroy = vi.fn()
let lastOptions = null
vi.mock('tdesign-vue-next', () => ({
  DialogPlugin: {
    confirm: (options) => {
      lastOptions = options
      return { destroy }
    },
  },
}))

import { confirmDiscard, useCloseGuard } from './useUnsavedGuard'

beforeEach(() => {
  destroy.mockClear()
  lastOptions = null
})

describe('confirmDiscard', () => {
  it('确认放弃：resolve true 并销毁弹窗', async () => {
    const p = confirmDiscard()
    lastOptions.onConfirm()
    await expect(p).resolves.toBe(true)
    expect(destroy).toHaveBeenCalled()
  })

  it('取消 / 关闭：resolve false 并销毁弹窗（只结算一次）', async () => {
    const p = confirmDiscard()
    lastOptions.onCancel()
    lastOptions.onClose()
    await expect(p).resolves.toBe(false)
    expect(destroy).toHaveBeenCalledTimes(2)
  })
})

describe('useCloseGuard', () => {
  it('打开直接放行', async () => {
    const visible = ref(false)
    const { onVisibleChange } = useCloseGuard(visible, ref(true))
    await onVisibleChange(true)
    expect(visible.value).toBe(true)
  })

  it('无改动直接关闭，不弹确认', async () => {
    const visible = ref(true)
    const { onVisibleChange } = useCloseGuard(visible, ref(false))
    await onVisibleChange(false)
    expect(visible.value).toBe(false)
    expect(lastOptions).toBe(null)
  })

  it('有改动且用户取消：保持打开', async () => {
    const visible = ref(true)
    const dirty = ref(true)
    const { onVisibleChange } = useCloseGuard(visible, dirty)
    const p = onVisibleChange(false)
    lastOptions.onCancel()
    await p
    expect(visible.value).toBe(true)
  })

  it('有改动且用户确认放弃：关闭', async () => {
    const visible = ref(true)
    const dirty = ref(true)
    const { onVisibleChange } = useCloseGuard(visible, dirty)
    const p = onVisibleChange(false)
    lastOptions.onConfirm()
    await p
    expect(visible.value).toBe(false)
  })

  it('isDirty 为计算属性时同样生效', async () => {
    const visible = ref(true)
    const changed = ref(false)
    const isDirty = computed(() => changed.value)
    const { onVisibleChange } = useCloseGuard(visible, isDirty)
    changed.value = true
    const p = onVisibleChange(false)
    lastOptions.onConfirm()
    await p
    expect(visible.value).toBe(false)
  })
})

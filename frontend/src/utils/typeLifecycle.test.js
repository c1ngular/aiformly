// typeLifecycle 单元测试：停用/归档两标志的展示口径与非法组合校验。
import { describe, it, expect } from 'vitest'
import {
  lifecycleState,
  lifecycleLabel,
  lifecycleTheme,
  lifecycleError,
  isArchived,
  canCreateOnType,
} from './typeLifecycle'

describe('lifecycleState / label / theme', () => {
  it('三态互斥：归档优先于启用', () => {
    expect(lifecycleState({ enabled: true, archived: false })).toBe('active')
    expect(lifecycleState({ enabled: false, archived: false })).toBe('disabled')
    expect(lifecycleState({ enabled: false, archived: true })).toBe('archived')
    // 非法组合（存量脏数据）按归档展示
    expect(lifecycleState({ enabled: true, archived: true })).toBe('archived')
    expect(lifecycleState(undefined)).toBe('disabled')
  })

  it('文案与主题', () => {
    expect(lifecycleLabel({ enabled: true })).toBe('启用中')
    expect(lifecycleLabel({ enabled: false })).toBe('已停用')
    expect(lifecycleLabel({ archived: true })).toBe('已归档')
    expect(lifecycleTheme({ enabled: true })).toBe('success')
    expect(lifecycleTheme({ enabled: false })).toBe('warning')
    expect(lifecycleTheme({ archived: true })).toBe('default')
  })
})

describe('lifecycleError', () => {
  it('启用+归档为非法组合，其余合法', () => {
    expect(lifecycleError({ enabled: true, archived: true })).not.toBe('')
    expect(lifecycleError({ enabled: true, archived: false })).toBe('')
    expect(lifecycleError({ enabled: false, archived: true })).toBe('')
    expect(lifecycleError({ enabled: false, archived: false })).toBe('')
    expect(lifecycleError()).toBe('')
  })
})

describe('isArchived / canCreateOnType', () => {
  it('归档只读；停用与归档都不可新增', () => {
    expect(isArchived({ archived: true })).toBe(true)
    expect(isArchived({ archived: false })).toBe(false)
    expect(canCreateOnType({ enabled: true, archived: false })).toBe(true)
    expect(canCreateOnType({ enabled: false, archived: false })).toBe(false)
    expect(canCreateOnType({ enabled: false, archived: true })).toBe(false)
  })
})

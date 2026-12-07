// permGrant 单元测试：授权覆盖判定（与后端 permissions.Covers 同口径）。
import { describe, it, expect } from 'vitest'
import { valueRank, covers, grantableValues } from './permGrant'

describe('valueRank', () => {
  it('deny < own < allow/all，未知值按 deny', () => {
    expect(valueRank('deny')).toBe(0)
    expect(valueRank('own')).toBe(1)
    expect(valueRank('allow')).toBe(2)
    expect(valueRank('all')).toBe(2)
    expect(valueRank(undefined)).toBe(0)
  })
})

describe('covers', () => {
  it('作用域型：own 需自身 ∈ {own, all}，all 需自身 = all', () => {
    expect(covers('all', 'all')).toBe(true)
    expect(covers('all', 'own')).toBe(true)
    expect(covers('own', 'own')).toBe(true)
    expect(covers('own', 'all')).toBe(false)
    expect(covers('deny', 'own')).toBe(false)
  })

  it('开关型：allow 需自身 allow；deny 恒被覆盖', () => {
    expect(covers('allow', 'allow')).toBe(true)
    expect(covers('deny', 'allow')).toBe(false)
    expect(covers('deny', 'deny')).toBe(true)
    expect(covers('allow', 'deny')).toBe(true)
  })
})

describe('grantableValues', () => {
  it('按自身取值过滤取值域，保持原顺序', () => {
    expect(grantableValues('all', ['deny', 'own', 'all'])).toEqual(['deny', 'own', 'all'])
    expect(grantableValues('own', ['deny', 'own', 'all'])).toEqual(['deny', 'own'])
    expect(grantableValues('deny', ['deny', 'own', 'all'])).toEqual(['deny'])
    expect(grantableValues('allow', ['deny', 'allow'])).toEqual(['deny', 'allow'])
    expect(grantableValues('deny', ['deny', 'allow'])).toEqual(['deny'])
  })

  it('空取值域/缺省入参返回空数组', () => {
    expect(grantableValues('all', [])).toEqual([])
    expect(grantableValues('all', undefined)).toEqual([])
  })
})

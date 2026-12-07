// validators 单元测试：手机号正则与后端 ^1\d{10}$ 对齐。
import { describe, it, expect } from 'vitest'
import { PHONE_RE } from './validators'

describe('PHONE_RE', () => {
  it('接受 1 开头的 11 位数字（含 10/11/12 段，与后端一致）', () => {
    expect(PHONE_RE.test('13800000000')).toBe(true)
    expect(PHONE_RE.test('10000000000')).toBe(true)
    expect(PHONE_RE.test('19912345678')).toBe(true)
  })

  it('拒绝位数不符、非数字、非 1 开头', () => {
    expect(PHONE_RE.test('1380000000')).toBe(false)
    expect(PHONE_RE.test('138000000000')).toBe(false)
    expect(PHONE_RE.test('23800000000')).toBe(false)
    expect(PHONE_RE.test('1380000000a')).toBe(false)
    expect(PHONE_RE.test('138 0000 0000')).toBe(false)
    expect(PHONE_RE.test('')).toBe(false)
  })
})

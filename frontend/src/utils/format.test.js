// format 单元测试：字节与日期格式化的统一口径。
import { describe, it, expect } from 'vitest'
import { fmtBytes, fmtDateOnly, fmtShortTime, fmtMinute, fmtDateTime } from './format'

describe('fmtBytes', () => {
  it('按 1024 进制逐级换算，保留 1 位小数（B 档取整）', () => {
    expect(fmtBytes(0)).toBe('0 B')
    expect(fmtBytes(512)).toBe('512 B')
    expect(fmtBytes(1024)).toBe('1.0 KB')
    expect(fmtBytes(1536)).toBe('1.5 KB')
    expect(fmtBytes(1024 * 1024)).toBe('1.0 MB')
    expect(fmtBytes(1024 ** 3 * 2.5)).toBe('2.5 GB')
    expect(fmtBytes(1024 ** 4)).toBe('1.0 TB')
  })

  it('封顶 TB（不越界）', () => {
    expect(fmtBytes(1024 ** 5)).toBe('1024.0 TB')
  })

  it('null/负数显示 —', () => {
    expect(fmtBytes(null)).toBe('—')
    expect(fmtBytes(undefined)).toBe('—')
    expect(fmtBytes(-1)).toBe('—')
  })
})

describe('fmtDateOnly', () => {
  it('空值/非法值显示 —', () => {
    expect(fmtDateOnly('')).toBe('—')
    expect(fmtDateOnly(null)).toBe('—')
    expect(fmtDateOnly('not-a-date')).toBe('—')
  })

  it('合法值按本地日期格式输出', () => {
    const out = fmtDateOnly('2030-01-02T00:00:00Z')
    expect(out).not.toBe('—')
    expect(out).toMatch(/\d{4}/)
  })
})

describe('fmtShortTime', () => {
  it('UTC 文本转本地时区 MM-DD HH:mm', () => {
    expect(fmtShortTime('2026-12-04 09:30:00')).toMatch(/^\d{2}-\d{2} \d{2}:\d{2}$/)
  })

  it('非法值原样返回', () => {
    expect(fmtShortTime('x')).toBe('x')
  })
})

describe('fmtMinute', () => {
  it('T 替换为空格并截到分钟', () => {
    expect(fmtMinute('2026-12-04T09:30:45Z')).toBe('2026-12-04 09:30')
  })

  it('空值显示 —', () => {
    expect(fmtMinute('')).toBe('—')
  })
})

describe('fmtDateTime', () => {
  it('空值/非法值显示 —', () => {
    expect(fmtDateTime('')).toBe('—')
    expect(fmtDateTime('nope')).toBe('—')
  })

  it('合法值按本地完整时间输出', () => {
    expect(fmtDateTime('2026-12-04T09:30:45Z')).not.toBe('—')
  })
})

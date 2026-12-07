// html 单元测试：转义完整性与链接协议白名单（存储型 XSS 回归）。
import { describe, it, expect } from 'vitest'
import { esc, safeUrl } from './html'

describe('esc', () => {
  it('转义 & < > " \' 五个字符', () => {
    expect(esc(`<a href="x" title='y'>&</a>`)).toBe(
      '&lt;a href=&quot;x&quot; title=&#39;y&#39;&gt;&amp;&lt;/a&gt;',
    )
  })

  it('& 先转义，不产生二次转义', () => {
    expect(esc('&lt;')).toBe('&amp;lt;')
  })

  it('属性值注入被阻断（引号被转义，无法闭合属性）', () => {
    const out = esc('" onmouseover="alert(1)')
    expect(out).not.toContain('"')
    expect(out).toBe('&quot; onmouseover=&quot;alert(1)')
  })

  it('null/undefined/数字按空串或原值处理', () => {
    expect(esc(null)).toBe('')
    expect(esc(undefined)).toBe('')
    expect(esc(0)).toBe('0')
  })
})

describe('safeUrl', () => {
  it('放行 http/https 绝对地址（原样返回）', () => {
    expect(safeUrl('http://example.com/a?b=1')).toBe('http://example.com/a?b=1')
    expect(safeUrl('https://example.com')).toBe('https://example.com')
    expect(safeUrl('HTTPS://Example.com')).toBe('HTTPS://Example.com')
  })

  it('拒绝 javascript:/data:/vbscript: 等可执行伪协议', () => {
    expect(safeUrl('javascript:alert(1)')).toBe('')
    expect(safeUrl('JaVaScRiPt:alert(1)')).toBe('')
    expect(safeUrl('data:text/html;base64,PHNjcmlwdD4=')).toBe('')
    expect(safeUrl('vbscript:msgbox(1)')).toBe('')
  })

  it('拒绝相对路径与无法解析的值', () => {
    expect(safeUrl('/api/uploads/1/content')).toBe('')
    expect(safeUrl('example.com')).toBe('')
    expect(safeUrl('')).toBe('')
    expect(safeUrl(null)).toBe('')
  })

  it('前后空白被裁剪后仍按协议判定；拒绝时返回 fallback', () => {
    expect(safeUrl('  https://example.com  ')).toBe('https://example.com')
    expect(safeUrl('javascript:alert(1)', '#')).toBe('#')
  })
})

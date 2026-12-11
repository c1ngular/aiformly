// roles 单元测试：角色表缓存驱动的标签文案、主题与内置判定。
import { describe, it, expect, beforeEach } from 'vitest'
import {
  BUILTIN_ROLE_LABELS,
  rolesState,
  setRoles,
  roleLabel,
  roleTheme,
  isBuiltinRole,
} from './roles'

const apiRoles = [
  { key: 'systemadmin', name: '系统管理员', builtin: true, sort_order: 0, grantable: true },
  { key: 'admin', name: '运营管理员', builtin: true, sort_order: 1, grantable: true },
  { key: 'normal', name: '普通用户', builtin: true, sort_order: 2, grantable: true },
  { key: 'reviewer', name: '审核员', builtin: false, sort_order: 3, grantable: false },
]

beforeEach(() => setRoles([]))

describe('setRoles', () => {
  it('写入并规范化角色表，非法项被丢弃', () => {
    setRoles([...apiRoles, null, { name: '无 key' }, { key: 'x' }])
    expect(rolesState.list.map((r) => r.key)).toEqual(['systemadmin', 'admin', 'normal', 'reviewer', 'x'])
    // 缺 name 回退 key，sort_order 数值化，grantable 布尔化（未下发按 false）
    expect(rolesState.list[4]).toEqual({
      key: 'x', name: 'x', builtin: false, sort_order: 0, grantable: false,
    })
    expect(rolesState.list[3]).toMatchObject({ key: 'reviewer', grantable: false })
    expect(rolesState.list[0]).toMatchObject({ key: 'systemadmin', grantable: true })
  })

  it('非数组入参清空角色表', () => {
    setRoles(apiRoles)
    expect(rolesState.list.length).toBe(4)
    setRoles(null)
    expect(rolesState.list).toEqual([])
  })
})

describe('roleLabel', () => {
  it('角色表未加载时回退内置文案，自建角色原样返回 key', () => {
    expect(roleLabel('systemadmin')).toBe('系统管理员')
    expect(roleLabel('admin')).toBe('运营管理员')
    expect(roleLabel('normal')).toBe('普通用户')
    expect(roleLabel('reviewer')).toBe('reviewer')
    expect(roleLabel('')).toBe('普通用户')
    expect(roleLabel(undefined)).toBe('普通用户')
  })

  it('角色表加载后以服务端名称为准（可与内置文案不同）', () => {
    setRoles([
      { key: 'admin', name: '运营', builtin: true, sort_order: 1 },
      { key: 'reviewer', name: '审核员', builtin: false, sort_order: 2 },
    ])
    expect(roleLabel('admin')).toBe('运营')
    expect(roleLabel('reviewer')).toBe('审核员')
    // 列表里没有的角色仍走内置兜底
    expect(roleLabel('normal')).toBe(BUILTIN_ROLE_LABELS.normal)
  })
})

describe('roleTheme', () => {
  it('内置角色固定主题，自建/未知角色回退 default', () => {
    setRoles(apiRoles)
    expect(roleTheme('systemadmin')).toBe('danger')
    expect(roleTheme('admin')).toBe('warning')
    expect(roleTheme('normal')).toBe('default')
    expect(roleTheme('reviewer')).toBe('default')
    expect(roleTheme('x')).toBe('default')
  })
})

describe('isBuiltinRole', () => {
  it('以角色表 builtin 为准；未加载时按内置三角色判定', () => {
    expect(isBuiltinRole('admin')).toBe(true)
    expect(isBuiltinRole('reviewer')).toBe(false)

    setRoles([
      { key: 'admin', name: '运营管理员', builtin: false, sort_order: 1 },
      { key: 'reviewer', name: '审核员', builtin: true, sort_order: 2 },
    ])
    expect(isBuiltinRole('admin')).toBe(false)
    expect(isBuiltinRole('reviewer')).toBe(true)
  })
})

// usePermissions 单元测试：能力判断 can / canOnType / scopeOnType / isOwnAction
// 与快照写入/清除。前端权限是 UX 软约束，此处只验证快照消费逻辑本身。
import { describe, it, expect, beforeEach, vi } from 'vitest'

vi.mock('../api/client', () => ({
  default: { get: vi.fn(async () => ({ modules: {}, types: {} })) },
}))

import {
  setPermissions,
  clearPermissions,
  ensurePermissions,
  refreshPermissions,
  moduleValue,
  usePermissions,
} from './usePermissions'
import api from '../api/client'

const matrixSnapshot = {
  modules: {
    entries: { view: 'all', create: 'own', update: 'own', delete: 'deny', export: 'all' },
    type_admin: 'allow',
    system: 'deny',
    workflow: 'allow',
  },
  types: {
    '7': { view: 'own', create: 'allow', update: 'deny', delete: 'deny', export: 'own' },
    '9': { view: 'deny', create: 'deny', update: 'deny', delete: 'deny', export: 'deny' },
  },
}

describe('setPermissions / clearPermissions', () => {
  it('写入快照并标记 loaded，非法入参被忽略', () => {
    clearPermissions()
    setPermissions(matrixSnapshot)
    const { state } = usePermissions()
    expect(state.loaded).toBe(true)
    expect(state.modules.entries.view).toBe('all')

    setPermissions(null)
    setPermissions('x')
    expect(state.loaded).toBe(true) // 非法入参不清空已有快照
  })

  it('清除后回到未加载空态', () => {
    setPermissions(matrixSnapshot)
    clearPermissions()
    const { state } = usePermissions()
    expect(state.loaded).toBe(false)
    expect(state.modules).toEqual({})
    expect(state.types).toEqual({})
  })
})

describe('ensurePermissions / refreshPermissions', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    clearPermissions()
  })

  it('未加载时兜底拉取 GET /api/me/permissions', async () => {
    api.get.mockResolvedValueOnce(matrixSnapshot)
    await ensurePermissions()
    expect(api.get).toHaveBeenCalledWith('/api/me/permissions')
    const { state } = usePermissions()
    expect(state.loaded).toBe(true)
  })

  it('已加载时不重复拉取', async () => {
    setPermissions(matrixSnapshot)
    await ensurePermissions()
    expect(api.get).not.toHaveBeenCalled()
  })

  it('拉取失败保持未加载态（401 由接口层处理）', async () => {
    api.get.mockRejectedValueOnce(new Error('401'))
    await refreshPermissions()
    const { state } = usePermissions()
    expect(state.loaded).toBe(false)
  })
})

describe('can（模块级）', () => {
  beforeEach(() => setPermissions(matrixSnapshot))

  it('单动作模块：allow 放行、deny 拒绝', () => {
    const { can } = usePermissions()
    expect(can('type_admin')).toBe(true)
    expect(can('system')).toBe(false)
  })

  it('单动作模块按唯一动作取值：workflow 的动作名是 transition（非 admin）', () => {
    const { can } = usePermissions()
    expect(can('workflow', 'transition')).toBe(true)
    expect(can('workflow')).toBe(true)
    expect(moduleValue('workflow', 'transition')).toBe('allow')
    expect(moduleValue('system', 'admin')).toBe('deny')
    expect(moduleValue('no_such', 'admin')).toBe('deny')
  })

  it('对象模块：按动作取值；all/own 视为具备能力', () => {
    const { can } = usePermissions()
    expect(can('entries', 'view')).toBe(true)
    expect(can('entries', 'create')).toBe(true) // own 也算可操作
    expect(can('entries', 'delete')).toBe(false)
    expect(can('entries', 'admin')).toBe(false) // 对象模块无 admin 动作
  })

  it('未知模块与未加载态一律拒绝', () => {
    const { can } = usePermissions()
    expect(can('no_such')).toBe(false)
    clearPermissions()
    expect(can('type_admin')).toBe(false)
  })
})

describe('canOnType / scopeOnType（类型级覆盖 > 模块默认）', () => {
  beforeEach(() => setPermissions(matrixSnapshot))

  it('类型 9 被 deny 覆盖：模块 view=all 也不可见', () => {
    const { canOnType, scopeOnType } = usePermissions()
    expect(scopeOnType(9, 'view')).toBe('deny')
    expect(canOnType(9, 'view')).toBe(false)
  })

  it('类型 7 覆盖生效：view=own、create=allow、delete 仍取模块 deny', () => {
    const { canOnType, scopeOnType } = usePermissions()
    expect(scopeOnType(7, 'view')).toBe('own')
    expect(canOnType(7, 'view')).toBe(true)
    expect(canOnType(7, 'create')).toBe(true)
    expect(canOnType(7, 'delete')).toBe(false) // 类型段缺 delete 回落模块 deny
  })

  it('无覆盖类型直接取模块默认', () => {
    const { canOnType, scopeOnType } = usePermissions()
    expect(scopeOnType(3, 'view')).toBe('all')
    expect(canOnType(3, 'delete')).toBe(false)
  })

  it('未加载时拒绝 / deny', () => {
    clearPermissions()
    const { canOnType, scopeOnType } = usePermissions()
    expect(canOnType(1, 'view')).toBe(false)
    expect(scopeOnType(1, 'view')).toBe('deny')
  })
})

describe('isOwnAction（记录级按钮显隐）', () => {
  beforeEach(() => setPermissions(matrixSnapshot))

  it('all 作用域：任何人可操作（view=all，无类型覆盖）', () => {
    const { isOwnAction } = usePermissions()
    expect(isOwnAction(3, 'view', 2, 1)).toBe(true)
    expect(isOwnAction(3, 'view', 2, 2)).toBe(true)
  })

  it('own 作用域：仅本人记录（update=own 模块默认）', () => {
    const { isOwnAction } = usePermissions()
    expect(isOwnAction(3, 'update', 1, 1)).toBe(true)
    expect(isOwnAction(3, 'update', 2, 1)).toBe(false)
  })

  it('deny 作用域：一律不可', () => {
    const { isOwnAction } = usePermissions()
    expect(isOwnAction(7, 'update', 1, 1)).toBe(false)
    expect(isOwnAction(9, 'view', 1, 1)).toBe(false)
  })
})

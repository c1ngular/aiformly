// useEntryDisplay 单元测试：字段/选项集/人员/上传名的加载与标签辅助。
// api 层打桩，验证缓存策略、树形路径拼接与上传名回退等纯展示逻辑。
import { describe, it, expect, beforeEach, vi } from 'vitest'

vi.mock('../api/client', () => ({
  default: { get: vi.fn(async () => []) },
}))

import { useEntryDisplay, inferSetKind } from './useEntryDisplay'
import api from '../api/client'

beforeEach(() => {
  vi.clearAllMocks()
})

describe('configOf / isUpload / isTreeSet', () => {
  it('config 直接读对象（后端 json.RawMessage 输出即对象），缺失回空对象', () => {
    const d = useEntryDisplay()
    expect(d.configOf({ config: { sortable: 1 } })).toEqual({ sortable: 1 })
    expect(d.configOf({})).toEqual({})
  })

  it('isUpload 覆盖五类上传类型', () => {
    const d = useEntryDisplay()
    expect(d.isUpload({ field_type: 'image' })).toBe(true)
    expect(d.isUpload({ field_type: 'archive' })).toBe(true)
    expect(d.isUpload({ field_type: 'text' })).toBe(false)
  })

  it('isTreeSet 依据缓存集合的 kind', () => {
    const d = useEntryDisplay()
    d.optionsBySet[5] = { kind: 'tree', list: [], byValue: {}, byId: {} }
    expect(d.isTreeSet({ option_set_id: 5 })).toBe(true)
    expect(d.isTreeSet({ option_set_id: 6 })).toBe(false)
  })
})

describe('optionLabel / optionLabelPath', () => {
  it('未缓存的集合原样返回 value', () => {
    const d = useEntryDisplay()
    expect(d.optionLabel(99, 'A')).toBe('A')
    expect(d.optionLabelPath(99, 'A')).toBe('A')
  })

  it('列表选项返回 label；未知值原样返回', () => {
    const d = useEntryDisplay()
    d.optionsBySet[1] = {
      kind: 'list',
      byValue: { A: { id: 11, label: '甲', value: 'A', parent_id: null } },
      byId: { 11: { id: 11, label: '甲', value: 'A', parent_id: null } },
    }
    expect(d.optionLabel(1, 'A')).toBe('甲')
    expect(d.optionLabel(1, 'X')).toBe('X')
    expect(d.optionLabelPath(1, 'A')).toBe('甲')
  })

  it('树形选项拼接完整路径「父 / 子 / 孙」', () => {
    const d = useEntryDisplay()
    const byValue = { C: { id: 3, label: '丙', value: 'C', parent_id: 2 } }
    const byId = {
      1: { id: 1, label: '甲', value: 'A', parent_id: null },
      2: { id: 2, label: '乙', value: 'B', parent_id: 1 },
      3: { id: 3, label: '丙', value: 'C', parent_id: 2 },
    }
    d.optionsBySet[2] = { kind: 'tree', byValue, byId, list: [] }
    expect(d.optionLabelPath(2, 'C')).toBe('甲 / 乙 / 丙')
  })
})

describe('userName / uploadName', () => {
  it('人员命中返回 display_name，缺 display_name 或未命中回 #id（username 不再下发）', () => {
    const d = useEntryDisplay()
    d.usersList.value = [
      { id: 1, display_name: '阿花' },
      { id: 2, display_name: '' },
    ]
    expect(d.userName(1)).toBe('阿花')
    expect(d.userName(2)).toBe('#2')
    expect(d.userName(3)).toBe('#3')
    expect(d.userName('1')).toBe('阿花') // 字符串 id 也能命中
  })

  it('上传名命中缓存，否则回退 文件#id', () => {
    const d = useEntryDisplay()
    d.uploadNamesMap[7] = '现场照片.png'
    expect(d.uploadName(7)).toBe('现场照片.png')
    expect(d.uploadName(8)).toBe('文件#8')
  })
})

describe('inferSetKind', () => {
  it('任一选项带 parent_id 即树形，否则平铺', () => {
    expect(inferSetKind([{ id: 1, parent_id: null }])).toBe('list')
    expect(inferSetKind([{ id: 1, parent_id: null }, { id: 2, parent_id: 1 }])).toBe('tree')
    expect(inferSetKind([])).toBe('list')
    expect(inferSetKind(undefined)).toBe('list')
  })
})

describe('loadFields', () => {
  it('空 typeId 清空字段且不发请求', async () => {
    const d = useEntryDisplay()
    await d.loadFields('')
    expect(d.fields.value).toEqual([])
    expect(api.get).not.toHaveBeenCalled()
  })

  it('过滤停用字段；选项按类型端点一次性拉取并缓存（重复调用不重复请求）', async () => {
    api.get.mockImplementation(async (url) => {
      if (url === '/api/registry-types/1/fields') {
        return [
          { id: 1, enabled: true, field_type: 'radio', option_set_id: 10 },
          { id: 2, enabled: false, field_type: 'text' },
        ]
      }
      if (url === '/api/registry-types/1/options') {
        return {
          sets: {
            '10': {
              kind: 'list',
              leaf_only: true,
              options: [{ id: 11, label: '甲', value: 'A', parent_id: null }],
            },
          },
        }
      }
      throw new Error('unexpected ' + url)
    })

    const d = useEntryDisplay()
    await d.loadFields(1)
    expect(d.fields.value).toHaveLength(1)
    expect(d.fields.value[0].id).toBe(1)
    expect(d.optionsBySet[10].kind).toBe('list')
    expect(d.optionsBySet[10].leafOnly).toBe(true)
    expect(d.optionLabel(10, 'A')).toBe('甲')

    const calls = api.get.mock.calls.length
    await d.loadFields(1)
    // 字段列表每次重拉，仅选项走缓存：第二次只增加 1 次字段请求
    expect(api.get.mock.calls.length).toBe(calls + 1)
  })

  it('选项集元信息由后端下发：kind/leaf_only 直接采用，不再靠推断', async () => {
    api.get.mockImplementation(async (url) => {
      if (url === '/api/registry-types/2/fields') {
        return [{ id: 5, enabled: true, field_type: 'radio', option_set_id: 20 }]
      }
      if (url === '/api/registry-types/2/options') {
        return {
          sets: {
            '20': {
              kind: 'tree',
              // leaf_only=false：任意层级可选，前端不得再按「仅叶子」渲染
              leaf_only: false,
              options: [
                { id: 21, label: '父', value: 'P', parent_id: null },
                { id: 22, label: '子', value: 'C', parent_id: 21 },
              ],
            },
          },
        }
      }
      throw new Error('unexpected ' + url)
    })
    const d = useEntryDisplay()
    await d.loadFields(2)
    expect(d.optionsBySet[20].kind).toBe('tree')
    expect(d.optionsBySet[20].leafOnly).toBe(false)
    expect(d.optionLabelPath(20, 'C')).toBe('父 / 子')
  })

  it('类型未引用任何选项集时不请求选项端点', async () => {
    api.get.mockImplementation(async (url) => {
      if (url === '/api/registry-types/3/fields') {
        return [{ id: 1, enabled: true, field_type: 'text' }]
      }
      throw new Error('unexpected ' + url)
    })
    const d = useEntryDisplay()
    await d.loadFields(3)
    expect(api.get).toHaveBeenCalledTimes(1)
    expect(d.optionsBySet).toEqual({})
  })
})

describe('loadUsers / loadUploadNames', () => {
  it('loadUsers 拉取人员选项（仅 id/display_name）', async () => {
    api.get.mockResolvedValueOnce([{ id: 1, display_name: '阿花' }])
    const d = useEntryDisplay()
    await d.loadUsers()
    expect(api.get).toHaveBeenCalledWith('/api/users/options')
    expect(d.userName(1)).toBe('阿花')
  })

  it('loadUploadNames 收集上传字段值中的 id 批量补名并缓存', async () => {
    api.get.mockResolvedValueOnce([
      { id: 7, name: '现场照片.png' },
      { id: 9, name: '记录.zip' },
    ])
    const d = useEntryDisplay()
    d.fields.value = [
      { id: 1, field_type: 'image', enabled: true },
      { id: 2, field_type: 'text', enabled: true },
    ]
    await d.loadUploadNames([{ values: { '1': '7, 9', '2': 'text值' } }])
    expect(api.get).toHaveBeenCalledWith('/api/uploads/batch-meta?ids=7,9')
    expect(d.uploadName(7)).toBe('现场照片.png')
    expect(d.uploadName(9)).toBe('记录.zip')
  })

  it('无上传值时不发请求', async () => {
    const d = useEntryDisplay()
    d.fields.value = [{ id: 1, field_type: 'image', enabled: true }]
    await d.loadUploadNames([{ values: {} }, { values: { '1': '' } }])
    expect(api.get).not.toHaveBeenCalled()
  })
})

// 条件字段可见性：按显示条件（fields.visibility）计算字段在填报表单中的
// 可见状态。语义见迁移 0021 与 internal/fields/visibility.go：
// 单条件、无链式——源字段值命中 values 中任一取值即显示，其余隐藏。
import { computed, watch } from 'vue'

// 纯函数：判断字段在给定源字段值下是否可见（独立导出供单元测试）。
// field.visibility 形如 { source_field_id, values }；无条件 = 恒显示。
export function isFieldVisible(field, sourceValue) {
  const cond = field?.visibility
  if (!cond || !cond.source_field_id) return true
  const values = cond.values || []
  if (!values.length) return false // 防御：空取值的条件后端不会下发，恒隐藏
  const raw = String(sourceValue ?? '').trim()
  if (!raw) return false // 源字段未填 → 条件未命中
  return raw.split(',').some((t) => values.includes(t.trim()))
}

// useFieldVisibility 组合式函数：基于 fields 定义与当前表单值派生可见集合。
// getValue(sourceFieldId) 读取源字段当前值；onHidden(field) 在字段由可见转为
// 隐藏时回调（调用方借此清空表单值，保证陈旧值不随表单提交）。
export function useFieldVisibility(fieldsRef, getValue, onHidden) {
  const visibleIds = computed(() => {
    const set = new Set()
    for (const f of fieldsRef.value) {
      if (isFieldVisible(f, f.visibility?.source_field_id != null ? getValue(f.visibility.source_field_id) : undefined)) {
        set.add(f.id)
      }
    }
    return set
  })

  const isVisible = (f) => visibleIds.value.has(f.id)

  if (onHidden) {
    watch(visibleIds, (now, prev) => {
      if (!prev) return
      for (const id of prev) {
        if (!now.has(id)) onHidden(id)
      }
    })
  }

  return { isVisible, visibleIds }
}

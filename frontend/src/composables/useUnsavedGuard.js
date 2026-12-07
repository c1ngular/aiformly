// 未保存更改守卫：关闭抽屉/对话框或离开路由前二次确认，无改动直接放行。
import { DialogPlugin } from 'tdesign-vue-next'

// confirmDiscard 返回 Promise<boolean>：true = 用户确认放弃更改
export function confirmDiscard(message = '当前有未保存的更改，确定放弃并关闭吗？') {
  return new Promise((resolve) => {
    let settled = false
    const settle = (v) => {
      if (settled) return
      settled = true
      resolve(v)
    }
    // TDesign DialogPlugin 的 onConfirm/onCancel 上下文只有 {e, trigger}，
    // 关闭对话框须调用插件实例的 destroy()
    const dialog = DialogPlugin.confirm({
      header: '放弃未保存的更改',
      body: message,
      confirmBtn: { content: '放弃更改', theme: 'danger' },
      cancelBtn: '继续编辑',
      onConfirm: () => {
        dialog.destroy()
        settle(true)
      },
      onCancel: () => {
        dialog.destroy()
        settle(false)
      },
      onClose: () => {
        dialog.destroy()
        settle(false)
      },
    })
  })
}

// useCloseGuard 受控 visible 的关闭拦截：
// 模板用 :visible + @update:visible="onVisibleChange"（替代 v-model:visible），
// 关闭时若有未保存改动先确认；无改动或确认放弃后才真正关闭。
export function useCloseGuard(visible, isDirty) {
  async function onVisibleChange(next) {
    if (next) {
      visible.value = true
      return
    }
    if (isDirty.value && !(await confirmDiscard())) return
    visible.value = false
  }
  return { onVisibleChange }
}

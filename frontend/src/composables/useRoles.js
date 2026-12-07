// 角色表（GET /api/roles）的前端共享加载层。
//
// 端点要求 users.admin 或 perm_admin.admin 之一（服务端校验），无权限者调用会
// 403——所以调用方必须先按权限快照判断是否发起请求，避免无谓的 403 触发
// 接口层的权限刷新事件。拉取失败时保持 rolesState 为空，标签回退内置文案。
import { computed } from 'vue'
import api from '../api/client'
import { rolesState, setRoles } from '../utils/roles'

// 并发去重：多个页面同时挂载只发一次请求
let inflight = null

export function useRoles() {
  const roles = computed(() => rolesState.list)

  // loadRoles 拉取并写入角色表；已加载则直接返回缓存。失败向上抛，由调用方决定降级
  async function loadRoles() {
    if (rolesState.list.length) return rolesState.list
    if (!inflight) {
      inflight = api
        .get('/api/roles')
        .then((list) => setRoles(list))
        .finally(() => {
          inflight = null
        })
    }
    return inflight
  }

  return { roles, loadRoles }
}

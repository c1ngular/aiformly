import { createRouter, createWebHistory } from 'vue-router'
import api, { getAppName } from '../api/client'

const routes = [
  { path: '/', redirect: '/dashboard' },
  { path: '/login', name: 'login', meta: { title: '登录' }, component: () => import('../views/Login.vue') },
  { path: '/dashboard', name: 'dashboard', meta: { title: '数据概览' }, component: () => import('../views/Dashboard.vue') },
  { path: '/users', name: 'users', meta: { title: '用户管理', minRole: 'admin' }, component: () => import('../views/UserManagement.vue') },
  { path: '/fields', name: 'fields', meta: { title: '字段管理', minRole: 'admin' }, component: () => import('../views/FieldManagement.vue') },
  { path: '/options', name: 'options', meta: { title: '选项管理', minRole: 'admin' }, component: () => import('../views/OptionManagement.vue') },
  { path: '/types', name: 'types', meta: { title: '类型管理', minRole: 'systemadmin' }, component: () => import('../views/TypeManagement.vue') },
  // 信息数据页按类型路由：/registry/:typeId（动态菜单每类型一项）；
  // /registry 无参数时由页面内部重定向到第一个启用类型
  { path: '/registry/:typeId(\\d+)?', name: 'registry', meta: { title: '数据填报' }, component: () => import('../views/RegistryManagement.vue') },
  // 单条信息详情页：只读展示，查看范围由后端 entries_visibility 接口口径决定
  { path: '/registry/:typeId(\\d+)/entry/:id(\\d+)', name: 'registry-entry', meta: { title: '信息详情' }, component: () => import('../views/EntryDetail.vue') },
  { path: '/system', name: 'system', meta: { title: '系统管理', minRole: 'systemadmin' }, component: () => import('../views/SystemManagement.vue') },
  // 授权管理独立菜单项：管理员及以上可见可操作（续期上传），docs/license_design.md §5
  { path: '/license', name: 'license', meta: { title: '授权管理', minRole: 'admin' }, component: () => import('../views/LicenseManagement.vue') },
]

const router = createRouter({
  history: createWebHistory(),
  routes,
})

// 角色层级：与后端 RBAC 及 BasicLayout 菜单口径一致
const ROLE_RANK = { systemadmin: 3, admin: 2, normal: 1 }

// 从 localStorage 读当前用户角色（登录时写入，登出/401 时清除）
function currentRoleRank() {
  try {
    const u = JSON.parse(localStorage.getItem('aiformly_user') || 'null')
    return ROLE_RANK[u?.role] || 0
  } catch {
    return 0
  }
}

// 登录守卫：未登录只能访问登录页，已登录访问登录页跳回数据概览；
// 角色守卫：minRole 不满足时回数据概览（仅 UX 层，后端接口仍强制校验）
router.beforeEach((to) => {
  const loggedIn = api.isLoggedIn()
  if (!loggedIn && to.path !== '/login') {
    return { path: '/login' }
  }
  if (loggedIn && to.path === '/login') {
    return { path: '/dashboard' }
  }
  if (to.meta.minRole && currentRoleRank() < ROLE_RANK[to.meta.minRole]) {
    return { path: '/dashboard' }
  }
  return true
})

router.afterEach((to) => {
  const name = getAppName()
  document.title = to.meta.title ? `${to.meta.title} - ${name}` : name
})

export default router

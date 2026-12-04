import { createRouter, createWebHistory } from 'vue-router'
import api, { getAppName } from '../api/client'
import { ensurePermissions, usePermissions } from '../composables/usePermissions'

const routes = [
  { path: '/', redirect: '/dashboard' },
  { path: '/login', name: 'login', meta: { title: '登录' }, component: () => import('../views/Login.vue') },
  { path: '/dashboard', name: 'dashboard', meta: { title: '数据概览' }, component: () => import('../views/Dashboard.vue') },
  // 我的填报：跨类型的个人填报聚合（登录即可，本人数据天然可查）
  { path: '/mine', name: 'mine', meta: { title: '我的填报' }, component: () => import('../views/MyPage.vue') },
  // 全局搜索：跨类型关键字检索（登录即可，类型可见性与列表页同口径）
  { path: '/search', name: 'search', meta: { title: '全局搜索' }, component: () => import('../views/SearchResults.vue') },
  { path: '/users', name: 'users', meta: { title: '用户管理', perm: 'users.view' }, component: () => import('../views/UserManagement.vue') },
  { path: '/fields', name: 'fields', meta: { title: '字段管理', perm: 'field_admin' }, component: () => import('../views/FieldManagement.vue') },
  { path: '/options', name: 'options', meta: { title: '选项管理', perm: 'option_admin' }, component: () => import('../views/OptionManagement.vue') },
  { path: '/types', name: 'types', meta: { title: '类型管理', perm: 'type_admin' }, component: () => import('../views/TypeManagement.vue') },
  // 信息数据页按类型路由：/registry/:typeId（动态菜单每类型一项）；
  // /registry 无参数时由页面内部重定向到第一个启用类型
  { path: '/registry/:typeId(\\d+)?', name: 'registry', meta: { title: '数据填报' }, component: () => import('../views/RegistryManagement.vue') },
  // 单条信息详情页：只读展示，查看范围由权限矩阵 view 作用域决定
  { path: '/registry/:typeId(\\d+)/entry/:id(\\d+)', name: 'registry-entry', meta: { title: '信息详情' }, component: () => import('../views/EntryDetail.vue') },
  { path: '/system', name: 'system', meta: { title: '系统管理', perm: 'system' }, component: () => import('../views/SystemManagement.vue') },
  // 授权管理独立菜单项（续期上传按矩阵 license.admin；续期按钮页内灰化）
  { path: '/license', name: 'license', meta: { title: '授权管理', perm: 'license' }, component: () => import('../views/LicenseManagement.vue') },
  // 权限矩阵编辑（perm_admin：admin 及以上可进入，行级编辑范围页内区分）
  { path: '/permissions', name: 'permissions', meta: { title: '权限管理', perm: 'perm_admin' }, component: () => import('../views/PermissionMatrix.vue') },
]

const router = createRouter({
  history: createWebHistory(),
  routes,
})

// 登录守卫：未登录只能访问登录页，已登录访问登录页跳回数据概览；
// 权限守卫：meta.perm 不满足时回数据概览（仅 UX 层，后端接口仍强制校验）。
// 首次导航/深链直开时快照可能未加载（登录响应缺失），先兜底拉取。
const { can } = usePermissions()

router.beforeEach(async (to) => {
  const loggedIn = api.isLoggedIn()
  if (!loggedIn && to.path !== '/login') {
    return { path: '/login' }
  }
  if (loggedIn && to.path === '/login') {
    return { path: '/dashboard' }
  }
  if (to.meta.perm) {
    await ensurePermissions()
    const [module, action] = to.meta.perm.split('.')
    if (!can(module, action)) {
      return { path: '/dashboard' }
    }
  }
  return true
})

router.afterEach((to) => {
  const name = getAppName()
  document.title = to.meta.title ? `${to.meta.title} - ${name}` : name
})

export default router

import { createRouter, createWebHistory } from 'vue-router'
import api, { getAppName } from '../api/client'

const routes = [
  { path: '/', redirect: '/dashboard' },
  { path: '/login', name: 'login', meta: { title: '登录' }, component: () => import('../views/Login.vue') },
  { path: '/dashboard', name: 'dashboard', meta: { title: '数据概览' }, component: () => import('../views/Dashboard.vue') },
  { path: '/users', name: 'users', meta: { title: '用户管理' }, component: () => import('../views/UserManagement.vue') },
  { path: '/fields', name: 'fields', meta: { title: '字段管理' }, component: () => import('../views/FieldManagement.vue') },
  { path: '/options', name: 'options', meta: { title: '选项管理' }, component: () => import('../views/OptionManagement.vue') },
  { path: '/types', name: 'types', meta: { title: '表单管理' }, component: () => import('../views/TypeManagement.vue') },
  // 登记数据页按类型路由：/registry/:typeId（动态菜单每类型一项）；
  // /registry 无参数时由页面内部重定向到第一个启用类型
  { path: '/registry/:typeId(\\d+)?', name: 'registry', meta: { title: '数据登记' }, component: () => import('../views/RegistryManagement.vue') },
  { path: '/system', name: 'system', meta: { title: '系统管理' }, component: () => import('../views/SystemManagement.vue') },
]

const router = createRouter({
  history: createWebHistory(),
  routes,
})

// 登录守卫：未登录只能访问登录页，已登录访问登录页跳回数据概览
router.beforeEach((to) => {
  const loggedIn = api.isLoggedIn()
  if (!loggedIn && to.path !== '/login') {
    return { path: '/login' }
  }
  if (loggedIn && to.path === '/login') {
    return { path: '/dashboard' }
  }
  return true
})

router.afterEach((to) => {
  const name = getAppName()
  document.title = to.meta.title ? `${to.meta.title} - ${name}` : name
})

export default router

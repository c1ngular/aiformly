import { createRouter, createWebHistory } from 'vue-router'
import api from '../api/client'

const routes = [
  { path: '/', redirect: '/dashboard' },
  { path: '/login', name: 'login', meta: { title: '登录' }, component: () => import('../views/Login.vue') },
  { path: '/dashboard', name: 'dashboard', meta: { title: '仪表盘' }, component: () => import('../views/Dashboard.vue') },
  { path: '/users', name: 'users', meta: { title: '用户管理' }, component: () => import('../views/UserManagement.vue') },
  { path: '/roles', name: 'roles', meta: { title: '角色管理' }, component: () => import('../views/RoleManagement.vue') },
  { path: '/permissions', name: 'permissions', meta: { title: '权限管理' }, component: () => import('../views/PermissionManagement.vue') },
  { path: '/fields', name: 'fields', meta: { title: '字段管理' }, component: () => import('../views/FieldManagement.vue') },
  { path: '/options', name: 'options', meta: { title: '选项管理' }, component: () => import('../views/OptionManagement.vue') },
  { path: '/registry', name: 'registry', meta: { title: '登记管理' }, component: () => import('../views/RegistryManagement.vue') },
  { path: '/system', name: 'system', meta: { title: '系统管理' }, component: () => import('../views/SystemManagement.vue') },
]

const router = createRouter({
  history: createWebHistory(),
  routes,
})

// 登录守卫：未登录只能访问登录页，已登录访问登录页跳回仪表盘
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
  document.title = to.meta.title ? `${to.meta.title} - 值班登记管理系统` : '值班登记管理系统'
})

export default router

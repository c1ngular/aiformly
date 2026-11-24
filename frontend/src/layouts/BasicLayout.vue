<script setup>
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  UserIcon,
  UsergroupIcon,
  SecuredIcon,
  ViewListIcon,
  CheckCircleIcon,
  EditIcon,
  SettingIcon,
  DashboardIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
} from 'tdesign-icons-vue-next'
import api from '../api/client'

const route = useRoute()
const router = useRouter()

const collapsed = ref(false)

// 从 localStorage 读取当前登录用户信息（角色名暂用 mock，待后端角色接口就绪后替换）
const userName = ref('未登录')
const userRole = ref('系统管理员')
try {
  const cached = JSON.parse(localStorage.getItem('dutymgr_user') || 'null')
  if (cached) {
    userName.value = cached.display_name || cached.username || '未登录'
  }
} catch {
  // 解析失败时保持默认展示
}

const profileVisible = ref(false)

const activeMenu = computed(() => route.path)

const menus = [
  { path: '/dashboard', title: '仪表盘', icon: () => DashboardIcon },
  { path: '/users', title: '用户管理', icon: () => UserIcon },
  { path: '/roles', title: '角色管理', icon: () => UsergroupIcon },
  { path: '/permissions', title: '权限管理', icon: () => SecuredIcon },
  { path: '/fields', title: '字段管理', icon: () => ViewListIcon },
  { path: '/options', title: '选项管理', icon: () => CheckCircleIcon },
  { path: '/registry', title: '登记管理', icon: () => EditIcon },
  { path: '/system', title: '系统管理', icon: () => SettingIcon },
]

function onMenuChange(newValue) {
  if (typeof newValue === 'string' && newValue !== route.path) {
    router.push(newValue)
  }
}

function onDropdownClick(data) {
  if (data.value === 'profile') {
    profileVisible.value = true
  } else if (data.value === 'logout') {
    // 调用登出接口并跳转登录页
    api
      .logout()
      .then(() => router.push('/login'))
      .catch((err) => MessagePlugin.error(err.message))
  }
}
</script>

<template>
  <t-layout class="basic-layout">
    <t-header>
      <t-head-menu
        class="top-menu"
        :value="activeMenu"
        theme="light"
        @change="onMenuChange"
      >
        <template #logo>
          <div class="logo" @click="router.push('/dashboard')">
            <span class="logo-title">值班登记管理系统</span>
          </div>
        </template>
        <template #operations>
          <div class="user-info">
            <t-dropdown
              :options="[
                { content: '修改个人信息', value: 'profile' },
                { content: '退出登录', value: 'logout' },
              ]"
              trigger="click"
              @click="onDropdownClick"
            >
              <t-avatar size="32px">
                <template #icon>
                  <UserIcon />
                </template>
              </t-avatar>
            </t-dropdown>
            <div class="user-meta">
              <span class="user-name">{{ userName }}</span>
              <span class="user-role">{{ userRole }}</span>
            </div>
          </div>
        </template>
      </t-head-menu>
    </t-header>
    <t-dialog
      v-model:visible="profileVisible"
      header="修改个人信息"
      mode="modal"
      :confirm-btn="{ content: '保存', theme: 'primary' }"
    >
      功能建设中
    </t-dialog>
    <t-layout>
      <t-aside :width="collapsed ? '64px' : '232px'">
        <t-menu
          class="side-menu"
          :value="activeMenu"
          :collapsed="collapsed"
          :width="collapsed ? 64 : 232"
          @change="onMenuChange"
        >
          <t-menu-item
            v-for="menu in menus"
            :key="menu.path"
            :value="menu.path"
          >
            <template #icon>
              <component :is="menu.icon()" />
            </template>
            {{ menu.title }}
          </t-menu-item>
          <template #operations>
            <t-tooltip :content="collapsed ? '展开侧边栏' : '收起侧边栏'">
              <t-button
                variant="text"
                shape="square"
                @click="collapsed = !collapsed"
              >
                <template #icon>
                  <ChevronRightIcon v-if="collapsed" />
                  <ChevronLeftIcon v-else />
                </template>
              </t-button>
            </t-tooltip>
          </template>
        </t-menu>
      </t-aside>
      <t-layout class="main-column">
        <t-content class="page-content">
          <router-view />
        </t-content>
        <t-footer class="page-footer">
          Copyright All Rights Reserved
        </t-footer>
      </t-layout>
    </t-layout>
  </t-layout>
</template>

<style scoped>
.basic-layout {
  height: 100vh;
}

.basic-layout > .t-layout__header {
  border-bottom: 1px solid var(--td-component-stroke);
}

.top-menu {
  /* 左 padding 置 0：head-menu logo 槽自带的 24px 内边距恰好与侧边栏菜单图标列（x=24）对齐 */
  padding: 0 var(--td-comp-paddingLR-xl) 0 0;
}

.logo {
  cursor: pointer;
  display: flex;
  align-items: center;
}

.logo-title {
  font-size: var(--td-font-size-headline-medium);
  font-weight: 600;
  color: var(--td-brand-color);
}

.user-info {
  display: flex;
  align-items: center;
  gap: var(--td-comp-margin-s);
  cursor: pointer;
}

.user-meta {
  display: flex;
  flex-direction: column;
  line-height: 1.2;
}

.user-name {
  font-size: var(--td-font-size-body-medium);
  color: var(--td-text-color-primary);
}

.user-role {
  font-size: var(--td-font-size-body-small);
  color: var(--td-text-color-secondary);
}

.side-menu {
  height: 100%;
}

.side-menu :deep(.t-menu__operations) {
  justify-content: center;
}

.page-content {
  padding: var(--td-comp-paddingTB-xl) var(--td-comp-paddingLR-xl);
  overflow: auto;
  background: var(--td-bg-color-page);
}

.page-footer {
  text-align: center;
  color: var(--td-text-color-placeholder);
  font-size: var(--td-font-size-body-small);
  border-top: 1px solid var(--td-component-stroke);
  background: var(--td-bg-color-container);
}
</style>

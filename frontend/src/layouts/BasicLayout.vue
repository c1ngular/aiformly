<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  UserIcon,
  UsergroupIcon,
  ViewColumnIcon,
  RootListIcon,
  CheckCircleIcon,
  EditIcon,
  SettingIcon,
  SearchIcon,
  SecuredIcon,
  LockOnIcon,
  DashboardIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  MoonIcon,
  SunnyIcon,
} from 'tdesign-icons-vue-next'
import api, {
  getAppName,
  setAppName,
  getAppCompany,
  setAppCompany,
  getAppLogoUrl,
  setAppLogoUrl,
  getAppVersion,
  setAppVersion,
  getPasswordMinLength,
  setPasswordMinLength,
  setFirstDayOfWeek,
} from '../api/client'
import { licenseInfo, licenseLoaded, licenseState, loadLicense } from '../api/license'
import { usePermissions, refreshPermissions, setPermissions } from '../composables/usePermissions'
import { useRoles } from '../composables/useRoles'
import { fmtDateOnly } from '../utils/format'
import { roleLabel } from '../utils/roles'
import { readStoredUser } from '../utils/user'
import { PHONE_RE } from '../utils/validators'
import { getTheme, setTheme } from '../theme'

const route = useRoute()
const router = useRouter()

const collapsed = ref(false)

// 从 localStorage 读取当前登录用户信息（登录接口返回，含角色）。
// 必须 reactive：onMounted 里 /api/auth/me 返回后 Object.assign 补齐 role，
// 普通对象不会触发下方 computed 重算（角色标签会永远停在旧值）。
const currentUser = reactive(readStoredUser())
const userName = ref(currentUser.display_name || currentUser.username || '未登录')
// 系统名称：登录时缓存于 localStorage；启动时从服务端刷新（配置可改）
const appTitle = ref(getAppName())
// 应用版本：页脚展示，随 app-config 拉取刷新
const appVersion = ref(getAppVersion())
// 公司名称：页脚版权信息展示，留空回退通用文案
const appCompany = ref(getAppCompany())
// 品牌 Logo：配置 logo_file 后展示（与名称并列），留空仅显示文字名称
const appLogoUrl = ref(getAppLogoUrl())
const year = new Date().getFullYear()
// 版权后缀：有公司名时 " 公司名."，空则仅年份（模板内联空格会被
// Vue whitespace condense 吞掉，故用计算属性拼接保证空格稳定）
const companySuffix = computed(() => (appCompany.value ? ` ${appCompany.value}.` : ''))
// 角色不再固定三选一：顶栏角色名称来自角色表（GET /api/roles）。菜单与页面能力
// 一律按权限快照（usePermissions）判定；role 仅保留身份语义（顶栏角色标签）。
const { can } = usePermissions()
const { loadRoles } = useRoles()
const userRole = computed(() => roleLabel(currentUser.role))

// 角色表需 users.admin 或 perm_admin.admin 之一（否则 403）：无权限者不请求，
// 顶栏标签回退内置文案，自建角色显示 key
async function syncRoleLabels() {
  if (!can('users', 'admin') && !can('perm_admin')) return
  try {
    await loadRoles()
  } catch {
    // 标签回退内置文案
  }
}

const profileVisible = ref(false)
// 信息详情页挂在 /registry/:typeId/entry/:id 下，菜单高亮回所属类型的数据填报项
const activeMenu = computed(() =>
  route.name === 'registry-entry' ? `/registry/${route.params.typeId}` : route.path,
)

// ========== 信息类型动态菜单：每个启用中的类型一个一级菜单项 ==========
const registryTypes = ref([])
async function loadRegistryTypes() {
  try {
    registryTypes.value = (await api.get('/api/registry-types')).filter((t) => t.enabled)
  } catch {
    registryTypes.value = []
  }
}
window.addEventListener('aiformly:types-change', loadRegistryTypes)
// 权限矩阵保存后刷新快照（菜单即时重算，无需整页刷新）；
// 类型列表按可见范围过滤下发，权限变化可能增减菜单项，一并重拉
window.addEventListener('aiformly:permissions-change', async () => {
  await refreshPermissions()
  loadRegistryTypes()
  syncRoleLabels()
  // 权限被收回后当前页可能已不可访问：按路由 meta.perm 重算，不满足则回数据概览
  const perm = route.meta.perm
  if (perm) {
    const [module, action] = perm.split('.')
    if (!can(module, action)) router.replace('/dashboard')
  }
})

// ========== 全局搜索（头部搜索框 → /search 结果页） ==========
const searchKeyword = ref('')
const headerSearch = ref(null)
function submitSearch() {
  const q = searchKeyword.value.trim()
  if (!q) return
  searchKeyword.value = ''
  headerSearch.value?.blur?.()
  router.push({ name: 'search', query: { q } })
}

// ========== 深色/浅色模式 ==========
const isDark = ref(getTheme() === 'dark')
function onToggleTheme(value) {
  isDark.value = value
  setTheme(value ? 'dark' : 'light')
}

// 启动时从服务端刷新用户信息（兼容旧版本 localStorage 缓存缺少 role 字段的情况）
onMounted(async () => {
  loadRegistryTypes()
  loadLicense()
  try {
    const cfg = await api.get('/api/app-config')
    setAppName(cfg.name)
    appTitle.value = cfg.name
    setAppCompany(cfg.company)
    appCompany.value = getAppCompany()
    setAppLogoUrl(cfg.logo_url || '')
    appLogoUrl.value = getAppLogoUrl()
    setAppVersion(cfg.version)
    appVersion.value = getAppVersion()
    setPasswordMinLength(cfg.password_min_length)
    setFirstDayOfWeek(cfg.first_day_of_week)
  } catch {
    // 沿用缓存/缺省名称
  }
  try {
    const me = await api.get('/api/auth/me')
    Object.assign(currentUser, me)
    userName.value = me.display_name || me.username || '未登录'
    localStorage.setItem('aiformly_user', JSON.stringify(currentUser))
    // 权限快照：me 响应内联（旧版本后端无此字段时兜底拉取）
    if (me.permissions) {
      setPermissions(me.permissions)
    } else {
      await refreshPermissions()
    }
    // 权限就绪后再按需拉角色表（顶栏角色名称）
    await syncRoleLabels()
  } catch {
    // 会话失效时由接口层与路由守卫处理
  }
})

// 菜单按权限快照分段（每个菜单项声明所需权限格子，角色不再决定菜单）：
//   数据类（全员）：数据概览 + 每个启用中的信息类型一个独立菜单项
//   管理类：用户管理 / 权限管理 / 字段管理 / 选项管理
//   授权管理（仅当授权校验启用时进入菜单——disabled 隐藏，授权启停由
//     app.yaml license.file 配置 + 重启控制，docs/license_design.md §5）
//   系统类：类型管理 / 系统管理（系统管理员地板恒有）
const adminMenus = computed(() => [
  can('users', 'view') && { path: '/users', title: '用户管理', icon: () => UsergroupIcon },
  can('perm_admin') && { path: '/permissions', title: '权限管理', icon: () => LockOnIcon },
  can('field_admin') && { path: '/fields', title: '字段管理', icon: () => ViewColumnIcon },
  can('option_admin') && { path: '/options', title: '选项管理', icon: () => CheckCircleIcon },
].filter(Boolean))
const licenseMenus = computed(() =>
  can('license') && licenseLoaded.value && licenseState.value !== 'disabled'
    ? [{ path: '/license', title: '授权管理', icon: () => SecuredIcon }]
    : [],
)
const superMenus = computed(() => [
  can('type_admin') && { path: '/types', title: '类型管理', icon: () => RootListIcon },
  can('system') && { path: '/system', title: '系统管理', icon: () => SettingIcon },
].filter(Boolean))
const menus = computed(() => {
  const common = [
    { path: '/dashboard', title: '数据概览', icon: () => DashboardIcon },
    { path: '/mine', title: '我的填报', icon: () => UserIcon },
  ]
  const typeMenus = registryTypes.value.map((t) => ({
    path: `/registry/${t.id}`,
    title: t.name,
    icon: () => EditIcon,
  }))
  return [...common, ...typeMenus, ...adminMenus.value, ...licenseMenus.value, ...superMenus.value]
})

function onMenuChange(newValue) {
  if (typeof newValue === 'string' && newValue !== route.path) {
    router.push(newValue)
  }
}

function onDropdownClick(data) {
  if (data.value === 'profile') {
    openProfile()
  } else if (data.value === 'logout') {
    // 调用登出接口并跳转登录页
    api
      .logout()
      .then(() => router.push('/login'))
      .catch((err) => MessagePlugin.error(err.message))
  }
}

// ========== 授权横幅（docs/license_design.md §5） ==========
// 琥珀色到期提醒对有续期上传权（license.admin）的用户可见——他们能行动，
// 才需要提醒；其余用户无操作入口不制造噪音。过期只读红横幅向全体用户
// 广播——他们需要知道为什么填报按钮不可用。
const licState = licenseState
const licInfo = licenseInfo
const licAdminWarn = computed(() => {
  if (!can('license')) return null
  if (licState.value === 'grace') {
    // 剩余宽限期天数按 grace_until 计算（days_left 相对到期日已为负）
    const graceMs = new Date(licInfo.value.grace_until || 0).getTime() - Date.now()
    const days = Math.max(Math.ceil(graceMs / 86400000), 0)
    return `系统授权已过期，宽限期至 ${fmtDateOnly(licInfo.value.grace_until)}（剩余 ${days} 天），期满后系统将进入只读模式。请尽快在"授权管理"中续期`
  }
  if (licState.value === 'valid' && licInfo.value.days_left <= licInfo.value.warn_days) {
    return `系统授权将于 ${fmtDateOnly(licInfo.value.expires)} 到期（剩余 ${licInfo.value.days_left} 天），请尽快在"授权管理"中续期`
  }
  return null
})
const licReadonlyMsg = computed(() =>
  licState.value === 'expired'
    ? '系统授权已过期，当前为只读模式：可查看与导出数据，暂不能填报。请联系系统管理员续期授权'
    : null,
)

// ========== 个人信息弹窗 ==========
const profileForm = reactive({ display_name: '', email: '', phone: '' })
const pwdForm = reactive({ old_password: '', new_password: '', confirm_password: '' })
const profileSaving = ref(false)
const profileFormRef = ref(null)
const pwdFormRef = ref(null)

// email/phone 允许为空，填了必须合法（手机号正则与服务端一致）
const EMAIL_RE = /^[\w.+-]+@[\w-]+(\.[\w-]+)+$/

const profileRules = {
  display_name: [{ required: true, message: '请输入姓名', trigger: 'blur' }],
  phone: [
    { required: true, message: '请输入手机号', trigger: 'blur' },
    { pattern: PHONE_RE, message: '手机号格式不正确（1 开头的 11 位数字）', trigger: 'blur' },
  ],
  email: [
    { validator: (v) => !v || EMAIL_RE.test(v), message: '邮箱格式不正确', trigger: 'blur' },
  ],
}

const pwdRules = {
  old_password: [{ required: true, message: '请输入旧密码', trigger: 'blur' }],
  new_password: [
    { required: true, message: '请输入新密码', trigger: 'blur' },
    {
      // validator 返回 {result, message}：文案校验时求值（TDesign 不支持
      // 函数型 message，函数会被原样渲染成提示文案）
      validator: (v) => ({
        result: !v || v.length >= getPasswordMinLength(),
        message: `新密码长度至少 ${getPasswordMinLength()} 位`,
      }),
      trigger: 'blur',
    },
  ],
  confirm_password: [
    { required: true, message: '请再次输入新密码', trigger: 'blur' },
    {
      // 确认密码需与新密码一致
      validator: (v) => !v || v === pwdForm.new_password,
      message: '两次输入的新密码不一致',
      trigger: 'blur',
    },
  ],
}

async function openProfile() {
  profileVisible.value = true
  pwdForm.old_password = ''
  pwdForm.new_password = ''
  pwdForm.confirm_password = ''
  profileFormRef.value?.clearValidate?.()
  pwdFormRef.value?.clearValidate?.()
  try {
    const me = await api.get('/api/auth/me')
    profileForm.display_name = me.display_name || ''
    profileForm.email = me.email || ''
    profileForm.phone = me.phone || ''
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

async function saveProfile() {
  // 提交前统一走表单校验
  if ((await profileFormRef.value.validate()) !== true) return
  profileSaving.value = true
  try {
    await api.put('/api/me', {
      display_name: profileForm.display_name,
      email: profileForm.email,
      phone: profileForm.phone,
    })
    // 同步本地缓存的姓名
    currentUser.display_name = profileForm.display_name
    userName.value = profileForm.display_name || currentUser.username
    localStorage.setItem('aiformly_user', JSON.stringify(currentUser))
    MessagePlugin.success('个人信息已保存')
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    profileSaving.value = false
  }
}

async function changePassword() {
  // 提交前统一走表单校验（含确认密码一致性）
  if ((await pwdFormRef.value.validate()) !== true) return
  profileSaving.value = true
  try {
    await api.put('/api/me/password', {
      old_password: pwdForm.old_password,
      new_password: pwdForm.new_password,
    })
    pwdForm.old_password = ''
    pwdForm.new_password = ''
    pwdForm.confirm_password = ''
    MessagePlugin.success('密码修改成功')
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    profileSaving.value = false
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
            <img
              v-if="appLogoUrl"
              class="logo-img"
              :src="appLogoUrl"
              :alt="appTitle"
            />
            <span class="logo-title">{{ appTitle }}</span>
          </div>
        </template>
        <template #operations>
          <div class="header-operations">
            <t-input
              ref="headerSearch"
              v-model="searchKeyword"
              class="header-search"
              clearable
              placeholder="全局搜索"
              @enter="submitSearch"
            >
              <template #prefixIcon>
                <SearchIcon />
              </template>
            </t-input>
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
            <t-switch
              class="theme-switch"
              :value="isDark"
              size="large"
              :label="['深色', '浅色']"
              @change="onToggleTheme"
            >
              <template #icon>
                <MoonIcon v-if="!isDark" />
                <SunnyIcon v-else />
              </template>
            </t-switch>
          </div>
        </template>
      </t-head-menu>
    </t-header>
    <t-dialog
      v-model:visible="profileVisible"
      header="修改个人信息"
      mode="modal"
      :footer="false"
      width="480px"
    >
      <t-form
        ref="profileFormRef"
        :data="profileForm"
        :rules="profileRules"
        label-width="90px"
        @submit.prevent
      >
        <t-form-item label="姓名" name="display_name" required-mark>
          <t-input v-model="profileForm.display_name" placeholder="显示姓名" />
        </t-form-item>
        <t-form-item label="邮箱" name="email">
          <t-input v-model="profileForm.email" placeholder="选填" />
        </t-form-item>
        <t-form-item label="手机号" name="phone" required-mark>
          <t-input v-model="profileForm.phone" placeholder="1 开头的 11 位数字" />
        </t-form-item>
        <t-form-item label-width="0">
          <t-button theme="primary" :loading="profileSaving" @click="saveProfile">
            保存个人信息
          </t-button>
        </t-form-item>
      </t-form>
      <t-divider>修改密码</t-divider>
      <t-form
        ref="pwdFormRef"
        :data="pwdForm"
        :rules="pwdRules"
        label-width="90px"
        @submit.prevent
      >
        <t-form-item label="旧密码" name="old_password" required-mark>
          <t-input v-model="pwdForm.old_password" type="password" placeholder="当前密码" />
        </t-form-item>
        <t-form-item label="新密码" name="new_password" required-mark>
          <t-input v-model="pwdForm.new_password" type="password" :placeholder="`至少 ${getPasswordMinLength()} 位`" />
        </t-form-item>
        <t-form-item label="确认密码" name="confirm_password" required-mark>
          <t-input v-model="pwdForm.confirm_password" type="password" placeholder="再次输入新密码" />
        </t-form-item>
        <t-form-item label-width="0">
          <t-button theme="warning" :loading="profileSaving" @click="changePassword">
            修改密码
          </t-button>
        </t-form-item>
      </t-form>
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
          <t-alert
            v-if="licReadonlyMsg"
            theme="error"
            class="license-banner"
            :message="licReadonlyMsg"
          />
          <t-alert
            v-else-if="licAdminWarn"
            theme="warning"
            class="license-banner"
            :message="licAdminWarn"
          />
          <router-view />
        </t-content>
        <t-footer class="page-footer">
          Copyright © {{ year }}{{ companySuffix }} All Rights
          Reserved<template v-if="appVersion"> · {{ appVersion }}</template>
        </t-footer>
      </t-layout>
    </t-layout>
  </t-layout>
</template>

<style scoped>
.basic-layout {
  height: 100vh;
  /* 宽度必须是确定值：宽度为 auto 时 flex line 会被内容 max-content 撑开，
     子项 min-width:0 的收缩链失效，导致整页横向滚动 */
  width: 100%;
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
  font-size: var(--td-font-size-headline-small);
  font-weight: 600;
  color: var(--td-brand-color);
}

.logo-img {
  /* 部署 Logo 宽高比不限：高/宽双向封顶 + contain 保形（宽词标按宽封顶、
     高徽标按高封顶），不压缩不裁切；不可透明格式的白底问题见 app.yaml 注释 */
  max-height: 32px;
  max-width: 160px;
  object-fit: contain;
  margin-right: var(--td-comp-margin-s);
}

.header-operations {
  display: flex;
  align-items: center;
  gap: var(--td-comp-margin-l);
}

.header-search {
  width: 200px;
}

.theme-switch {
  --td-switch-checked-color: var(--td-warning-color-6);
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
  min-width: 0; /* flex 子项默认 min-width:auto，会被宽表格撑开导致整页横向滚动 */
  background: var(--td-bg-color-page);
}

/* 嵌套的 t-layout 是外层 row flex（aside + main-column 兄弟结构）的主轴子项，
   min-width:auto 会被子内容（宽表格）撑开，必须置 0 才能让表格在内部滚动 */
.main-column {
  min-width: 0;
}

/* 授权横幅与页面内容之间的间距 */
.license-banner {
  margin-bottom: var(--td-comp-margin-xxl);
}

.page-footer {
  text-align: center;
  color: var(--td-text-color-placeholder);
  font-size: var(--td-font-size-body-small);
  border-top: 1px solid var(--td-component-stroke);
  background: var(--td-bg-color-container);
}
</style>

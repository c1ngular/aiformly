<script setup>
import { onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { UserIcon, LockOnIcon } from 'tdesign-icons-vue-next'
import api, { getAppName, setAppName, getAppLogoUrl, setAppLogoUrl } from '../api/client'

const router = useRouter()

// 系统名称：优先缓存；挂载时尝试刷新（首次部署/改名后即时生效）
const appTitle = ref(getAppName())
// 品牌 Logo：配置 logo_file 后展示于名称上方，留空仅显示名称；
// 未登录环境下 app-config 401 也无妨，沿用缓存（登录后即刷新）
const appLogoUrl = ref(getAppLogoUrl())
onMounted(async () => {
  try {
    const res = await fetch('/api/app-config', { credentials: 'same-origin' })
    if (res.ok) {
      const cfg = await res.json()
      if (cfg.name) {
        setAppName(cfg.name)
        appTitle.value = cfg.name
      }
      setAppLogoUrl(cfg.logo_url || '')
      appLogoUrl.value = getAppLogoUrl()
    }
  } catch {
    // 未登录环境下 401 也无妨，沿用缓存/缺省名称
  }
})

const formData = reactive({
  username: '',
  password: '',
})
const formRef = ref(null)
const loading = ref(false)

// 表单校验规则
const rules = {
  username: [{ required: true, message: '请输入用户名', trigger: 'blur' }],
  password: [{ required: true, message: '请输入密码', trigger: 'blur' }],
}

// 提交登录
async function onSubmit({ validateResult }) {
  if (validateResult !== true) return
  loading.value = true
  try {
    await api.login(formData.username, formData.password)
    router.push('/dashboard')
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div class="login-page">
    <t-card class="login-card" hover-shadow>
      <img
        v-if="appLogoUrl"
        class="login-logo"
        :src="appLogoUrl"
        :alt="appTitle"
      />
      <h2 class="login-title">{{ appTitle }}</h2>
      <t-form
        ref="formRef"
        :data="formData"
        :rules="rules"
        label-width="0"
        @submit="onSubmit"
      >
        <t-form-item name="username">
          <t-input
            v-model="formData.username"
            clearable
            placeholder="用户名"
            size="large"
          >
            <template #prefix-icon>
              <UserIcon />
            </template>
          </t-input>
        </t-form-item>
        <t-form-item name="password">
          <t-input
            v-model="formData.password"
            type="password"
            placeholder="密码"
            size="large"
          >
            <template #prefix-icon>
              <LockOnIcon />
            </template>
          </t-input>
        </t-form-item>
        <t-form-item>
          <t-button
            theme="primary"
            type="submit"
            size="large"
            block
            :loading="loading"
          >
            登录
          </t-button>
        </t-form-item>
      </t-form>
    </t-card>
  </div>
</template>

<style scoped>
.login-page {
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  /* 品牌色光晕背景：亮/暗主题自动跟随（brand-color-1 为主题最浅品牌色阶） */
  background:
    radial-gradient(900px 480px at 15% 0%, var(--td-brand-color-1) 0%, transparent 62%),
    radial-gradient(800px 440px at 88% 100%, var(--td-brand-color-1) 0%, transparent 58%),
    var(--td-bg-color-page);
}

.login-card {
  width: 400px;
}

.login-logo {
  /* 登录页 Logo 宽高比不限：高/宽双向封顶 + contain 保形，居中展示于名称上方 */
  display: block;
  margin: 0 auto var(--td-comp-margin-s);
  max-height: 56px;
  max-width: 240px;
  object-fit: contain;
}

.login-title {
  /* 副标题移除后由标题自身提供与表单的间距 */
  margin: 0 0 var(--td-comp-margin-xxl);
  text-align: center;
  font-size: var(--td-font-size-headline-medium);
  font-weight: 600;
  color: var(--td-text-color-primary);
}
</style>

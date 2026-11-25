<script setup>
import { reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { UserIcon, LockOnIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'

const router = useRouter()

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
      <h2 class="login-title">舆情值班登记管理系统</h2>
      <p class="login-subtitle">请登录后继续使用</p>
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
  background: var(--td-bg-color-page);
}

.login-card {
  width: 400px;
}

.login-title {
  margin: 0 0 var(--td-comp-margin-s);
  text-align: center;
  font-size: var(--td-font-size-headline-medium);
  font-weight: 600;
  color: var(--td-text-color-primary);
}

.login-subtitle {
  margin: 0 0 var(--td-comp-margin-xxl);
  text-align: center;
  font-size: var(--td-font-size-body-medium);
  color: var(--td-text-color-secondary);
}
</style>

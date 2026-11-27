<script setup>
// 运行配置（在线可调）：运行时设置，超级管理员在线调整，无需重启。
// 当前仅含登记数据可见性：all = 登录用户可查看全部登记记录；own = 普通用户仅限本人记录。
// 仅影响查看/导出范围；编辑/删除始终仅限本人或管理员。
import { onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import api from '../../api/client'

const loading = ref(false)
const saving = ref(false)
const visibility = ref('all')

const options = [
  {
    value: 'all',
    label: '全部可见（缺省）',
    desc: '所有登录用户可查看全部登记记录，并按可见范围导出 Excel。',
  },
  {
    value: 'own',
    label: '仅本人记录',
    desc: '普通用户仅可查看/导出本人创建的记录；管理员不受限，仍可按创建者筛选。',
  },
]

async function load() {
  loading.value = true
  try {
    const data = await api.get('/api/settings')
    visibility.value = data.entries_visibility === 'own' ? 'own' : 'all'
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    loading.value = false
  }
}

async function save() {
  saving.value = true
  try {
    const data = await api.put('/api/settings', { entries_visibility: visibility.value })
    visibility.value = data.entries_visibility
    MessagePlugin.success('已保存，对所有用户即时生效')
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <div v-loading="loading" class="tab-body">
    <t-alert theme="info" :close="false">
      控制普通用户的登记数据查看与导出范围，保存后即时生效（无需重启）。
      编辑/删除权限不受此设置影响：始终仅限本人记录或管理员。
    </t-alert>

    <t-card :bordered="false" hover-shadow title="登记数据可见性">
      <t-radio-group v-model="visibility" :disabled="loading || saving" class="radio-list">
        <t-radio v-for="opt in options" :key="opt.value" :value="opt.value" block>
          <div class="opt">
            <div class="opt-label">{{ opt.label }}</div>
            <div class="opt-desc">{{ opt.desc }}</div>
          </div>
        </t-radio>
      </t-radio-group>
      <template #footer>
        <t-button theme="primary" :loading="saving" :disabled="loading" @click="save">
          保存
        </t-button>
      </template>
    </t-card>
  </div>
</template>

<style scoped>
.tab-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding-top: 8px;
}
.radio-list {
  display: flex;
  flex-direction: column;
  /* TDesign radio-group 默认 align-items:center，改纵向布局后需显式靠左 */
  align-items: flex-start;
  gap: 12px;
}
.radio-list :deep(.t-radio) {
  width: 100%;
}
.opt-label {
  font-weight: 500;
}
.opt-desc {
  font-size: 12px;
  color: var(--td-text-color-secondary);
}
</style>

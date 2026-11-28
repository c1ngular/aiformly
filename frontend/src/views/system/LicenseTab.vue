<script setup>
// 授权管理：license 状态展示 + 续期上传（独立菜单项，管理员及以上可见可操作）。
// 上传成功即时生效（服务端落盘+内存切换），横幅与只读态同步解除，无需重启。
import { computed, onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import api from '../../api/client'
import { applyLicense, licenseInfo, licenseState, loadLicense } from '../../api/license'

const STATE_META = {
  disabled: { label: '未启用', theme: 'default', desc: '未配置 license.file，授权校验未启用' },
  valid: { label: '有效', theme: 'success', desc: '授权有效，全部功能可用' },
  grace: { label: '宽限期', theme: 'warning', desc: '授权已过期，宽限期内仍可正常使用，期满后进入只读模式' },
  expired: { label: '已过期（只读）', theme: 'danger', desc: '授权已过期且宽限期已满，系统为只读模式：可查看与导出数据，暂不能填报' },
}

const uploading = ref(false)
const fileInput = ref(null)

const licState = licenseState
const licInfo = licenseInfo
const meta = computed(() => STATE_META[licState.value] || STATE_META.disabled)
const hasLicense = computed(() => licState.value !== 'disabled' && licInfo.value.license_id !== undefined)

function fmtDate(v) {
  if (!v) return '—'
  const d = new Date(v)
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleDateString('zh-CN')
}

function pickFile() {
  fileInput.value?.click()
}

async function onFileChange(e) {
  const file = e.target.files?.[0]
  e.target.value = '' // 允许重复选择同一文件
  if (!file) return
  uploading.value = true
  try {
    const fd = new FormData()
    fd.append('file', file)
    const data = await api.upload('/api/license', fd)
    applyLicense(data)
    MessagePlugin.success(`授权已更新，当前状态：${STATE_META[data.state]?.label || data.state}`)
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    uploading.value = false
  }
}

onMounted(() => loadLicense(true))
</script>

<template>
  <t-card :bordered="false" hover-shadow title="授权管理">
    <t-space direction="vertical" size="large" style="width: 100%">
      <t-alert :theme="meta.theme === 'default' ? 'info' : meta.theme" :message="meta.desc" />

      <t-descriptions v-if="hasLicense" :column="2" bordered size="medium">
        <t-descriptions-item label="状态">
          <t-tag :theme="meta.theme" variant="light">{{ meta.label }}</t-tag>
        </t-descriptions-item>
        <t-descriptions-item label="授权编号">{{ licInfo.license_id }}</t-descriptions-item>
        <t-descriptions-item label="被授权方">{{ licInfo.licensee || '—' }}</t-descriptions-item>
        <t-descriptions-item label="档位">
          {{ licInfo.tier || '—'
          }}<template v-if="licInfo.seats > 0">（{{ licInfo.seats }} 用户）</template>
        </t-descriptions-item>
        <t-descriptions-item label="到期时间">{{ fmtDate(licInfo.expires) }}</t-descriptions-item>
        <t-descriptions-item label="剩余天数">
          <template v-if="licInfo.days_left >= 0">{{ licInfo.days_left }} 天</template>
          <template v-else>已过期 {{ -licInfo.days_left }} 天</template>
        </t-descriptions-item>
        <t-descriptions-item v-if="licInfo.grace_until" label="宽限期截止">
          {{ fmtDate(licInfo.grace_until) }}
        </t-descriptions-item>
      </t-descriptions>

      <t-space>
        <t-button theme="primary" :loading="uploading" @click="pickFile">上传新授权文件</t-button>
        <input
          ref="fileInput"
          type="file"
          accept=".json,application/json"
          style="display: none"
          @change="onFileChange"
        />
        <span class="license-tip">选择签发方提供的 license.json；上传后立即生效，无需重启</span>
      </t-space>
    </t-space>
  </t-card>
</template>

<style scoped>
.license-tip {
  font-size: var(--td-font-size-body-small);
  color: var(--td-text-color-secondary);
}
</style>

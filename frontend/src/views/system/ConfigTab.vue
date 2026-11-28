<script setup>
// 运行配置快照：只读展示脱敏后的当前运行参数（修改需改 app.yaml 并重启）。
// collapsed prop：在「系统状态」页签中与状态快照合并展示时默认折叠，独立使用时默认全展开。
import { onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import api from '../../api/client'

defineProps({
  collapsed: { type: Boolean, default: false },
})

const loading = ref(false)
const config = ref(null)

// 分组定义：每组 title + 展示项（label -> 取值函数）
const groups = [
  {
    title: '应用',
    items: (c) => [
      { label: '应用版本', value: c.version || '-' },
      { label: '公司名称', value: c.company || '-' },
      {
        label: '界面主题',
        value: c.theme || '内置默认',
      },
      { label: '数据库结构', value: c.database.schema_version || '-' },
      {
        label: '信息数据可见性',
        value: c.entries_visibility === 'own' ? '仅本人记录' : '全部可见',
      },
    ],
  },
  {
    title: '会话',
    items: (c) => [
      { label: '滑动超时', value: c.session.sliding_timeout },
      { label: '绝对超时', value: c.session.absolute_timeout },
      { label: '安全 Cookie (Secure)', value: c.session.secure_cookie },
    ],
  },
  {
    title: '审计日志',
    items: (c) => [
      { label: '启用', value: c.audit.enabled },
      { label: '记录数据变更', value: c.audit.record_data_change },
      { label: '记录登录事件', value: c.audit.record_login },
    ],
  },
  {
    title: '数据库备份',
    items: (c) => [
      { label: '启用', value: c.backup.enabled },
      { label: '备份间隔', value: c.backup.interval },
      { label: '保留天数', value: c.backup.retention_days },
      { label: '加密', value: c.backup.encrypt },
      { label: '备份目录', value: c.backup.directory },
    ],
  },
  {
    title: '数据库',
    items: (c) => [
      { label: '驱动', value: c.database.driver },
      { label: '库文件路径', value: c.database.path },
      { label: 'Journal 模式', value: c.database.journal_mode || '-' },
    ],
  },
  {
    title: '安全',
    items: (c) => [
      { label: '密码哈希算法', value: c.security.password_hash_algorithm },
      { label: '登录最大失败次数', value: c.security.max_login_attempts },
      { label: '锁定时长', value: c.security.lockout_duration },
    ],
  },
  {
    title: '请求限制',
    items: (c) => [
      {
        label: '请求体上限',
        value: c.limits?.max_request_body_size
          ? `${(c.limits.max_request_body_size / 1024 / 1024).toFixed(1)} MB`
          : '-',
      },
    ],
  },
  {
    title: 'TLS',
    items: (c) => [
      { label: '启用', value: c.tls.enabled },
      { label: '证书已配置', value: c.tls.cert_set },
      { label: '私钥已配置', value: c.tls.key_set },
      { label: '最低版本', value: c.tls.min_version || '-' },
    ],
  },
]

async function load() {
  loading.value = true
  try {
    config.value = await api.get('/api/system/config')
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<template>
  <div v-loading="loading" class="tab-body">
    <t-alert theme="info" :close="false">
      以下为当前运行配置（只读，敏感项已脱敏）。如需修改请编辑 config/app.yaml 后重启服务。
    </t-alert>

    <t-collapse v-if="config" :default-value="collapsed ? [] : groups.map((_, i) => String(i))">
      <t-collapse-panel v-for="(g, i) in groups" :key="i" :value="String(i)" :header="g.title">
        <t-descriptions :column="2" size="small" bordered>
          <t-descriptions-item v-for="item in g.items(config)" :key="item.label" :label="item.label">
            <t-tag
              v-if="typeof item.value === 'boolean'"
              :theme="item.value ? 'success' : 'default'"
              size="small"
              variant="light"
            >
              {{ item.value ? '是' : '否' }}
            </t-tag>
            <span v-else>{{ item.value }}</span>
          </t-descriptions-item>
        </t-descriptions>
      </t-collapse-panel>
    </t-collapse>
  </div>
</template>

<style scoped>
.tab-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding-top: 8px;
}
</style>

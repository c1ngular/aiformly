<script setup>
// 维护页签：应用数据层维护动作（systemadmin）。
// 统一规则：参数服务端钳制；破坏性动作确认弹窗；随结果写审计。
import { reactive, ref } from 'vue'
import { MessagePlugin, DialogPlugin } from 'tdesign-vue-next'
import api from '../../api/client'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../../api/license'
import { fmtBytes } from '../../utils/format'

// 各动作状态：loading + 最近一次结果
const results = reactive({
  check: null,
  checkpoint: null,
  purgeOrphans: null,
  purgeAudit: null,
  vacuum: null,
  rebuildSearch: null,
})
const busy = ref('')

// 表单参数
const orphanHours = ref(24)
const auditDays = ref(365)

async function run(name, fn) {
  if (busy.value) return
  busy.value = name
  try {
    results[name] = await fn()
    MessagePlugin.success('执行完成')
  } catch (e) {
    results[name] = { error: e.message }
    MessagePlugin.error(e.message)
  } finally {
    busy.value = ''
  }
}

async function dbCheck() {
  await run('check', () => api.get('/api/maintenance/db/check'))
}
async function walCheckpoint() {
  if (blockIfReadonly()) return
  await run('checkpoint', () => api.post('/api/maintenance/db/wal-checkpoint'))
}
async function purgeOrphans() {
  if (blockIfReadonly()) return
  await run('purgeOrphans', () =>
    api.post('/api/maintenance/uploads/purge-orphans', {
      older_than_hours: Number(orphanHours.value) || 24,
    }),
  )
}
async function purgeAudit() {
  if (blockIfReadonly()) return
  await run('purgeAudit', () =>
    api.post('/api/maintenance/audit-logs/purge', {
      older_than_days: Number(auditDays.value) || 365,
    }),
  )
}
async function vacuum() {
  if (blockIfReadonly()) return
  await run('vacuum', () => api.post('/api/maintenance/db/vacuum'))
}
async function rebuildSearch() {
  if (blockIfReadonly()) return
  await run('rebuildSearch', () => api.post('/api/maintenance/search/rebuild'))
}

// 破坏性动作确认弹窗
const confirm = ref(null)
function askConfirm(action) {
  if (blockIfReadonly()) return
  const texts = {
    purgeOrphans: {
      header: '确认清扫孤儿上传？',
      body: `将删除 ${Number(orphanHours.value) || 24} 小时前上传、且未被任何记录引用的文件（行 + 磁盘文件）。此操作不可恢复。`,
    },
    purgeAudit: {
      header: '确认清理审计日志？',
      body: `将永久删除 ${Number(auditDays.value) || 365} 天前的审计日志。清理动作本身会记录在审计中。`,
    },
    vacuum: {
      header: '确认执行 VACUUM？',
      body: '将重整数据库文件并回收空间，执行期间短暂锁库（并发写入会失败）。建议低峰期执行。',
    },
    rebuildSearch: {
      header: '确认重建搜索索引？',
      body: '将按当前字段/选项定义全量重建全局搜索索引（分批事务执行）。索引异常（搜索结果缺失/过期）时可执行。',
    },
  }
  const t = texts[action]
  if (!t) return
  confirm.value = DialogPlugin.confirm({
    header: t.header,
    body: t.body,
    confirmBtn: { content: '确认执行', theme: action === 'rebuildSearch' ? 'primary' : 'danger' },
    cancelBtn: '取消',
    // TDesign DialogPlugin 的 onConfirm 上下文不提供 close 函数（直接解构
    // 会抛 close is not a function）；关闭对话框须调用插件实例的 destroy()
    onConfirm: () => {
      confirm.value?.destroy()
      if (action === 'purgeOrphans') purgeOrphans()
      else if (action === 'purgeAudit') purgeAudit()
      else if (action === 'vacuum') vacuum()
      else if (action === 'rebuildSearch') rebuildSearch()
    },
  })
}
</script>

<template>
  <div class="maint-body">
    <t-alert theme="info" :close-btn="false">
      应用数据层维护动作（每次执行均记录审计）。主机层维护（磁盘加密、日志上限、服务重启）请在服务器上操作。
    </t-alert>

    <div class="grid">
      <t-card class="card" hover-shadow :bordered="true">
        <template #header>数据库完整性检查</template>
        <p class="desc">只读诊断：integrity_check + 外键一致性 + 库/WAL 大小 + 可回收空间。随时可安全执行。</p>
        <t-button :loading="busy === 'check'" @click="dbCheck">执行检查</t-button>
        <div v-if="results.check" class="result">
          <template v-if="results.check.error">
            <t-tag theme="danger" variant="light">失败：{{ results.check.error }}</t-tag>
          </template>
          <template v-else>
            <t-tag :theme="results.check.healthy ? 'success' : 'danger'" variant="light">
              {{ results.check.healthy ? '数据库健康' : '发现异常' }}
            </t-tag>
            <div class="rows">
              <div>库大小：{{ fmtBytes(results.check.db_size) }} · WAL：{{ fmtBytes(results.check.wal_size) }}</div>
              <div>可回收空间：{{ fmtBytes(results.check.reclaimable_bytes) }}（可执行 VACUUM 回收）</div>
              <div>外键违规：{{ results.check.fk_violations }}</div>
              <div v-for="issue in results.check.fk_issues_sample" :key="issue" class="issue">{{ issue }}</div>
            </div>
          </template>
        </div>
      </t-card>

      <t-card class="card" hover-shadow :bordered="true">
        <template #header>WAL Checkpoint</template>
        <p class="desc">截断 WAL 文件，防止 -wal 持续膨胀。安全、可随时执行。</p>
        <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
          <t-button :loading="busy === 'checkpoint'" :disabled="licenseReadonly" @click="walCheckpoint">执行 Checkpoint</t-button>
        </t-tooltip>
        <div v-if="results.checkpoint" class="result">
          <template v-if="results.checkpoint.error">
            <t-tag theme="danger" variant="light">失败：{{ results.checkpoint.error }}</t-tag>
          </template>
          <template v-else>
            <div class="rows">
              <div>WAL：{{ fmtBytes(results.checkpoint.wal_size_before) }} → {{ fmtBytes(results.checkpoint.wal_size_after) }}</div>
              <div v-if="results.checkpoint.busy">有未合并的并发读写（busy=1），稍后可重试</div>
            </div>
          </template>
        </div>
      </t-card>

      <t-card class="card" hover-shadow :bordered="true">
        <template #header>孤儿上传清扫</template>
        <p class="desc">
          删除上传后从未随记录保存的草稿文件（行 + 磁盘文件）。仅处理指定小时数之前的记录，保护进行中的表单。
        </p>
        <div class="param">
          清理
          <t-input-number v-model="orphanHours" :min="1" :max="8760" theme="column" style="width: 110px" />
          小时前的孤儿
        </div>
        <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
          <t-button :loading="busy === 'purgeOrphans'" theme="warning" :disabled="licenseReadonly" @click="askConfirm('purgeOrphans')">
            清扫孤儿
          </t-button>
        </t-tooltip>
        <div v-if="results.purgeOrphans" class="result">
          <template v-if="results.purgeOrphans.error">
            <t-tag theme="danger" variant="light">失败：{{ results.purgeOrphans.error }}</t-tag>
          </template>
          <template v-else>
            <div class="rows">清理 {{ results.purgeOrphans.purged }} 个文件，回收 {{ fmtBytes(results.purgeOrphans.reclaimed_bytes) }}</div>
          </template>
        </div>
      </t-card>

      <t-card class="card" hover-shadow :bordered="true">
        <template #header>审计日志清理</template>
        <p class="desc">审计日志是唯一无限增长的表。按龄清理历史记录；清理动作本身会写入审计。</p>
        <div class="param">
          清理
          <t-input-number v-model="auditDays" :min="30" :max="36500" theme="column" style="width: 130px" />
          天前的记录
        </div>
        <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
          <t-button :loading="busy === 'purgeAudit'" theme="danger" variant="outline" :disabled="licenseReadonly" @click="askConfirm('purgeAudit')">
            清理审计日志
          </t-button>
        </t-tooltip>
        <div v-if="results.purgeAudit" class="result">
          <template v-if="results.purgeAudit.error">
            <t-tag theme="danger" variant="light">失败：{{ results.purgeAudit.error }}</t-tag>
          </template>
          <template v-else>
            <div class="rows">清理 {{ results.purgeAudit.purged }} 条审计记录</div>
          </template>
        </div>
      </t-card>

      <t-card class="card" hover-shadow :bordered="true">
        <template #header>VACUUM 空间回收</template>
        <p class="desc">重整数据库文件、回收删除产生的空洞。执行期间短暂锁库，建议低峰执行。</p>
        <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
          <t-button :loading="busy === 'vacuum'" theme="danger" variant="outline" :disabled="licenseReadonly" @click="askConfirm('vacuum')">
            执行 VACUUM
          </t-button>
        </t-tooltip>
        <div v-if="results.vacuum" class="result">
          <template v-if="results.vacuum.error">
            <t-tag theme="danger" variant="light">失败：{{ results.vacuum.error }}</t-tag>
          </template>
          <template v-else>
            <div class="rows">
              库文件：{{ fmtBytes(results.vacuum.size_before) }} → {{ fmtBytes(results.vacuum.size_after) }}
              （回收 {{ fmtBytes(Math.max(0, results.vacuum.size_before - results.vacuum.size_after)) }}）
            </div>
          </template>
        </div>
      </t-card>
      <t-card class="card" hover-shadow :bordered="true">
        <template #header>重建搜索索引</template>
        <p class="desc">按当前字段/选项定义全量重建全局搜索的 FTS 索引。索引漂移（搜索结果缺失或过期）时的兜底动作。</p>
        <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
          <t-button :loading="busy === 'rebuildSearch'" variant="outline" :disabled="licenseReadonly" @click="askConfirm('rebuildSearch')">
            重建索引
          </t-button>
        </t-tooltip>
        <div v-if="results.rebuildSearch" class="result">
          <template v-if="results.rebuildSearch.error">
            <t-tag theme="danger" variant="light">失败：{{ results.rebuildSearch.error }}</t-tag>
          </template>
          <template v-else>
            <div class="rows">已重建 {{ results.rebuildSearch.indexed }} 条记录的索引</div>
          </template>
        </div>
      </t-card>
    </div>
  </div>
</template>

<style scoped>
.maint-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding-top: 8px;
}
.grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 16px;
}
@media (max-width: 900px) {
  .grid {
    grid-template-columns: 1fr;
  }
}
.desc {
  margin: 0 0 12px;
  font-size: var(--td-font-size-body-small);
  color: var(--td-text-color-secondary);
  min-height: 40px;
}
.param {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
  font-size: var(--td-font-size-body-small);
}
.result {
  margin-top: 12px;
  font-size: var(--td-font-size-body-small);
}
.rows {
  margin-top: 8px;
  display: flex;
  flex-direction: column;
  gap: 4px;
  color: var(--td-text-color-secondary);
}
.issue {
  font-family: var(--td-font-family-monospace, monospace);
}
</style>

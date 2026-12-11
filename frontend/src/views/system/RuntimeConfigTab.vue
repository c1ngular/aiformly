<script setup>
// 运行配置（在线可调、即时生效）：settings 表驱动，systemadmin 经 PUT /api/settings 修改。
// 与「系统状态」页签的只读 app.yaml 快照互补：改 yaml 需重启，本页改动即时生效。
// 周起始日保存后同步更新 client.js 内存值，日期选择器无需刷新页面。
import { onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import api, { setFirstDayOfWeek } from '../../api/client'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../../api/license'

const loading = ref(false)
const saving = ref(false)
const defaults = ref({})
const formRef = ref(null)

// 校验规则：备份两项可为空（null = 恢复默认），填了必须是范围内的整数；
// 周起始日是固定二选一 radio，无需规则
const rules = {
  backup_retention_days: [
    {
      validator: (v) => v == null || (Number.isInteger(v) && v >= 1 && v <= 3650),
      message: '保留天数须为 1-3650 的整数，或清空恢复默认',
      trigger: 'change',
    },
  ],
  backup_interval_hours: [
    {
      validator: (v) => v == null || (Number.isInteger(v) && v >= 1 && v <= 8760),
      message: '备份间隔须为 1-8760 的整数，或清空恢复默认',
      trigger: 'change',
    },
  ],
}

// 表单状态：firstDayOfWeek 固定 0|1；备份两项为 null 时表示恢复默认
const firstDayOfWeek = ref(1)
const backupRetentionDays = ref(null)
const backupIntervalHours = ref(null)

async function load() {
  loading.value = true
  try {
    const s = await api.get('/api/settings')
    firstDayOfWeek.value = s.first_day_of_week
    backupRetentionDays.value = s.backup_retention_days
    backupIntervalHours.value = s.backup_interval_hours
    defaults.value = s.defaults || {}
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    loading.value = false
  }
}

async function save() {
  if (blockIfReadonly()) return
  // 提交前统一走表单校验（与全站表单风格一致；数字越界即时拦截，
  // t-input-number 的 min/max 只在步进/失焦时钳制）
  if ((await formRef.value.validate()) !== true) return
  saving.value = true
  try {
    const body = { first_day_of_week: firstDayOfWeek.value }
    // 清空 = 恢复默认（PUT 传 null）；有值 = 显式设置
    if (backupRetentionDays.value == null) {
      body.backup_retention_days = null
    } else {
      body.backup_retention_days = backupRetentionDays.value
    }
    if (backupIntervalHours.value == null) {
      body.backup_interval_hours = null
    } else {
      body.backup_interval_hours = backupIntervalHours.value
    }
    const s = await api.put('/api/settings', body)
    firstDayOfWeek.value = s.first_day_of_week
    backupRetentionDays.value = s.backup_retention_days
    backupIntervalHours.value = s.backup_interval_hours
    defaults.value = s.defaults || {}
    setFirstDayOfWeek(s.first_day_of_week)
    MessagePlugin.success('运行配置已保存，即时生效')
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
    <t-alert theme="info" :close-btn="false">
      以下配置在线修改、即时生效，无需重启服务；改动会记入审计日志。
      需要重启生效的静态配置（安全基线、备份开关等）见「系统状态」页签。
    </t-alert>

    <!-- 两个卡片共用一个表单实例：保存前统一校验 -->
    <t-form ref="formRef" :rules="rules" label-width="140">
      <t-card title="界面" :bordered="true">
        <t-form-item label="周起始日" name="first_day_of_week">
          <t-radio-group v-model="firstDayOfWeek">
            <t-radio-button :value="1">周一</t-radio-button>
            <t-radio-button :value="0">周日</t-radio-button>
          </t-radio-group>
          <span class="hint">日期选择器与日历的每周起始日</span>
        </t-form-item>
      </t-card>

      <t-card title="数据库备份" :bordered="true">
        <t-form-item label="保留天数" name="backup_retention_days">
          <t-input-number
            v-model="backupRetentionDays"
            :min="1"
            :max="3650"
            :step="1"
            :placeholder="`默认 ${defaults.backup_retention_days ?? 30} 天`"
            style="width: 180px"
          />
          <span class="hint">超过保留期的备份文件在下次备份后自动清理；清空恢复默认</span>
        </t-form-item>
        <t-form-item label="备份间隔（小时）" name="backup_interval_hours">
          <t-input-number
            v-model="backupIntervalHours"
            :min="1"
            :max="8760"
            :step="1"
            :placeholder="`默认 ${defaults.backup_interval_hours ?? 24} 小时`"
            style="width: 180px"
          />
          <span class="hint">自动备份的触发间隔，修改后于下一轮触发时生效；清空恢复默认</span>
        </t-form-item>
        <t-form-item label="" name="note">
          <span class="hint">
            备份功能开关、目录、加密等仍在 config/app.yaml 中配置（修改需重启）。
          </span>
        </t-form-item>
      </t-card>
    </t-form>

    <div class="actions">
      <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
        <t-button theme="primary" :loading="saving" :disabled="licenseReadonly" @click="save">保存</t-button>
      </t-tooltip>
    </div>
  </div>
</template>

<style scoped>
.tab-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding-top: 8px;
}

.hint {
  margin-left: 12px;
  color: var(--td-text-color-secondary, #888);
  font-size: 12px;
}

.actions {
  display: flex;
  justify-content: flex-end;
}
</style>

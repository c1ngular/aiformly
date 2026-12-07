<script setup>
// 系统管理：审计日志 / 在线会话 / 数据库备份 / 系统状态（状态快照+运行配置）/ 运行配置（在线可调）/ 系统维护
// （授权管理已独立为一级菜单项 /license，admin 及以上可操作）
import { computed, ref } from 'vue'
import StatsTab from './system/StatsTab.vue'
import MaintenanceTab from './system/MaintenanceTab.vue'
import AuditLogsTab from './system/AuditLogsTab.vue'
import SessionsTab from './system/SessionsTab.vue'
import BackupsTab from './system/BackupsTab.vue'
import ConfigTab from './system/ConfigTab.vue'
import RuntimeConfigTab from './system/RuntimeConfigTab.vue'
import { usePermissions } from '../composables/usePermissions'

const activeTab = ref('audit')
// 备份/恢复后端按矩阵 backups 模块校验（其余页签走 system 模块）：
// 无 backups 权限不展示该页签，避免整页 403
const { can } = usePermissions()
const showBackups = computed(() => can('backups'))
</script>

<template>
  <t-card>
    <t-tabs v-model="activeTab" placement="top">
      <t-tab-panel value="audit" label="审计日志">
        <AuditLogsTab />
      </t-tab-panel>
      <t-tab-panel value="sessions" label="在线会话">
        <SessionsTab />
      </t-tab-panel>
      <t-tab-panel v-if="showBackups" value="backups" label="数据库备份">
        <BackupsTab />
      </t-tab-panel>
      <t-tab-panel value="status" label="系统状态">
        <!-- v-if 条件渲染：离开页签即卸载，30s 轮询只在页签可见时进行；
             上半为状态快照，下半为 app.yaml 运行配置（只读，默认折叠） -->
        <template v-if="activeTab === 'status'">
          <StatsTab />
          <ConfigTab collapsed />
        </template>
      </t-tab-panel>
      <t-tab-panel value="config" label="运行配置">
        <!-- 运行时设置（在线可调、即时生效）。信息数据可见性已于 0019
             折叠进权限矩阵（权限管理页 entries.view 格子） -->
        <RuntimeConfigTab />
      </t-tab-panel>
      <t-tab-panel value="maintenance" label="系统维护">
        <MaintenanceTab />
      </t-tab-panel>
    </t-tabs>
  </t-card>
</template>

<script setup>
// 系统管理：状态 / 维护 / 审计日志 / 在线会话 / 数据库备份 / 运行配置（管理员专用）
import { ref } from 'vue'
import StatsTab from './system/StatsTab.vue'
import MaintenanceTab from './system/MaintenanceTab.vue'
import AuditLogsTab from './system/AuditLogsTab.vue'
import SessionsTab from './system/SessionsTab.vue'
import BackupsTab from './system/BackupsTab.vue'
import ConfigTab from './system/ConfigTab.vue'
import VisibilityTab from './system/VisibilityTab.vue'

const activeTab = ref('audit')
</script>

<template>
  <t-card :bordered="false" hover-shadow>
    <t-tabs v-model="activeTab" placement="top">
      <t-tab-panel value="audit" label="审计日志">
        <AuditLogsTab />
      </t-tab-panel>
      <t-tab-panel value="sessions" label="在线会话">
        <SessionsTab />
      </t-tab-panel>
      <t-tab-panel value="backups" label="数据库备份">
        <BackupsTab />
      </t-tab-panel>
      <t-tab-panel value="config" label="运行配置">
        <ConfigTab />
      </t-tab-panel>
      <t-tab-panel value="visibility" label="数据可见性">
        <VisibilityTab />
      </t-tab-panel>
      <t-tab-panel value="stats" label="状态">
        <!-- v-if 条件渲染：离开页签即卸载，30s 轮询只在页签可见时进行 -->
        <StatsTab v-if="activeTab === 'stats'" />
      </t-tab-panel>
      <t-tab-panel value="maintenance" label="维护">
        <MaintenanceTab />
      </t-tab-panel>
    </t-tabs>
  </t-card>
</template>

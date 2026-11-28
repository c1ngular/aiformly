<script setup>
// 系统管理：审计日志 / 在线会话 / 数据库备份 / 系统状态（状态快照+运行配置）/ 运行配置（在线可调）/ 系统维护
import { ref } from 'vue'
import StatsTab from './system/StatsTab.vue'
import MaintenanceTab from './system/MaintenanceTab.vue'
import AuditLogsTab from './system/AuditLogsTab.vue'
import SessionsTab from './system/SessionsTab.vue'
import BackupsTab from './system/BackupsTab.vue'
import ConfigTab from './system/ConfigTab.vue'
import VisibilityTab from './system/VisibilityTab.vue'
import LicenseTab from './system/LicenseTab.vue'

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
      <t-tab-panel value="status" label="系统状态">
        <!-- v-if 条件渲染：离开页签即卸载，30s 轮询只在页签可见时进行；
             上半为状态快照，下半为 app.yaml 运行配置（只读，默认折叠） -->
        <template v-if="activeTab === 'status'">
          <StatsTab />
          <ConfigTab collapsed />
        </template>
      </t-tab-panel>
      <t-tab-panel value="config" label="运行配置">
        <!-- 运行时设置：在线可调、即时生效（区别于系统状态页签中的只读 app.yaml 快照） -->
        <VisibilityTab />
      </t-tab-panel>
      <t-tab-panel value="license" label="授权管理">
        <!-- 授权状态与续期上传：到期/只读横幅的解除入口（docs/license_design.md §5） -->
        <LicenseTab />
      </t-tab-panel>
      <t-tab-panel value="maintenance" label="系统维护">
        <MaintenanceTab />
      </t-tab-panel>
    </t-tabs>
  </t-card>
</template>

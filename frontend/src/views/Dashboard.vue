<script setup>
const stats = [
  { label: '用户总数', value: '--' },
  { label: '角色总数', value: '--' },
  { label: '本月登记', value: '--' },
  { label: '待办事项', value: '--' },
]
</script>

<template>
  <div class="dashboard">
    <t-row :gutter="[16, 16]">
      <t-col v-for="stat in stats" :key="stat.label" :span="3">
        <t-card hover-shadow>
          <t-space direction="vertical" size="8">
            <span class="stat-label">{{ stat.label }}</span>
            <span class="stat-value">{{ stat.value }}</span>
          </t-space>
        </t-card>
      </t-col>
    </t-row>
    <t-row :gutter="[16, 16]">
      <t-col :span="8">
        <t-card title="值班动态" hover-shadow>页面建设中</t-card>
      </t-col>
      <t-col :span="4">
        <t-card title="快捷操作" hover-shadow>页面建设中</t-card>
      </t-col>
    </t-row>
  </div>
</template>

<style scoped>
.dashboard {
  display: flex;
  flex-direction: column;
  gap: var(--td-comp-margin-l);
}

.stat-label {
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-medium);
}

.stat-value {
  font-size: var(--td-font-size-headline-medium);
  font-weight: 600;
  color: var(--td-text-color-primary);
}
</style>

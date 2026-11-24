<script setup>
import { useRoute } from 'vue-router'

const route = useRoute()
</script>

<template>
  <t-card :title="route.meta.title" hover-shadow>
    <template #actions>
      <t-button theme="primary">新增</t-button>
    </template>
    页面建设中
  </t-card>
</template>

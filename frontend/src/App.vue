<script setup>
import { useRoute } from 'vue-router'
import BasicLayout from './layouts/BasicLayout.vue'

const route = useRoute()
</script>

<template>
  <!-- 登录页不套主布局 -->
  <BasicLayout v-if="route.path !== '/login'" />
  <router-view v-else />
</template>

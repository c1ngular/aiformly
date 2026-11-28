<script setup>
// 授权管理独立页：管理员及以上可见可操作（docs/license_design.md §5）。
// 从系统管理页签独立成一级菜单项——到期/只读横幅的解除入口需要稳定可寻址的位置，
// 宽限期/只读期间它是全站最紧要的页面。
import LicenseTab from './system/LicenseTab.vue'
</script>

<template>
  <t-card :bordered="false" hover-shadow>
    <LicenseTab />
  </t-card>
</template>

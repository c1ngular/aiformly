<script setup>
// 我的填报：跨信息类型的个人填报聚合视图（本人数据不受查看作用域限制）。
// 按类型分组卡片：类型名 + 我的记录数 + 最近几条（最近更新倒序，文本摘要
// 与概览页「最近填报」同口径）；「查看全部」跳列表页并自动带上只看我的筛选，
// 有填报权限的类型提供「去填报」快捷入口。
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { AddIcon, ChevronRightIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'

const router = useRouter()

const loading = ref(false)
const types = ref([])

const hasTypes = computed(() => types.value.length > 0)
const totalCount = computed(() => types.value.reduce((n, t) => n + t.my_count, 0))

async function load() {
  loading.value = true
  try {
    const res = await api.get('/api/me/entries/summary')
    types.value = res.types || []
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    loading.value = false
  }
}

// created_at 为 UTC 文本，转换为本地时区展示（与概览页同口径）
function fmtTime(s) {
  const d = new Date(String(s).replace(' ', 'T') + 'Z')
  if (Number.isNaN(d.getTime())) return s
  const p = (n) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

// 查看全部：跳列表页，mine=1 让列表页自动带上「只看我的」筛选
function goList(t) {
  router.push(`/registry/${t.id}?mine=1`)
}

// 去填报：走干净的列表页（不带查看筛选），表单入口在页头
function goCreate(t) {
  router.push(`/registry/${t.id}`)
}

// 详情页（类型可见性非 deny 才会出现在聚合里，直接跳转可达）
function goDetail(t, item) {
  router.push(`/registry/${t.id}/entry/${item.id}`)
}

onMounted(load)
</script>

<template>
  <div class="page-container">
    <t-card title="我的填报" hover-shadow :loading="loading">
      <template #actions>
        <span class="total-hint">共 {{ totalCount }} 条</span>
      </template>

      <t-empty
        v-if="!loading && !hasTypes"
        title="暂无可填报的信息类型"
        description="请联系管理员分配填报权限，或先在类型管理中启用信息类型"
      />

      <div v-else class="type-cards">
        <t-card
          v-for="t in types"
          :key="t.id"
          :title="t.name"
          class="type-card"
          hover-shadow
          :bordered="true"
        >
          <template #actions>
            <t-space size="small">
              <t-button variant="text" theme="primary" size="small" @click="goList(t)">
                查看全部（{{ t.my_count }}）
              </t-button>
              <t-tooltip
                content="没有填报该类型信息数据的权限"
                :disabled="t.can_create"
              >
                <t-button
                  theme="primary"
                  size="small"
                  :disabled="!t.can_create"
                  @click="goCreate(t)"
                >
                  <template #icon><AddIcon /></template>
                  去填报
                </t-button>
              </t-tooltip>
            </t-space>
          </template>

          <div v-if="t.description" class="type-desc">{{ t.description }}</div>

          <t-list v-if="t.recent.length" :split="true">
            <t-list-item v-for="item in t.recent" :key="item.id">
              <div class="recent-row" @click="goDetail(t, item)">
                <span class="recent-summary" :title="item.summary">{{ item.summary }}</span>
                <span class="recent-meta">{{ fmtTime(item.updated_at) }}</span>
                <chevron-right-icon class="recent-arrow" />
              </div>
            </t-list-item>
          </t-list>
          <t-empty v-else title="暂无填报记录" />
        </t-card>
      </div>
    </t-card>
  </div>
</template>

<style scoped>
/* 内容区间距由布局层 page-content 统一提供，页面不再叠加 padding */

.total-hint {
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-small);
  white-space: nowrap;
}

.type-cards {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(420px, 1fr));
  gap: var(--td-comp-margin-m);
}

.type-card :deep(.t-card__body) {
  padding-top: var(--td-comp-paddingTB-s);
}

/* 窄屏下卡片头放不下标题+操作时整体换行，避免标题被操作区挤压成竖排 */
.type-card :deep(.t-card__header) {
  flex-wrap: wrap;
  row-gap: var(--td-comp-margin-xs);
}

.type-desc {
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-small);
  margin-bottom: var(--td-comp-margin-s);
}

.recent-row {
  display: flex;
  align-items: center;
  gap: var(--td-comp-margin-s);
  width: 100%;
  cursor: pointer;
  min-width: 0;
}

.recent-summary {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--td-text-color-primary);
}

.recent-row:hover .recent-summary {
  color: var(--td-brand-color);
}

.recent-meta {
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-small);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.recent-arrow {
  color: var(--td-text-color-placeholder);
  flex-shrink: 0;
}
</style>

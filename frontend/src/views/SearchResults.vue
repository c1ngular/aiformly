<script setup>
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { SearchIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'

const route = useRoute()
const router = useRouter()

// 查询词以路由 query 为准（头部搜索框回车跳转 / 详情返回均可还原）
const keyword = ref(route.query.q || '')
const loading = ref(false)
const total = ref(0)
const items = ref([])
const page = ref(1)
const pageSize = 20

// 已搜索过的关键词（避免同词重复请求；初始空串视为未搜索）
const searched = ref(null)

const totalPages = computed(() => Math.max(Math.ceil(total.value / pageSize), 1))

async function doSearch() {
  const q = (keyword.value || '').trim()
  searched.value = q
  if (!q) {
    items.value = []
    total.value = 0
    return
  }
  loading.value = true
  try {
    const offset = (page.value - 1) * pageSize
    const resp = await api.get(
      `/api/search?q=${encodeURIComponent(q)}&limit=${pageSize}&offset=${offset}`,
    )
    items.value = resp.items || []
    total.value = resp.total || 0
  } catch (err) {
    MessagePlugin.error(err.message)
    items.value = []
    total.value = 0
  } finally {
    loading.value = false
  }
}

function submit() {
  page.value = 1
  router.push({ name: 'search', query: keyword.value.trim() ? { q: keyword.value.trim() } : {} })
}

function onPageChange(p) {
  page.value = p
  doSearch()
}

function openEntry(item) {
  router.push(`/registry/${item.type_id}/entry/${item.id}`)
}

// 深链/头部搜索框跳转：query.q 变化即搜索
watch(
  () => route.query.q,
  (q) => {
    keyword.value = q || ''
    page.value = 1
    doSearch()
  },
  { immediate: true },
)

function fmtDate(v) {
  if (!v) return '—'
  return v.replace('T', ' ').slice(0, 16)
}
</script>

<template>
  <div class="search-page">
    <t-card class="search-card" :bordered="false">
      <t-input
        v-model="keyword"
        class="search-input"
        size="large"
        clearable
        placeholder="跨信息类型全局搜索（支持中文子串）"
        @enter="submit"
      >
        <template #suffixIcon>
          <t-button theme="primary" shape="square" variant="text" @click="submit">
            <template #icon><SearchIcon /></template>
          </t-button>
        </template>
      </t-input>
      <div v-if="searched" class="search-meta">
        {{ loading ? '搜索中…' : `共 ${total} 条与「${searched}」相关的结果` }}
      </div>
    </t-card>

    <t-card v-if="searched" class="result-card" :bordered="false" :loading="loading">
      <t-list v-if="items.length" :split="true">
        <t-list-item v-for="item in items" :key="item.id" class="result-item" @click="openEntry(item)">
          <div class="result-line">
            <t-tag theme="primary" variant="light-outline" size="small">{{ item.type_name }}</t-tag>
            <t-tag v-if="item.state" theme="default" variant="light" size="small">
              {{ item.state }}
            </t-tag>
            <span class="result-title">{{ item.title || `记录 #${item.id}` }}</span>
            <span class="result-time">{{ fmtDate(item.updated_at) }}</span>
          </div>
          <!-- snippet 由服务端生成：文本已 HTML 转义，仅 <mark> 标记命中片段 -->
          <div class="result-snippet" v-html="item.snippet"></div>
        </t-list-item>
      </t-list>
      <t-empty v-else-if="!loading" description="没有匹配的结果" />
      <div class="result-pager">
        <t-pagination
          v-if="total > pageSize"
          :current="page"
          :total="total"
          :page-size="pageSize"
          :show-page-size="false"
          :show-jumper="false"
          @change="onPageChange"
        />
      </div>
    </t-card>

    <t-card v-else class="result-card" :bordered="false">
      <t-empty description="输入关键字搜索全部可见信息类型的字段内容" />
    </t-card>
  </div>
</template>

<style scoped>
.search-page {
  max-width: 860px;
  margin: 0 auto;
}

.search-card {
  margin-bottom: var(--td-comp-margin-m);
}

.search-input {
  --td-input-border-color: var(--td-component-stroke);
}

.search-meta {
  margin-top: var(--td-comp-margin-s);
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-small);
}

.result-card {
  min-height: 200px;
}

.result-item {
  cursor: pointer;
}

.result-item:hover {
  background: var(--td-bg-color-container-hover);
}

.result-line {
  display: flex;
  align-items: center;
  gap: var(--td-comp-margin-s);
}

.result-title {
  font-weight: 600;
  color: var(--td-text-color-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
}

.result-time {
  color: var(--td-text-color-placeholder);
  font-size: var(--td-font-size-body-small);
  white-space: nowrap;
}

.result-snippet {
  margin-top: var(--td-comp-margin-xs);
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-small);
  line-height: 1.6;
}

.result-snippet :deep(mark) {
  background: var(--td-warning-color-1);
  color: var(--td-text-color-primary);
  padding: 0 2px;
  border-radius: 2px;
}

.result-pager {
  display: flex;
  justify-content: center;
  margin-top: var(--td-comp-margin-l);
}
</style>

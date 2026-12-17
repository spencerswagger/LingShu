<script setup lang="ts">
// V2 页面通用壳：标题 + 一句话说明 + 加载 / 真实数据 / 暂未开放 / 错误 四态。
import { computed } from 'vue'
import { Refresh } from '@element-plus/icons-vue'
import ErrorBubble from '@/components/ErrorBubble.vue'
import type { V2PageState } from './types'

const props = withDefaults(
  defineProps<{
    title: string
    intro?: string
    state: V2PageState
    error?: { message: string; requestId: string }
    pendingHint?: string
  }>(),
  {},
)

const emit = defineEmits<{ reload: [] }>()

const bannerKind = computed(() => {
  if (props.state === 'demo') return 'demo'
  if (props.state === 'pending') return 'pending'
  return ''
})
</script>

<template>
  <div class="v2-page">
    <header class="v2-head">
      <div class="v2-head-main">
        <h2 class="v2-title">
          {{ title }}
          <span v-if="state === 'demo'" class="pill">演示</span>
        </h2>
        <p v-if="intro" class="v2-intro">{{ intro }}</p>
      </div>
      <div class="v2-head-actions">
        <slot name="actions" />
        <el-button :icon="Refresh" size="small" :loading="state === 'loading'" @click="emit('reload')">刷新</el-button>
      </div>
    </header>

    <div v-if="bannerKind === 'demo'" class="v2-banner is-demo">
      <span>当前展示演示数据，不能用于对账或对外汇报</span>
    </div>
    <div v-else-if="bannerKind === 'pending'" class="v2-banner is-pending">
      <span>{{ pendingHint || '该功能暂未开放，敬请期待。' }}</span>
    </div>

    <ErrorBubble
      v-if="state === 'error'"
      class="v2-error"
      :message="error?.message || '请求失败'"
      :request-id="error?.requestId"
    />

    <div class="v2-body">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.v2-page {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.v2-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.v2-head-main {
  min-width: 0;
}
.v2-title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--ink);
  display: flex;
  align-items: center;
  gap: 8px;
}
.pill {
  font-size: 12px;
  color: var(--warn);
  border: 1px solid var(--tone-warn-fg);
  border-radius: 9px;
  padding: 0 7px;
  line-height: 17px;
}
.v2-intro {
  margin: 4px 0 0;
  font-size: 12px;
  line-height: 1.5;
  color: var(--ink-3);
  max-width: 860px;
}
.v2-head-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.v2-banner {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 7px 12px;
  border-radius: var(--radius-s);
  font-size: 12px;
  flex-wrap: wrap;
}
.v2-banner.is-demo {
  background: var(--tone-warn-bg);
  border: 1px solid var(--tone-warn-fg);
  color: var(--tone-warn-fg);
}
.v2-banner.is-pending {
  background: var(--panel-2);
  border: 1px solid var(--line);
  color: var(--ink-2);
}
.v2-body {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.v2-error {
  margin: 0;
}

@media (max-width: 640px) {
  .v2-head-actions {
    width: 100%;
    justify-content: flex-end;
  }
}
</style>

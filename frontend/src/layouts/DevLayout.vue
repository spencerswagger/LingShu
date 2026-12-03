<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import UserPanel from '@/components/UserPanel.vue'
import { listDevAnnouncements, type DevAnnouncement } from '@/api/dev'
import {
  Odometer,
  Key,
  Cpu,
  Tickets,
  Bell,
} from '@element-plus/icons-vue'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

// 开发者端菜单（对齐已确认原型：统计 / 令牌 / 模型（只读）/ 账单）
// 会话页在 V2 下线（Spec §1.2），菜单摘除，路由保留 redirect 兜底老书签。
// 公告不占菜单：按 Spec P13「无公告 → 不显示入口」，改成顶栏铃铛（有公告才出现），
// 否则会出现一个永远空着的菜单项，运营以为坏了。
const menus = [
  { path: '/dev/dashboard', title: '统计', icon: Odometer },
  { path: '/dev/tokens', title: '令牌', icon: Key },
  { path: '/dev/models', title: '模型', icon: Cpu },
  { path: '/dev/billings', title: '账单', icon: Tickets },
]

// ===== 顶栏公告铃铛（P13 开发者端阅读入口）=====
// 只发一个 GET；失败静默——公告是辅助信息，不该因为接口抖动在顶栏弹红条。
const SEEN_KEY = 'lingshu.dev.announceSeenAt'
const announcements = ref<DevAnnouncement[]>([])
const seenAt = ref<number>(Number(localStorage.getItem(SEEN_KEY) || 0))

const unread = computed(() => {
  if (!seenAt.value) return announcements.value.length
  return announcements.value.filter((a) => {
    const t = new Date(a.PublishAt || a.CreatedAt).getTime()
    return Number.isFinite(t) && t > seenAt.value
  }).length
})

async function loadAnnouncements() {
  try {
    const res = await listDevAnnouncements()
    announcements.value = res.Data?.List || []
  } catch {
    announcements.value = []
  }
}

function openAnnouncements() {
  // 点开即视为已读（本地时间水位线；不落库，纯前端体验层）
  seenAt.value = Date.now()
  localStorage.setItem(SEEN_KEY, String(seenAt.value))
  router.push('/dev/announcements')
}

function activeMenu() {
  const p = route.path
  if (p.startsWith('/dev/tokens')) return '/dev/tokens'
  if (p.startsWith('/dev/models')) return '/dev/models'
  // Auto 模型族已下线（老书签由路由 redirect 兜底到模型列表），无需再映射高亮
  if (p.startsWith('/dev/billings')) return '/dev/billings'
  return p
}

onMounted(() => {
  auth.fetchProfile()
  void loadAnnouncements()
})

// 子页（新建/编辑/详情）时，当前页标题可作为「返回父列表」的链接
const crumbBack = computed(() => {
  const parent = activeMenu()
  if (route.path !== parent && parent.startsWith('/dev/')) return parent
  return ''
})
</script>

<template>
  <el-container class="layout">
    <el-aside width="160px" class="aside">
      <div class="logo">
        <span class="logo-text">
          <span class="logo-title">AI网关</span>
          <span class="logo-sub">AI Gateway</span>
        </span>
      </div>

      <div class="menu-wrap">
        <el-menu :default-active="activeMenu()" router class="menu">
          <el-menu-item v-for="m in menus" :key="m.path" :index="m.path">
            <el-icon><component :is="m.icon" /></el-icon>
            <span>{{ m.title }}</span>
          </el-menu-item>
        </el-menu>
      </div>
    </el-aside>

    <el-container class="body">
      <el-header class="header">
        <div class="crumb">
          <span class="crumb-home crumb-link" @click="router.push('/dev/dashboard')">首页</span>
          <span class="crumb-sep">/</span>
          <span v-if="crumbBack" class="crumb-cur crumb-link" @click="router.push(crumbBack)">{{ route.meta.title || '' }}</span>
          <span v-else class="crumb-cur">{{ route.meta.title || '' }}</span>
        </div>
        <div class="user-box">
          <el-badge
            v-if="announcements.length"
            :value="unread"
            :hidden="unread === 0"
            class="notice-badge"
          >
            <button class="notice-btn" title="公告" aria-label="公告" @click="openAnnouncements">
              <el-icon><Bell /></el-icon>
            </button>
          </el-badge>
          <UserPanel />
        </div>
      </el-header>
      <el-main class="main">
        <router-view />
      </el-main>
    </el-container>
  </el-container>
</template>

<style scoped>
.layout {
  height: 100vh;
}

/* ===== 侧边栏 ===== */
.aside {
  background: linear-gradient(180deg, #171c3b 0%, #10142b 100%);
  display: flex;
  flex-direction: column;
}

.logo {
  height: 48px;
  display: flex;
  align-items: center;
  padding: 0 14px;
  flex-shrink: 0;
}

.logo-text {
  display: flex;
  flex-direction: column;
  line-height: 1.2;
}

.logo-title {
  color: #fff;
  font-size: 15px;
  font-weight: 700;
  letter-spacing: 0.4px;
}

.logo-sub {
  color: rgba(255, 255, 255, 0.45);
  font-size: 10px;
  letter-spacing: 0.6px;
}

.menu-wrap {
  flex: 1;
  overflow-y: auto;
  padding: 6px 8px;
}

.menu {
  background: transparent;
  border-right: none;
  --el-menu-bg-color: transparent;
  --el-menu-text-color: rgba(255, 255, 255, 0.62);
  --el-menu-hover-text-color: #fff;
  --el-menu-active-color: #fff;
  --el-menu-hover-bg-color: rgba(255, 255, 255, 0.07);
  --el-menu-item-height: 38px;
  --el-menu-base-level-padding: 12px;
}

.menu :deep(.el-menu-item) {
  border-radius: 8px;
  margin-bottom: 2px;
  font-size: 14px;
  padding-right: 12px;
}

.menu :deep(.el-menu-item.is-active) {
  background: linear-gradient(90deg, rgba(99, 102, 241, 0.95), rgba(139, 92, 246, 0.75));
  color: #fff;
  font-weight: 600;
  box-shadow: 0 4px 12px rgba(99, 102, 241, 0.35);
}

.body {
  background: var(--color-bg);
}

.header {
  background: var(--color-surface);
  display: flex;
  align-items: center;
  justify-content: space-between;
  border-bottom: 1px solid var(--color-border);
  height: 64px;
  padding: 0 24px;
}

.crumb {
  font-size: 13px;
  color: var(--color-text-secondary);
  display: flex;
  align-items: center;
  gap: 8px;
}

.crumb-home {
  color: var(--color-text-tertiary);
}

.crumb-link {
  cursor: pointer;
  border-radius: 6px;
  padding: 2px 6px;
  transition: background 0.15s, color 0.15s;
}

.crumb-link:hover {
  background: var(--color-fill, #f6f7fa);
  color: var(--brand-primary, #5a5ce8);
}

.crumb-sep {
  color: var(--color-border-dark, #d0d3da);
}

.crumb-cur {
  color: var(--color-text);
  font-weight: 600;
}

.user-box {
  display: flex;
  align-items: center;
  gap: 10px;
}

/* 顶栏公告铃铛：只在有公告时出现（Spec P13「无公告不显示入口」） */
.notice-badge {
  line-height: 1;
}
.notice-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border: 1px solid var(--color-border);
  border-radius: 50%;
  background: var(--color-surface);
  color: var(--color-text-secondary);
  cursor: pointer;
  padding: 0;
}
.notice-btn:hover {
  color: var(--color-primary);
  border-color: var(--color-primary);
}

.main {
  /* 与管理端保持一致的内容边距，避免开发端页面贴边、与管理端不对齐 */
  padding: 20px clamp(16px, 2.2vw, 40px) 40px;
  overflow: auto;
}
</style>
<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Bell, Moon, Sunny } from '@element-plus/icons-vue'
import { useAuthStore } from '@/stores/auth'
import { applyTheme, getTheme, type Theme } from '@/utils/theme'
import UserPanel from '@/components/UserPanel.vue'
import { listDevAnnouncements, type DevAnnouncement } from '@/api/dev'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

// 与管理端一致的主题切换（暗色默认；选择持久化）
const theme = ref<Theme>(getTheme())
function toggleTheme() {
  theme.value = theme.value === 'dark' ? 'light' : 'dark'
  applyTheme(theme.value)
}

// 开发者端菜单：统计 / 令牌 / 模型（只读）/ 账单；公告走顶栏铃铛入口
const menus = [
  { path: '/dev/dashboard', title: '统计' },
  { path: '/dev/tokens', title: '令牌' },
  { path: '/dev/models', title: '模型' },
  { path: '/dev/billings', title: '账单' },
]

// ===== 顶栏公告铃铛（有公告才显示入口）=====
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
  seenAt.value = Date.now()
  localStorage.setItem(SEEN_KEY, String(seenAt.value))
  router.push('/dev/announcements')
}

function activeMenu() {
  const p = route.path
  for (const m of menus) {
    if (p === m.path || p.startsWith(m.path + '/')) return m.path
  }
  return p
}

onMounted(() => {
  auth.fetchProfile()
  void loadAnnouncements()
})

// 面包屑：父级名称可点击返回，当前页为不可点击末级
const extraParents = [{ path: '/dev/announcements', title: '公告' }]
const crumbParent = computed(() => {
  const p = route.path
  const all = [...menus, ...extraParents]
  return (
    all
      .filter((m) => p === m.path || p.startsWith(m.path + '/'))
      .sort((a, b) => b.path.length - a.path.length)[0] || null
  )
})
const crumbCurrent = computed(() => String(route.meta.title || crumbParent.value?.title || ''))
const crumbs = computed(() => {
  const out: { label: string; to?: string }[] = [{ label: '首页', to: '/dev/dashboard' }]
  const parent = crumbParent.value
  if (parent && route.path !== parent.path) out.push({ label: parent.title, to: parent.path })
  if (crumbCurrent.value) out.push({ label: crumbCurrent.value })
  return out
})
</script>

<template>
  <div class="layout">
    <aside class="side">
      <div class="brand">
        <img class="brand-lockup" src="/brand/lockup.svg" alt="灵枢" />
      </div>
      <nav class="nav" aria-label="开发端导航">
        <router-link
          v-for="m in menus"
          :key="m.path"
          :to="m.path"
          class="it"
          :class="{ on: activeMenu() === m.path }"
          :aria-current="activeMenu() === m.path ? 'page' : undefined"
        >{{ m.title }}</router-link>
      </nav>
      <div class="side-foot">灵枢 · v0.17.0</div>
    </aside>

    <div class="main">
      <header class="top">
        <nav class="crumb" aria-label="面包屑">
          <template v-for="(c, i) in crumbs" :key="c.label + i">
            <span v-if="i > 0" class="sep" aria-hidden="true">/</span>
            <router-link v-if="c.to" :to="c.to" class="crumb-link">{{ c.label }}</router-link>
            <span v-else class="cur" aria-current="page">{{ c.label }}</span>
          </template>
        </nav>
        <div class="sp" />
        <el-badge v-if="announcements.length" :value="unread" :hidden="unread === 0" class="notice-badge">
          <button class="theme-toggle notice-btn" type="button" title="公告" aria-label="公告" @click="openAnnouncements">
            <el-icon><Bell /></el-icon>
          </button>
        </el-badge>
        <button
          class="theme-toggle"
          type="button"
          :title="theme === 'dark' ? '切换到亮色' : '切换到暗色'"
          :aria-label="theme === 'dark' ? '切换到亮色' : '切换到暗色'"
          @click="toggleTheme"
        >
          <el-icon><Sunny v-if="theme === 'dark'" /><Moon v-else /></el-icon>
        </button>
        <UserPanel />
      </header>
      <main class="body">
        <router-view />
      </main>
    </div>
  </div>
</template>

<style scoped>
.layout {
  display: flex;
  min-height: 100vh;
}

/* ---------- 侧栏（与管理端一致） ---------- */
.side {
  width: 196px;
  flex: none;
  border-right: 1px solid var(--line);
  background: var(--bg-2);
  display: flex;
  flex-direction: column;
  position: sticky;
  top: 0;
  height: 100vh;
}
.brand {
  display: flex;
  align-items: center;
  padding: 16px 16px 14px;
}
.brand img {
  width: 112px;
  height: auto;
  display: block;
}
.nav {
  padding: 4px 10px;
  overflow: auto;
  flex: 1;
}
.it {
  display: flex;
  align-items: center;
  height: 36px;
  padding: 0 9px 0 12px;
  border-radius: 8px;
  color: var(--ink-2);
  font-size: 13.5px;
  margin-bottom: 2px;
  border: 1px solid transparent;
  position: relative;
}
.it:hover {
  background: var(--nav-hover);
  color: var(--ink);
  text-decoration: none;
}
.it.on {
  background: var(--nav-active-bg);
  border-color: var(--nav-active-border);
  color: var(--nav-active-text);
}
.it.on::before {
  content: '';
  position: absolute;
  left: 4px;
  width: 3px;
  height: 14px;
  border-radius: 2px;
  background: var(--acc-2);
}
.side-foot {
  padding: 12px 14px;
  border-top: 1px solid var(--line);
  font-size: 12px;
  color: var(--ink-3);
}

/* ---------- 主区 ---------- */
.main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  min-height: 100vh;
}
.top {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 13px 22px;
  border-bottom: 1px solid var(--line);
  background: var(--top-bg);
  position: sticky;
  top: 0;
  z-index: 5;
}
.crumb {
  font-size: 13px;
  color: var(--ink-3);
  display: flex;
  align-items: center;
  gap: 7px;
  flex-wrap: wrap;
}
.crumb-link {
  color: var(--ink-2);
  cursor: pointer;
  border-radius: 4px;
}
.crumb-link:hover {
  color: var(--ink);
  text-decoration: none;
}
.crumb .cur {
  color: var(--ink);
}
.crumb .sep {
  color: var(--ink-4);
}
.sp {
  flex: 1;
}
.theme-toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border-radius: 8px;
  border: 1px solid var(--line);
  background: var(--panel);
  color: var(--ink-2);
  cursor: pointer;
  transition: background-color 0.15s ease, color 0.15s ease, border-color 0.15s ease;
}
.theme-toggle:hover {
  background: var(--nav-hover);
  color: var(--ink);
  border-color: var(--line-2);
}
.notice-badge {
  line-height: 1;
}
.body {
  padding: 20px clamp(16px, 2.2vw, 40px) 40px;
  width: 100%;
  max-width: none;
  box-sizing: border-box;
}

@media (max-width: 960px) {
  .layout {
    flex-direction: column;
  }
  .side {
    width: 100%;
    height: auto;
    position: static;
    flex-direction: row;
    align-items: center;
    border-right: none;
    border-bottom: 1px solid var(--line);
  }
  .brand {
    padding: 10px 12px;
  }
  .brand img {
    width: 84px;
  }
  .nav {
    display: flex;
    align-items: center;
    gap: 4px;
    padding: 6px 8px;
    overflow-x: auto;
    overflow-y: hidden;
  }
  .side-foot {
    display: none;
  }
  .it {
    height: 32px;
    padding: 0 12px;
    margin-bottom: 0;
    white-space: nowrap;
  }
  .it.on::before {
    display: none;
  }
  .top {
    padding: 10px 12px;
  }
  .body {
    padding: 16px 14px 32px;
  }
}
</style>

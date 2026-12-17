<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Moon, Sunny } from '@element-plus/icons-vue'
import { useAuthStore } from '@/stores/auth'
import { applyTheme, getTheme, type Theme } from '@/utils/theme'
import UserPanel from '@/components/UserPanel.vue'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

// 主题切换（暗色默认；选择持久化）
const theme = ref<Theme>(getTheme())
function toggleTheme() {
  theme.value = theme.value === 'dark' ? 'light' : 'dark'
  applyTheme(theme.value)
}

// 管理端菜单：分「运营 / 系统」两组，与已确认原型一致。
// 会话页与 V1 成本页在 V2 下线，渠道族/标签/Auto 模型/服务状态同理（页面已删）。
type Item = { path: string; title: string }
const groups: { label: string; items: Item[] }[] = [
  {
    label: '运营',
    items: [
      { path: '/admin/dashboard', title: '统计' },
      { path: '/admin/topology', title: '拓扑' },
      { path: '/admin/ledger', title: '账本' },
      { path: '/admin/reconcile', title: '对账' },
      { path: '/admin/pnl', title: '盈亏' },
    ],
  },
  {
    label: '系统',
    items: [
      { path: '/admin/users', title: '用户' },
      { path: '/admin/tokens', title: '令牌' },
      { path: '/admin/billings', title: '账单' },
      { path: '/admin/announcements', title: '公告' },
      { path: '/admin/system', title: '系统' },
    ],
  },
]

function activeMenu() {
  const p = route.path
  for (const g of groups) {
    for (const m of g.items) {
      if (p === m.path || p.startsWith(m.path + '/')) return m.path
    }
  }
  return p
}

onMounted(() => {
  auth.fetchProfile()
})

const crumbBack = computed(() => {
  const parent = activeMenu()
  if (route.path !== parent && parent.startsWith('/admin/')) return parent
  return ''
})
</script>

<template>
  <div class="layout">
    <aside class="side">
      <div class="brand">
        <img src="/brand/lockup.svg" alt="灵枢" />
      </div>
      <nav class="nav">
        <template v-for="g in groups" :key="g.label">
          <div class="grp">{{ g.label }}</div>
          <router-link
            v-for="m in g.items"
            :key="m.path"
            :to="m.path"
            class="it"
            :class="{ on: activeMenu() === m.path }"
          >{{ m.title }}</router-link>
        </template>
      </nav>
      <div class="side-foot">v0.14 · 网关</div>
    </aside>

    <div class="main">
      <header class="top">
        <div class="crumb">
          <span class="crumb-link" @click="router.push('/admin/dashboard')">首页</span>
          <span class="sep">/</span>
          <span v-if="crumbBack" class="crumb-link" @click="router.push(crumbBack)">{{ route.meta.title || '' }}</span>
          <span v-else class="cur">{{ route.meta.title || '' }}</span>
        </div>
        <div class="sp" />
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

/* ---------- 侧栏 ---------- */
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
/* 品牌图是白色字形，亮色主题下反相成深色，避免"看不见" */
:global(html:not(.dark)) .brand img {
  filter: brightness(0) opacity(0.85);
}
.nav {
  padding: 4px 10px;
  overflow: auto;
  flex: 1;
}
.grp {
  font-size: 11.5px;
  letter-spacing: 0.6px;
  color: var(--ink-3);
  padding: 14px 8px 6px;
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
  font-size: 11.5px;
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
}
.crumb-link {
  cursor: pointer;
}
.crumb-link:hover {
  color: var(--ink);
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
.body {
  /* 宽屏吃满可用宽度：不再固定 1180，只留随视口变化的边距。 */
  padding: 20px clamp(16px, 2.2vw, 40px) 40px;
  width: 100%;
  max-width: none;
  box-sizing: border-box;
}

/* 窄屏：侧栏折为顶部横向导航，避免主区被挤成一条 */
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
  .grp,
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
  .body {
    padding: 16px 14px 32px;
  }
}
</style>

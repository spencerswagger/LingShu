<script setup lang="ts">
// 账本流水（P05）——上游账本条目（变动成本真源）与拉取新鲜度。
//
// 口径：数据层契约 §6.1（ledger_entries 九字段，翻页固定 occurred_at ASC + 幂等键 ledger_id），
// Spec `2026-11-16-stage3-frontend-13-pages.md` P05：回答「成本数据是不是最新的」。
//
// 一条刻意的调整（相对上一版）：**预扣登记不单独占页签**——Spec §1.2 明确「预扣/差额结算」是单笔请求的
// 资金轨迹，落在账单详情（P09）的「资金轨迹」块，全局视图在盈亏页。挂在账本页会让运营以为预扣是账本的一部分。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import {
  getLedger,
  getLedgerStatus,
  getLedgerSummary,
  type LedgerStatus,
  type LedgerSummary,
  type LedgerView,
} from '@/api/v2'
import V2Page from '@/components/v2/V2Page.vue'
import ErrorBubble from '@/components/ErrorBubble.vue'
import StatCards from '@/components/v2/StatCards.vue'
import type { StatItem, V2Dep, V2PageState } from '@/components/v2/types'
import { fmtCompact, fmtDateTime } from '@/utils/format'
import { useRoute } from 'vue-router'

const route = useRoute()

const hours = ref(24)
// `?ledger_id=…` 直达（P09 账单详情「账本条目」点过来就是这个）；有精确键时时间窗自动放大到 30 天，
// 否则默认 24 小时会让「查一条三天前的账」永远查不到。
const deepLedgerId = typeof route.query.ledger_id === 'string' ? route.query.ledger_id.trim() : ''
const filters = ref({ provider: '', account: '', model: '', ledgerId: deepLedgerId })
const dateRange = ref<[string, string] | null>(null)
if (deepLedgerId) hours.value = 24 * 30

const page = ref(1)
const pageSize = ref(50)

function rangeParams() {
  if (dateRange.value && dateRange.value.length === 2) {
    return {
      From: new Date(dateRange.value[0]).toISOString(),
      To: new Date(dateRange.value[1]).toISOString(),
    }
  }
  const to = new Date()
  const from = new Date(to.getTime() - hours.value * 3600_000)
  return { From: from.toISOString(), To: to.toISOString() }
}

function filterParams() {
  return {
    ...rangeParams(),
    Provider: filters.value.provider || undefined,
    Account: filters.value.account || undefined,
    Model: filters.value.model || undefined,
    // ledger_id 精确查（Spec P05 关键交互）
    LedgerID: filters.value.ledgerId || undefined,
  }
}

function entriesParams() {
  return {
    ...filterParams(),
    Limit: pageSize.value,
    Offset: (page.value - 1) * pageSize.value,
  }
}

// ===== 真实数据三态：加载 / 数据 / 错误 =====
const loading = ref(false)
const data = ref<LedgerView | null>(null)
const summary = ref<LedgerSummary | null>(null)
const error = ref<{ message: string; requestId: string }>({ message: '', requestId: '' })

const status = ref<LedgerStatus | null>(null)
const statusLoading = ref(false)
const statusError = ref<{ message: string; requestId: string }>({ message: '', requestId: '' })

const alive = ref(true)
let loadSeq = 0
let statusSeq = 0

async function load() {
  const my = ++loadSeq
  loading.value = true
  error.value = { message: '', requestId: '' }
  try {
    const [entriesRes, summaryRes] = await Promise.all([
      getLedger(entriesParams()),
      getLedgerSummary(filterParams()),
    ])
    if (!alive.value || my !== loadSeq) return
    if (entriesRes.state === 'error') {
      data.value = null
      summary.value = null
      error.value = {
        message: entriesRes.error?.message || '账本流水加载失败',
        requestId: entriesRes.error?.requestId || '',
      }
      return
    }
    if (summaryRes.state === 'error') {
      data.value = null
      summary.value = null
      error.value = {
        message: summaryRes.error?.message || '账本汇总加载失败',
        requestId: summaryRes.error?.requestId || '',
      }
      return
    }
    data.value = entriesRes.data
    summary.value = summaryRes.data
  } finally {
    if (alive.value && my === loadSeq) loading.value = false
  }
}

async function loadStatus() {
  const my = ++statusSeq
  statusLoading.value = true
  statusError.value = { message: '', requestId: '' }
  const res = await getLedgerStatus()
  if (!alive.value || my !== statusSeq) return
  if (res.state !== 'live' || !res.data) {
    status.value = null
    statusError.value = {
      message: res.error?.message || '新鲜度状态加载失败',
      requestId: res.error?.requestId || '',
    }
  } else {
    status.value = res.data
  }
  statusLoading.value = false
}

function reload() {
  void load()
  void loadStatus()
}

function applyFilters() {
  page.value = 1
  void load()
}

function onPageChange(p: number) {
  page.value = p
  void load()
}

function onSizeChange(s: number) {
  pageSize.value = s
  page.value = 1
  void load()
}

onMounted(() => {
  void load()
  void loadStatus()
})

onBeforeUnmount(() => {
  alive.value = false
  loadSeq++
  statusSeq++
})

// 同一页面内从账单详情再次点「账本条目」跳转时同步精确查条件
watch(
  () => route.query.ledger_id,
  (v) => {
    const next = typeof v === 'string' ? v.trim() : ''
    if (next === filters.value.ledgerId) return
    filters.value.ledgerId = next
    if (next && !dateRange.value) hours.value = 24 * 30
    page.value = 1
    void load()
  },
)

const deps: V2Dep[] = [
  { path: 'GET /admin/ledger/entries', state: 'ready' },
  { path: 'GET /admin/ledger/summary', state: 'ready' },
  { path: 'GET /admin/ledger/status', state: 'ready' },
]

const pageState = computed<V2PageState>(() => {
  if (loading.value) return 'loading'
  if (error.value.message || error.value.requestId) return 'error'
  return 'live'
})

// 滞后阈值：>180s 橙「账本不新鲜」，>15min 红「对账不可用」（Spec P05 验收 1）
const lagLevel = computed<'ok' | 'warn' | 'danger'>(() => {
  const lag = status.value?.LagSeconds
  if (lag == null) return 'ok'
  if (lag > 900) return 'danger'
  if (lag > 180) return 'warn'
  return 'ok'
})
const lagText = computed(() => {
  const lag = status.value?.LagSeconds
  if (lag == null) return '未知'
  if (lag < 60) return `${lag}s`
  if (lag < 3600) return `${Math.round(lag / 60)} 分钟`
  return `${(lag / 3600).toFixed(1)} 小时`
})

const stats = computed<StatItem[]>(() => {
  const d = summary.value
  if (!d) return []
  return [
    { label: '条目数', value: fmtCompact(d.Total), hint: '汇总接口按当前筛选条件统计' },
    { label: '成本合计（积分）', value: money(d.CostTotal), hint: 'Σ cost_credits（已是积分，不做币种换算）' },
    { label: '输入 token', value: fmtCompact(d.TokensIn) },
    { label: '输出 token', value: fmtCompact(d.TokensOut) },
  ]
})

const hasActiveFilter = computed(
  () =>
    !!filters.value.provider ||
    !!filters.value.account ||
    !!filters.value.model ||
    !!filters.value.ledgerId ||
    !!dateRange.value,
)

const emptyText = computed(() => {
  if (status.value && !status.value.LedgerEnabled) {
    return '账本拉取已关闭（upstream.degrade.ledger_enabled=false）：成本只剩订阅摊销。去「系统设置 → 上游（V2）」开启。'
  }
  if (status.value && !status.value.LastSuccessAt) {
    return '账本为空：从未成功拉取，成本只剩订阅摊销。'
  }
  return hasActiveFilter.value ? '当前筛选条件下没有账本条目' : '区间内没有账本条目'
})

function money(v: number): string {
  return v.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 5 })
}

async function writeClipboard(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // 浏览器拒绝剪贴板权限时回退到 execCommand
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

async function copy(text: string) {
  if (!text) return
  if (await writeClipboard(text)) {
    ElMessage.success('已复制账本幂等键')
  } else {
    ElMessage.warning(`复制失败，请手动选择：${text}`)
  }
}

</script>

<template>
  <V2Page
    title="账本流水"
    intro="上游账本镜像，变动成本的来源。"
    source="数据层契约 §6.1（ledger_entries）· Spec P05 / L1·L2"
    :deps="deps"
    :state="pageState"
    :error="error"
    :demoable="false"
    @reload="reload()"
  >
    <template #actions>
      <el-button size="small" @click="$router.push('/admin/reconcile')">看对账窗口</el-button>
      <el-button size="small" @click="$router.push('/admin/billings')">看账单</el-button>
    </template>

    <div class="toolbar">
      <el-select v-model="hours" size="small" style="width: 130px" :disabled="!!dateRange" @change="applyFilters">
        <el-option label="最近 1 小时" :value="1" />
        <el-option label="最近 24 小时" :value="24" />
        <el-option label="最近 7 天" :value="168" />
      </el-select>
      <el-date-picker
        v-model="dateRange"
        type="datetimerange"
        size="small"
        start-placeholder="开始"
        end-placeholder="结束"
        value-format="YYYY-MM-DDTHH:mm:ss"
        style="width: 320px"
        @change="applyFilters"
      />
      <el-input v-model="filters.provider" size="small" placeholder="供应商" clearable style="width: 120px" @change="applyFilters" />
      <el-input v-model="filters.account" size="small" placeholder="账号" clearable style="width: 120px" @change="applyFilters" />
      <el-input v-model="filters.model" size="small" placeholder="上游模型" clearable style="width: 130px" @change="applyFilters" />
      <el-input
        v-model="filters.ledgerId"
        size="small"
        placeholder="ledger_id 精确查"
        clearable
        style="width: 180px"
        @change="applyFilters"
      />
    </div>

    <!-- 新鲜度卡：账本关闭 / 从未拉到 / 滞后 三态分开说 -->
    <div v-if="status" class="fresh" :class="`is-${lagLevel}`">
      <div class="fresh-item">
        <span class="fresh-label">数据滞后</span>
        <strong>{{ lagText }}</strong>
        <el-tag v-if="lagLevel === 'warn'" type="warning" size="small" effect="plain">账本不新鲜</el-tag>
        <el-tag v-else-if="lagLevel === 'danger'" type="danger" size="small" effect="plain">对账不可用</el-tag>
      </div>
      <div class="fresh-item">
        <span class="fresh-label">最近成功拉取</span>
        <strong>{{ status.LastSuccessAt ? fmtDateTime(status.LastSuccessAt) : '从未' }}</strong>
      </div>
      <div class="fresh-item">
        <span class="fresh-label">最新入账时间</span>
        <strong>{{ status.LastOccurredAt ? fmtDateTime(status.LastOccurredAt) : '—' }}</strong>
      </div>
      <div class="fresh-item">
        <span class="fresh-label">blocked / error 窗口</span>
        <strong>{{ status.BlockedWindows }} / {{ status.ErrorWindows }}</strong>
        <router-link
          v-if="status.BlockedWindows + status.ErrorWindows > 0"
          to="/admin/reconcile"
          class="fresh-link"
        >去看对账</router-link>
      </div>
      <div class="fresh-item">
        <span class="fresh-label">待补拉 offset</span>
        <strong>{{ fmtCompact(status.PendingOffset) }}</strong>
        <el-tag v-if="status.BudgetExhausted" type="warning" size="small" effect="plain">本轮预算用尽</el-tag>
        <el-tag v-if="!status.LedgerEnabled" type="info" size="small" effect="plain">账本拉取已关闭</el-tag>
      </div>
    </div>
    <div v-else-if="statusLoading" class="fresh fresh-loading">正在加载新鲜度状态…</div>
    <div v-else-if="statusError.message || statusError.requestId" class="status-error">
      <ErrorBubble :message="statusError.message" :request-id="statusError.requestId" />
      <el-button size="small" @click="loadStatus()">重试</el-button>
    </div>

    <div v-if="pageState === 'loading' && !data" class="card">
      <el-skeleton :rows="6" animated />
    </div>

    <template v-else-if="data">
      <StatCards :items="stats" :columns="4" />
      <div class="card">
        <div class="table-wrap">
          <el-table :data="data.Items" size="small" border stripe :empty-text="emptyText">
            <el-table-column label="入账时间" width="150">
              <template #default="{ row }">{{ fmtDateTime(row.OccurredAt) }}</template>
            </el-table-column>
            <el-table-column prop="Provider" label="供应商" width="115" show-overflow-tooltip />
            <el-table-column prop="ProviderAccount" label="账号" width="115" show-overflow-tooltip />
            <el-table-column prop="Model" label="上游模型" min-width="140" show-overflow-tooltip />
            <el-table-column label="输入 token" width="105" align="right">
              <template #default="{ row }">{{ fmtCompact(row.TokensIn) }}</template>
            </el-table-column>
            <el-table-column label="输出 token" width="105" align="right">
              <template #default="{ row }">{{ fmtCompact(row.TokensOut) }}</template>
            </el-table-column>
            <el-table-column label="成本（积分）" width="115" align="right">
              <template #default="{ row }">{{ money(row.CostCredits) }}</template>
            </el-table-column>
            <el-table-column label="账本幂等键" width="190">
              <template #default="{ row }">
                <code class="ledger-id">{{ row.LedgerID }}</code>
                <el-button size="small" text type="primary" @click="copy(row.LedgerID)">复制</el-button>
              </template>
            </el-table-column>
          </el-table>
        </div>
        <div class="pager">
          <span class="pager-total">共 {{ data.Total }} 条</span>
          <el-pagination
            small
            background
            layout="sizes, prev, pager, next"
            :total="data.Total"
            :page-size="pageSize"
            :current-page="page"
            :page-sizes="[20, 50, 100, 200]"
            @current-change="onPageChange"
            @size-change="onSizeChange"
          />
        </div>
        <p class="foot">
          幂等键重复的条目落库时被吸收（ON CONFLICT DO NOTHING），同一 ledger_id 只会出现一次；金额列已是积分，不做币种换算。
        </p>
      </div>
    </template>

    <!-- 空态三选一：账本关闭 / 从未拉到 / 区间无数据（Spec P05 空态要求） -->
    <el-empty v-else-if="pageState === 'live'" :description="emptyText" />
  </V2Page>
</template>

<style scoped>
.toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 10px;
}
.fresh {
  display: flex;
  flex-wrap: wrap;
  gap: 18px;
  padding: 10px 12px;
  border-radius: var(--radius-s);
  border: 1px solid var(--color-border);
  background: #0b101c;
  font-size: 13px;
}
.fresh-loading {
  color: var(--color-text-tertiary);
}
.fresh.is-warn {
  background: rgba(201,162,39,.08);
  border-color: #ffe0a3;
}
.fresh.is-danger {
  background: rgba(196,85,63,.1);
  border-color: #fecdca;
}
.fresh-item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.fresh-label {
  color: var(--color-text-tertiary);
}
.fresh-link {
  font-size: 12px;
  color: var(--color-primary);
}
.status-error {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.card {
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-m);
  box-shadow: none;
  padding: 12px 14px;
}
.table-wrap {
  overflow-x: auto;
}
.pager {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 12px;
  margin-top: 12px;
  flex-wrap: wrap;
}
.pager-total {
  font-size: 13px;
  color: var(--color-text-secondary);
}
.ledger-id {
  font-size: 12px;
  color: var(--color-text-secondary);
}
.foot {
  margin: 8px 0 0;
  font-size: 12px;
  color: var(--color-text-tertiary);
  line-height: 1.6;
}

@media (max-width: 640px) {
  .toolbar :deep(.el-date-editor) {
    width: 100% !important;
  }
  .card {
    padding: 10px;
  }
  :deep(.el-table) {
    font-size: 14px;
  }
}
</style>

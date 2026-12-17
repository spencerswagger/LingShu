<script setup lang="ts">
// 拓扑（V3 只读）。唯一可写：对外模型「售价」、对内模型「成本价」。
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Loading } from '@element-plus/icons-vue'
import { getTopology, getGatewayView, syncTopology, type InternalModelView, type GatewayView, type GwGroup } from '@/api/v2'
import {
  listExternalModels, updateExternalModel, createExternalModel, updateInternalCostRates,
  updateInternalCostV2, revertInternalCostV2,
  listBillings, rebillUnpriced, type ExternalModel, type AdminBillingItem, type RebillResult,
} from '@/api/admin'
import type { ApiError } from '@/api/http'
import { mockTopology } from '@/mock/topology'
import { useV2Load } from '@/composables/useV2Load'
import { fmtDateTime } from '@/utils/format'
import TopologyCanvas from '@/components/v2/topology/TopologyCanvas.vue'
import ModelPricing from '@/components/ModelPricing.vue'
import ModelPriceCatalog from '@/components/ModelPriceCatalog.vue'
import ErrorBubble from '@/components/ErrorBubble.vue'

// 拓扑数据与网关视图各自维护加载 / 错误 / 空态：任一失败都能单独重试，不互相覆盖
const { state: topoState, data, error: topoError, load: loadTopology } = useV2Load<InternalModelView>(getTopology, mockTopology)
const gw = ref<GatewayView | null>(null)
const gwState = ref<'loading' | 'live' | 'empty' | 'pending' | 'error'>('loading')
const gwError = ref<{ message: string; requestId: string }>({ message: '', requestId: '' })
// 网关错误可能包含内部候选地址（http://... / 主机:端口），页面只展示运营可读文案
function sanitizeGatewayError(msg?: string): string {
  const s = (msg || '').trim()
  if (!s) return '网关视图加载失败，请稍后重试。'
  if (/https?:\/\//i.test(s) || /全部候选/.test(s)) {
    return '网关视图暂不可用，请检查代理侧服务与网络配置后重试。'
  }
  return s
}
async function loadGateway() {
  gwState.value = 'loading'
  gwError.value = { message: '', requestId: '' }
  try {
    const r = await getGatewayView()
    if (r.state === 'live' && r.data) {
      gw.value = r.data
      const empty =
        !(r.data.groups?.length) &&
        !(r.data.models?.length) &&
        !Object.values(r.data.accounts || {}).some((list) => list?.length)
      gwState.value = empty ? 'empty' : 'live'
      return
    }
    gw.value = null
    if (r.state === 'pending') {
      gwState.value = 'pending'
      return
    }
    gwError.value = {
      message: sanitizeGatewayError(r.error?.message),
      requestId: r.error?.requestId || '',
    }
    gwState.value = 'error'
  } catch (e: any) {
    gw.value = null
    gwError.value = {
      message: sanitizeGatewayError(e?.message),
      requestId: e?.requestId || '',
    }
    gwState.value = 'error'
  }
}
const topoEmpty = computed(
  () =>
    topoState.value === 'live' &&
    !data.value?.Items?.length &&
    !data.value?.Accounts?.length &&
    !data.value?.Providers?.length,
)
async function retryTopology() {
  await loadTopology()
  await ensureExternals()
}
async function reloadAll() {
  await Promise.all([loadTopology(), loadGateway()])
  await ensureExternals()
}
onMounted(async () => { await Promise.all([loadTopology(), loadGateway()]); await ensureExternals() })

const syncing = ref(false)
const catalogRef = ref<InstanceType<typeof ModelPriceCatalog> | null>(null)
const syncMsg = ref('')
async function runSync() {
  if (syncing.value) return
  syncing.value = true; syncMsg.value = ''
  try {
    const res = await syncTopology()
    if (res.state === 'live' && res.data) {
      const d = res.data
      syncMsg.value = d.State === 'failed' ? `同步失败：${sanitizeGatewayError(d.Message)}（沿用上一轮快照）` : `拉取 ${d.Fetched} · 新增 ${d.Created} · 失效 ${d.Stale}`
      await reloadAll()
    } else syncMsg.value = res.state === 'pending' ? '同步服务暂不可用，请稍后重试' : '同步失败，请稍后重试'
  } catch {
    syncMsg.value = '同步失败，请稍后重试'
  } finally {
    syncing.value = false
  }
}

const externals = ref<ExternalModel[]>([])
async function ensureExternals(force = false) {
  if (externals.value.length && !force) return
  try {
    const r = await listExternalModels({ limit: 500 })
    const raw = (r as unknown as { Data?: ExternalModel[]; data?: ExternalModel[] })
    externals.value = raw.Data || raw.data || []
  } catch { externals.value = [] }
}
// 组 ref → 售价（外部模型 BoundInternalRef == 组 ref；null = 未定价）
const groupPrice = computed(() => {
  const m: Record<string, { In: number; Out: number } | null> = {}
  for (const g of gw.value?.groups || []) {
    const e = externals.value.find((x) => (x.BoundInternalRef || '') === g.ref)
    m[g.ref] = e ? { In: Number(e.SaleRates?.Input ?? 0), Out: Number(e.SaleRates?.Output ?? 0) } : null
  }
  return m
})

type Sel = { kind: string; ref: string; data: Record<string, unknown> }
const sel = ref<Sel | null>(null)
const drawer = ref(false)
const saving = ref(false)
const pricing = reactive<Record<string, unknown>>({ SaleRates: { Input: 0, Output: 0, CacheRead: 0 }, TimeConfig: null, ContextTiers: null })
const costRates = reactive<Record<string, number>>({ input: 0, output: 0, cache_read: 0 })
// v2 成本价（四段，人民币/百万 token）；costMode 决定编辑器与保存走的接口。
const costMode = ref<'legacy' | 'v2'>('legacy')
const costV2 = reactive<{ Input: number; Output: number; CacheRead: number; CacheWrite: number }>({
  Input: 0, Output: 0, CacheRead: 0, CacheWrite: 0,
})
const costName = ref('')

async function openNode(s: Sel) {
  sel.value = s; drawer.value = true
  // 换节点先清补收状态，别把上一组的结果/报错带过来
  unpricedCount.value = 0; rebillDone.value = null; rebillError.value = ''; checkToken++
  if (s.kind === 'group') {
    await ensureExternals()
    const m = externals.value.find((x) => (x.BoundInternalRef || '') === s.ref)
    const rates = (m?.SaleRates || {}) as Record<string, number>
    Object.assign(pricing, {
      SaleRates: { Input: rates.Input ?? 0, Output: rates.Output ?? 0, CacheRead: rates.CacheRead ?? 0 },
      TimeConfig: m?.TimeConfig ?? null,
      ContextTiers: m?.ContextTiers ?? null,
    })
  }
  // 成本口径（group / model 都展示成本编辑器）：v2 读四段价，legacy 读三段价。
  // 画布 group 节点 data 不带成本字段，统一从接口 Items（internal_models 镜像）按 ref 回查。
  const im = data.value?.Items?.find((x) => x.Ref === s.ref)
  const pm = String(im?.PricingMode || s.data?.PricingMode || 'legacy')
  costMode.value = pm === 'v2' ? 'v2' : 'legacy'
  costName.value = String(s.data?.Name || im?.DisplayName || s.ref || '')
  if (costMode.value === 'v2') {
    const cp = (im?.CostPrices || s.data?.CostPrices || {}) as Record<string, number>
    costV2.Input = Number(cp.Input ?? 0)
    costV2.Output = Number(cp.Output ?? 0)
    costV2.CacheRead = Number(cp.CacheRead ?? 0)
    costV2.CacheWrite = Number(cp.CacheWrite ?? 0)
  } else {
    const cr = (im?.CostRates || s.data?.CostRates || {}) as Record<string, number>
    costRates.input = Number(cr.input ?? 0)
    costRates.output = Number(cr.output ?? 0)
    costRates.cache_read = Number(cr.cache_read ?? 0)
  }
}

async function savePrice() {
  if (!sel.value || sel.value.kind !== 'group') return
  const bound = externals.value.find((x) => (x.BoundInternalRef || '') === sel.value!.ref)
  // 该组已切到 v2 目录价：手动三段保存不会生效，引导去模型编辑页应用参考价/恢复三段。
  if (bound && bound.PricingMode === 'v2') {
    ElMessage.warning('该组已切换 v2 目录价，请在模型编辑页用「应用参考价」或「恢复三段口径」')
    return
  }
  // 组还没定价：保存会创建绑定到该组的外部模型（名称=组名），属于影响对外可用模型的高风险操作，先确认
  if (!bound) {
    const name = String(sel.value.data.Name || sel.value.ref)
    try {
      await ElMessageBox.confirm(
        `保存后将为「${name}」自动创建一个同名的对外模型，绑定到该路由组并应用当前售价；创建完成后客户端即可用该名称调用。是否继续？`,
        '自动创建对外模型',
        { confirmButtonText: '确认创建并保存', cancelButtonText: '取消', type: 'warning' },
      )
    } catch {
      return
    }
  }
  saving.value = true
  try {
    const m = bound
    if (m) {
      await updateExternalModel(m.ID, {
      ExternalName: m.ExternalName,
      Description: m.Description || '',
      Enabled: m.Enabled,
      SaleRates: pricing.SaleRates as Record<string, number>,
      TimeConfig: (pricing.TimeConfig as never) ?? null,
      ContextTiers: (pricing.ContextTiers as never) ?? null,
        Aliases: m.Aliases || [],
        BoundInternalRef: sel.value.ref,
        MagpieModel: sel.value.ref,
      } as never)
    } else {
      await createExternalModel({
        ExternalName: String(sel.value.data.Name || sel.value.ref),
        Description: '',
        Enabled: true,
        SaleRates: pricing.SaleRates as Record<string, number>,
        TimeConfig: (pricing.TimeConfig as never) ?? null,
        ContextTiers: (pricing.ContextTiers as never) ?? null,
        Aliases: [],
        BoundInternalRef: sel.value.ref,
        MagpieModel: sel.value.ref,
      } as never)
    }
    ElMessage.success('售价已保存')
    await ensureExternals(true)
    // 保存成功 → 检测该组历史 unpriced 账单：有则**留在抽屉里**引导补收，没有才按原行为关掉
    // （spencer 拍板的 B 方案交互顺序：先保存售价，再问要不要补收历史账）
    const n = await checkUnpricedAfterSave()
    if (n === 0) drawer.value = false
  } catch (e) { ElMessage.error('保存失败：' + (e instanceof Error ? e.message : String(e))) } finally { saving.value = false }
}

// ===== unpriced 账单补收 =====
//
// 检测方式（不改后端，全部用现成接口）：GET /admin/billings?Status=unpriced&Model=<组名形态>&Group=0
// 取 Total。两处口径缺口如实接受（补收接口按同一套候选链匹配，前端多检测只是提示数偏宽，
// 实际补收条数以返回的 Rebilled 为准）：
//   1. Model 是 external_model_name/auto_model_name 精确匹配，而补收扫描还要匹配组快照
//      display_name ↔ ref 双向 —— 快照缺失时前端数不到，补收却能算到；
//   2. 已补收的行 status 仍是 unpriced（原行只追加 error_message 标记）→ Size=200 拉一页
//      用行内 ErrorMessage 是否含「已补收:」剔除，超过 200 条不再往下翻（手动触发场景可接受）。
const unpricedCount = ref(0)
const unpricedChecking = ref(false)
let checkToken = 0 // 组切换竞态守卫：慢响应回来时别覆盖新组的检测结果

// groupNameForms 派生该组可能的全部名字形态（对齐后端 groupRefForms 的保守近似）。
// groupNames 拿不到时退回 ref 与去前缀组 id 两档（ref/id 与 auto slug 归一仍是主命中档）。
function groupNameForms(g: GwGroup): string[] {
  const out: string[] = []
  const add = (v: string) => { if (v && !out.includes(v)) out.push(v) }
  add(g.ref)
  add(g.ref.replace(/^group\//, ''))
  const m = /^auto\/(.+)$/.exec(g.ref)
  if (m) {
    add('group/auto-' + m[1])
    // magpie slug 近似：小写，[a-z0-9.-] 之外的字符替换为 '-'（与后端 groupSlug 同规则）
    add('group/auto-' + m[1].toLowerCase().replace(/[^a-z0-9.-]/g, '-'))
    add(m[1])
  }
  add(g.name)
  add(g.id)
  return out
}

async function countUnpricedFor(refStr: string): Promise<number> {
  const g = gw.value?.groups.find((x) => x.ref === refStr)
  const forms = g ? groupNameForms(g) : [refStr, refStr.replace(/^group\//, '')]
  // 同一行会在多个名字形态下重复出现（ref / 组 id / display_name 指向同一批账单），按 BillingID 去重
  const seen = new Set<string>()
  let n = 0
  for (const name of forms) {
    const res = await listBillings({ Status: 'unpriced', Model: name, Page: 1, Size: 200, Group: 0 }, '/admin')
    const rows: AdminBillingItem[] = res.Data?.List || []
    for (const r of rows) {
      if (seen.has(r.BillingID)) continue
      seen.add(r.BillingID)
      // Total 含已补收行（补收不改 status，只在 ErrorMessage 追加标记），必须逐行剔除
      if ((r.ErrorMessage || '').includes('已补收:')) continue
      n++
    }
    if (rows.length >= 200) break // 该形态已超一页，手动触发场景不再深翻
  }
  return n
}

async function checkUnpricedAfterSave(): Promise<number> {
  const refStr = sel.value?.ref || ''
  if (!refStr) return 0
  unpricedCount.value = 0
  rebillDone.value = null // 新检测周期作废上一轮结果/报错（同一抽屉里连续保存的场景）
  rebillError.value = ''
  unpricedChecking.value = true
  const token = ++checkToken
  try {
    const n = await countUnpricedFor(refStr)
    if (token === checkToken && sel.value?.ref === refStr) unpricedCount.value = n
    return unpricedCount.value
  } catch { unpricedCount.value = 0; return 0 } finally {
    if (token === checkToken) unpricedChecking.value = false
  }
}

const rebilling = ref(false)
// 补收成功后的展示数据（条数/金额/新单号，全部来自后端返回）
const rebillDone = ref<RebillResult | null>(null)
// 后端拒绝原因（Message 中文文案 + Reason 机器键，两者都展示）
const rebillError = ref('')

const REBILL_REASON_TEXT: Record<string, string> = {
  rebill_group_unpriced: '该组当前没有可用的售价口径，请先绑定售价后再补收',
  // 行级真键——取值以 rebill_handler.go 的常量为准（Owl P1：rebill.go 里 RebillRowFailure
  // 的注释键是错的，前端曾照抄导致映射全死；键值只认 handler 实码）。
  // 触发点见 rebill.go：rebill_row_unresolvable=解析不到售价/缺 user_id(357/362)、
  // rebill_no_wallet=用户无钱包(341)、rebill_broken_row=扫描层毒行(187)、
  // rebill_record_error=计费落库(423)、rebill_already_rebilled=幂等撞号 23505(421)。
  rebill_row_unresolvable: '按当前配置仍解析不到该行售价或用户归属，未补收',
  rebill_no_wallet: '该行用户没有积分钱包，无法扣款（开通钱包后可重放补齐）',
  rebill_broken_row: '该行原始数据损坏，无法计价，未补收',
  rebill_record_error: '计费或落库出错，未补收',
  rebill_already_rebilled: '该行此前已被补收过，本次不重复补收',
  // 兜底：后端未来新增键时展示原文 Message，不吞掉
}

async function runRebill() {
  if (!sel.value || rebilling.value) return
  const refStr = sel.value.ref
  const n = unpricedCount.value
  try {
    await ElMessageBox.confirm(
      // Owl P3：N 是前端预估，弹窗必须写明「预计」，实际条数与金额以后端返回为准（防授权歧义）
      `将为「${String(sel.value.data.Name || refStr)}」按当前售价预计补收 ${n} 条，实际条数与金额以处理结果为准；补收将从对应用户余额扣款，原有未定价账单保持不变。是否继续？`,
      '按当前售价补收',
      { confirmButtonText: '确认补收', cancelButtonText: '取消', type: 'warning' },
    )
  } catch { return } // 用户取消
  rebilling.value = true
  rebillDone.value = null
  rebillError.value = ''
  try {
    const res = await rebillUnpriced(refStr)
    rebillDone.value = res.Data
    unpricedCount.value = 0
    ElMessage.success(`补收完成：${res.Data?.Rebilled ?? 0} 条`)
  } catch (e) {
    const err = e as ApiError
    const byReason = err.reason ? REBILL_REASON_TEXT[err.reason] : ''
    rebillError.value = byReason ? `${byReason}（${err.message}）` : (err.message || '补收失败')
  } finally { rebilling.value = false }
}

// models.dev 参考价套用到售价表单（只覆盖目录给出的价段，其余保留原值）
function onApplyCatalog(rates: Record<string, number>) {
  const cur = (pricing.SaleRates as Record<string, number>) || {}
  pricing.SaleRates = { ...cur, ...rates }
  ElMessage.success('已套用 models.dev 参考价')
}

async function saveCost() {
  if (!sel.value) return
  saving.value = true
  try {
    if (costMode.value === 'v2') {
      await updateInternalCostV2(sel.value.ref, { ...costV2 })
    } else {
      await updateInternalCostRates(sel.value.ref, { input: costRates.input, output: costRates.output, cache_read: costRates.cache_read })
    }
    ElMessage.success('成本价已保存')
    drawer.value = false
  } catch (e) { ElMessage.error('保存失败：' + (e instanceof Error ? e.message : String(e))) } finally { saving.value = false }
}

// 清除 v2 成本价，显式回到旧三段口径。
async function revertCostLegacy() {
  if (!sel.value) return
  try {
    await ElMessageBox.confirm('将清除 v2 成本价并回到旧三段口径。确认恢复？', '恢复三段口径', {
      confirmButtonText: '恢复', cancelButtonText: '取消', type: 'warning',
    })
  } catch { return }
  saving.value = true
  try {
    await revertInternalCostV2(sel.value.ref)
    ElMessage.success('已恢复旧三段口径')
    costMode.value = 'legacy'
    drawer.value = false
    await loadTopology()
  } catch (e) { ElMessage.error('恢复失败：' + (e instanceof Error ? e.message : String(e))) } finally { saving.value = false }
}

const lastSync = computed(() => (data.value?.SyncedAt ? fmtDateTime(data.value.SyncedAt) : '—'))
// 抽屉宽度：窄屏占满视口，桌面固定 560px
const drawerSize = 'min(560px, 100vw)'
const selKindLabel = computed(() => {
  const m: Record<string, string> = { account: '账号', provider: '供应商', model: '对内模型', group: '路由组（售价）' }
  return m[sel.value?.kind || ''] || '节点'
})
</script>

<template>
  <div class="tp">
    <div class="bar">
      <span class="brand"><i></i>拓扑</span>
      <span class="tip">账号 → 供应商 → 路由组 / AUTO → 对外模型（只读）</span>
      <span class="sp" />
      <span class="live"><em>最后同步</em><b>{{ lastSync }}</b></span>
      <span v-if="syncMsg" class="tip">{{ syncMsg }}</span>
      <button type="button" @click="runSync">同步</button>
      <button type="button" @click="reloadAll">刷新</button>
    </div>

    <div v-if="topoState === 'loading' || gwState === 'loading'" class="tp-state">
      <el-icon class="is-loading" aria-hidden="true"><Loading /></el-icon>
      <span>正在加载拓扑数据与网关视图…</span>
    </div>
    <div v-else-if="topoState === 'error' || gwState === 'error'" class="tp-state tp-state-col">
      <div v-if="topoState === 'error'" class="state-block">
        <div class="state-title">拓扑数据加载失败</div>
        <ErrorBubble :message="topoError.message || '请求失败'" :request-id="topoError.requestId" />
        <el-button size="small" @click="retryTopology">重试拓扑</el-button>
      </div>
      <div v-if="gwState === 'error'" class="state-block">
        <div class="state-title">网关视图加载失败</div>
        <ErrorBubble :message="gwError.message || '请求失败'" :request-id="gwError.requestId" />
        <el-button size="small" @click="loadGateway">重试网关视图</el-button>
      </div>
    </div>
    <div v-else-if="topoState === 'pending'" class="tp-state tp-empty">拓扑数据暂未开放，请稍后重试。</div>
    <div v-else-if="topoEmpty" class="tp-state tp-empty">还没有拓扑数据，点击「同步」从上游拉取。</div>
    <div v-else-if="gwState === 'pending'" class="tp-state tp-empty">网关视图暂不可用，请稍后重试。</div>
    <div v-else-if="gwState === 'empty'" class="tp-state tp-empty">网关视图暂无模型与路由组，点击「刷新」或「同步」后重试。</div>
    <div v-else class="tp-canvas">
      <TopologyCanvas v-if="data && gw" :view="data" :gw="gw" :group-price="groupPrice" @select="openNode" />
    </div>

    <el-drawer v-model="drawer" :title="selKindLabel" :size="drawerSize" direction="rtl">
      <template v-if="sel">
        <div v-if="sel.kind === 'group'">
          <div class="ro-row"><span>路由组</span><b>{{ sel.data.Name }}</b></div>
          <ModelPricing v-model="pricing" show-rates-key="SaleRates" title="售价">
            <template #title-extra>
              <el-button size="small" @click="catalogRef?.open()">从 models.dev 获取参考价</el-button>
            </template>
          </ModelPricing>
          <el-button type="primary" :loading="saving" style="width:100%" @click="savePrice">保存售价</el-button>

          <!-- unpriced 补收（保存成功且检测到 N 条才出现；条数来自账单列表统计，金额/条数结果以后端返回为准） -->
          <div v-if="unpricedChecking" class="rebill">
            <span class="rebill-hint">正在检测历史未定价账单…</span>
          </div>
          <div v-else-if="rebillDone" class="rebill">
            <div class="rebill-title">✓ 补收完成</div>
            <div class="rebill-row"><span>补收条数</span><b>{{ rebillDone.Rebilled }}</b></div>
            <div class="rebill-row"><span>金额合计</span><b>{{ rebillDone.TotalCredits }} 积分</b></div>
            <div v-if="rebillDone.AlreadyMarked > 0" class="rebill-row"><span>此前已补收（跳过）</span><b>{{ rebillDone.AlreadyMarked }} 条</b></div>
            <div class="rebill-ids">
              <span>新账单</span>
              <code v-for="id in rebillDone.NewBillingIDs" :key="id">{{ id }}</code>
              <span v-if="!rebillDone.NewBillingIDs?.length" class="rebill-none">无（可能全部已被补收过）</span>
            </div>
            <!-- 部分失败（毒行不堵整批）：失败行与成功条数并列展示，防止运营误判全部成功 -->
            <div v-if="rebillDone.Failed?.length" class="rebill-failed">
              <div class="rebill-failed-title">{{ rebillDone.Failed.length }} 条未能补收</div>
              <div v-for="f in rebillDone.Failed" :key="f.BillingID" class="rebill-fail-row">
                <span class="rebill-fail-id">{{ f.BillingID }}</span>
                <span class="rebill-fail-txt">{{ REBILL_REASON_TEXT[f.Reason] || f.Message }}</span>
              </div>
              <div v-for="f in rebillDone.Failed.filter((x) => REBILL_REASON_TEXT[x.Reason])" :key="'m' + f.BillingID" class="rebill-fail-msg">详细说明：{{ f.Message }}</div>
            </div>
          </div>
          <div v-else-if="rebillError" class="rebill">
            <div class="rebill-title rebill-fail">补收失败</div>
            <p class="rebill-note">{{ rebillError }}</p>
          </div>
          <div v-else-if="unpricedCount > 0" class="rebill">
            <div class="rebill-title">检测到 {{ unpricedCount }} 条未定价账单</div>
            <p class="rebill-note">按当前售价为这批历史账单补开新账单，将从对应用户余额扣款；原有账单保持不变。</p>
            <el-button type="warning" :loading="rebilling" style="width:100%" @click="runRebill">
              检测到 {{ unpricedCount }} 条未定价账单，按当前售价补收？
            </el-button>
            <el-button
              size="small"
              text
              type="primary"
              style="width:100%;margin:6px 0 0"
              @click="$router.push({ path: '/admin/billings', query: { status: 'unpriced', model: String(sel.data.Name || sel.ref) } })"
            >
              去账单页查看未定价账单
            </el-button>
          </div>
        </div>
        <div v-if="sel.kind === 'model' || sel.kind === 'group'" class="cost-editor">
          <div class="ro-row"><span>对内模型</span><b>{{ costName }}</b></div>
          <div class="sec">
            成本价（成本口径，用于算毛利）
            <el-tag v-if="costMode === 'v2'" size="small" type="success" effect="light" style="margin-left:8px">v2 目录价</el-tag>
          </div>
          <div v-if="costMode === 'v2'" class="rates">
            <label class="rate"><span>input</span><el-input-number v-model="costV2.Input" :min="0" :step="0.01" /></label>
            <label class="rate"><span>output</span><el-input-number v-model="costV2.Output" :min="0" :step="0.01" /></label>
            <label class="rate"><span>cache_read</span><el-input-number v-model="costV2.CacheRead" :min="0" :step="0.01" /></label>
            <label class="rate"><span>cache_write</span><el-input-number v-model="costV2.CacheWrite" :min="0" :step="0.01" /></label>
          </div>
          <div v-else class="rates">
            <label class="rate"><span>input</span><el-input-number v-model="costRates.input" :min="0" :step="0.01" /></label>
            <label class="rate"><span>output</span><el-input-number v-model="costRates.output" :min="0" :step="0.01" /></label>
            <label class="rate"><span>cache_read</span><el-input-number v-model="costRates.cache_read" :min="0" :step="0.01" /></label>
          </div>
          <el-button type="primary" :loading="saving" style="width:100%" @click="saveCost">保存成本价</el-button>
          <el-button v-if="costMode === 'v2'" type="warning" plain :loading="saving" style="width:100%;margin:8px 0 0" @click="revertCostLegacy">
            恢复三段口径
          </el-button>
        </div>
        <div v-else-if="sel.kind !== 'group'" class="ro">
          <div class="ro-row"><span>名称</span><b>{{ sel.data.Name || sel.data.Account || sel.ref }}</b></div>
          <p class="ro-hint">只读：这一层由网关同步。</p>
        </div>
      </template>
      <ModelPriceCatalog ref="catalogRef" :model-name="String(sel?.data?.Name || sel?.ref || '')" label="售价" @apply="onApplyCatalog" />
    </el-drawer>
  </div>
</template>

<style scoped>
.tp { display: flex; flex-direction: column; height: calc(100vh - 92px); }
.bar { display: flex; align-items: center; gap: 10px; padding: 9px 14px; border: 1px solid var(--line); border-radius: 10px; margin-bottom: 10px; font-size: 12px; color: var(--ink-3); flex-wrap: wrap; min-width: 0; }
.bar .tip { white-space: normal; }
.brand { display: flex; align-items: center; gap: 8px; color: var(--ink); font-weight: 600; font-size: 13px; white-space: nowrap; }
.brand i { width: 20px; height: 20px; border-radius: 6px; border: 1px solid var(--line-2); position: relative; background: linear-gradient(150deg, var(--panel-3), transparent); }
.brand i:after { content: ''; position: absolute; left: 50%; top: 50%; width: 3px; height: 3px; margin: -1.5px; border-radius: 50%; background: var(--acc-2); box-shadow: 0 0 6px var(--acc); }
.tip { font-size: 12px; padding: 3px 9px; border-radius: 11px; border: 1px solid var(--line); white-space: nowrap; }
.live { display: flex; align-items: baseline; gap: 6px; }
.live em { font-style: normal; font-size: 12px; letter-spacing: .6px; color: var(--ink-3); }
.live b { font-family: ui-monospace, Menlo, monospace; font-size: 12px; color: var(--ink); }
.sp { flex: 1; }
.bar button { height: 28px; padding: 0 10px; border-radius: 7px; border: 1px solid var(--line); background: var(--panel-2); color: var(--ink); font: inherit; font-size: 12px; cursor: pointer; }
.bar button:hover { background: var(--nav-hover); }
.tp-canvas { flex: 1; min-height: 0; border: 1px solid var(--line); border-radius: 10px; overflow: hidden; }
.tp-state { flex: 1; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 10px; padding: 24px; border: 1px solid var(--line); border-radius: 10px; color: var(--ink-3); font-size: 12px; text-align: center; }
.tp-state-col { justify-content: flex-start; align-items: stretch; text-align: left; }
.state-block { display: flex; flex-direction: column; gap: 8px; align-items: flex-start; padding: 10px 0; }
.state-title { font-size: 13px; font-weight: 600; color: var(--ink); }
.tp-empty { font-size: 13px; }
.ro-row { display: flex; justify-content: space-between; gap: 12px; padding: 7px 0; border-bottom: 1px solid var(--line); font-size: 12.5px; }
.ro-row span { color: var(--ink-3); }
.ro-hint { color: var(--ink-3); font-size: 12px; margin-top: 12px; }
.cost-editor { margin-top: 14px; padding-top: 12px; border-top: 1px dashed var(--line); }
.sec { font-size: 12px; color: var(--ink-3); margin: 10px 0 6px; letter-spacing: .5px; }
.rates { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; margin-bottom: 12px; }
.rate { display: flex; flex-direction: column; gap: 3px; font-size: 12px; color: var(--ink-3); }
.rebill { margin-top: 12px; padding: 10px 12px; border: 1px solid var(--line); border-radius: 9px; background: var(--tone-warn-bg); }
.rebill-title { font-size: 12.5px; font-weight: 600; color: var(--tone-warn-fg); margin-bottom: 4px; }
.rebill-title.rebill-fail { color: var(--tone-bad-fg); }
.rebill-hint { font-size: 12px; color: var(--ink-3); }
.rebill-note { font-size: 12px; color: var(--ink-3); margin: 4px 0 10px; line-height: 1.6; }
.rebill-row { display: flex; justify-content: space-between; font-size: 12px; padding: 3px 0; }
.rebill-row span { color: var(--ink-3); }
.rebill-row b { font-family: ui-monospace, Menlo, monospace; color: var(--ink); }
.rebill-ids { display: flex; flex-wrap: wrap; gap: 4px; margin-top: 6px; font-size: 12px; color: var(--ink-3); align-items: center; }
.rebill-ids code { font-family: ui-monospace, Menlo, monospace; padding: 1px 6px; border: 1px solid var(--line); border-radius: 5px; color: var(--ink); word-break: break-all; }
.rebill-none { color: var(--ink-3); }
/* 部分失败明细 */
.rebill-failed { margin-top: 8px; padding-top: 8px; border-top: 1px dashed var(--line); }
.rebill-failed-title { font-size: 12px; font-weight: 600; color: var(--tone-bad-fg); margin-bottom: 4px; }
.rebill-fail-row { display: flex; gap: 8px; align-items: baseline; font-size: 12px; padding: 2px 0; min-width: 0; }
.rebill-fail-id { font-family: ui-monospace, Menlo, monospace; color: var(--ink); flex-shrink: 0; word-break: break-all; }
.rebill-fail-txt { color: var(--tone-bad-fg); line-height: 1.5; }
.rebill-fail-msg { font-size: 12px; color: var(--ink-3); line-height: 1.5; word-break: break-all; }
</style>

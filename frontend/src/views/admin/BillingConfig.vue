<script setup lang="ts">
// 系统配置页（管理端）：本版本后端只开放计费口径（Billing）配置，因此只保留「计费」页签。
// 保存时只提交当前页签的字段（「不传 = 不改」）；保存/丢弃只作用于当前页签，不整体重载，
// 避免清空其他页签里尚未保存的修改（如抽屉保存全局默认值时保留计费标量的未保存编辑）。
// 离开路径（跳路由、刷新/关页面）仍会拦截未保存修改。
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { QuestionFilled, WarningFilled } from '@element-plus/icons-vue'
import {
  getSystemConfig,
  putSystemConfig,
  type BillingConfigData,
  type CostSample,
  type SystemConfigPayload,
  requestMagpieConsole,
} from '@/api/admin'
import { useAuthStore } from '@/stores/auth'
import ModelPricing from '@/components/ModelPricing.vue'
import ErrorBubble from '@/components/ErrorBubble.vue'

const loading = ref(false)
const saving = ref(false)
const errInfo = ref<{ message: string; requestId: string }>({ message: '', requestId: '' })

// ===== 计费页签 =====
const r = ref<number>(1000)
const cnyRate = ref<number>(6.8) // USD/CNY 汇率（仅用于 models.dev 美元参考价折算）
const creditValue = ref<string>('') // 积分价值 V=R/1e6，只读
const billingBase = ref<BillingConfigData | null>(null)
// 路由成本比较样值（routing.cost_sample，由后端以 Billing.CostSample 键保存）
const costSample = ref<CostSample>({ input: 10000, cache_read: 9000, output: 1000 })
const DEFAULT_TIME_CONFIG = { Timezone: 'Asia/Shanghai', Default: 1, Periodic: [], Overrides: [] }

// 保存/丢弃的对照基线：只覆盖本页签可直接编辑的标量字段
const savedBilling = ref({ R: 1000, CnyRate: 6.8, CostSample: { input: 10000, cache_read: 9000, output: 1000 } as CostSample })

// 全局时段/分档默认值抽屉
const fallbackOpen = ref(false)
const fallbackSaving = ref(false)
const fallbackErr = ref<{ message: string; requestId: string }>({ message: '', requestId: '' })
const fallbackModel = ref<Record<string, any>>({ TimeConfig: null, ContextTiers: null })

// ===== 代理侧管理台 =====
// 只有 ADMIN 才看得到入口（路由本身也已限管理员，这里再判一次，避免以后挪到公共页时漏掉）。
const auth = useAuthStore()
const isAdmin = computed(() => auth.role === 'ADMIN')
const magpieBusy = ref(false)
const magpieHint = ref('')
// 代理侧是否已接入：由 GET /admin/configs/system 的 MagpieAvailable 首屏告知，
// 未接入时不露出可点击入口，也不发 magpie-access 请求去探测（避免 503 与控制台错误）。
const magpieAvailable = ref(false)
const magpieUnavailable = ref(false)
const magpieUrl = ref('')
// 管理台里能直接看到上游渠道与**明文凭据**，所以入口要显式提示，而不是一个无说明的按钮。
async function openMagpieConsole() {
  if (magpieBusy.value || magpieUnavailable.value || !magpieAvailable.value) return
  // 先判断可用性再动作：未接入（503）时不打开空白页签，也不继续露出可点击按钮
  magpieBusy.value = true
  magpieHint.value = ''
  try {
    const res = await requestMagpieConsole()
    const url = res.Data.Url
    magpieUrl.value = url
    const tab = window.open(url, '_blank')
    if (tab) {
      tab.opener = null
    } else {
      magpieHint.value = '浏览器拦截了新窗口，请允许弹窗后重试，或点击下方链接打开。'
    }
  } catch (e) {
    const err = e as { status?: number; message?: string }
    if (err.status === 503) {
      magpieUnavailable.value = true
      magpieHint.value = '代理侧管理台暂未接入，请先在代理侧完成部署与接入。'
    } else {
      magpieHint.value = err.message || '打开管理台失败'
    }
  } finally {
    magpieBusy.value = false
  }
}

// ===== 提交载荷 + 脏判定 =====
const billingPayload = computed(() => ({
  R: r.value,
  CnyRate: cnyRate.value,
  ContextTiers: billingBase.value?.ContextTiers ?? [],
  TimeConfig: billingBase.value?.TimeConfig ?? DEFAULT_TIME_CONFIG,
  CostSample: costSample.value,
}))
// 页面上可直接编辑的字段（时段/分档默认值在抽屉内即时保存，不参与本页签脏判定）
const editableBilling = computed(() => ({
  R: r.value,
  CnyRate: cnyRate.value,
  CostSample: costSample.value,
}))
const isBillingDirty = computed(
  () => JSON.stringify(editableBilling.value) !== JSON.stringify(savedBilling.value),
)
const anyDirty = computed(() => isBillingDirty.value)

// ===== 读取 =====
function applyBilling(b: BillingConfigData) {
  billingBase.value = b
  r.value = Number(b.R)
  const c = Number(b.CNYRate)
  if (c > 0) cnyRate.value = c
  const cv = Number(b.CreditValue)
  if (!isNaN(cv)) creditValue.value = `1 积分 = ¥${cv}（R ÷ 1,000,000）`
  const cs = b.CostSample
  if (cs) {
    costSample.value = {
      input: Number(cs.input) || 0,
      cache_read: Number(cs.cache_read) || 0,
      output: Number(cs.output) || 0,
    }
  }
  savedBilling.value = JSON.parse(JSON.stringify(editableBilling.value))
}

async function load() {
  loading.value = true
  errInfo.value = { message: '', requestId: '' }
  try {
    const res = await getSystemConfig()
    applyBilling(res.Data.Billing)
    magpieAvailable.value = res.Data.MagpieAvailable === true
  } catch (e: any) {
    errInfo.value = { message: e?.message, requestId: e?.requestId }
  } finally {
    loading.value = false
  }
}
onMounted(load)

// ===== 本页签保存 / 丢弃（只影响计费页签，不重载其他状态）=====
function validateBilling(): string | null {
  if (!r.value || r.value <= 0) return 'R 值必须为正数'
  if (!cnyRate.value || cnyRate.value <= 0) return '汇率必须为正数'
  return null
}

async function saveBilling() {
  const bad = validateBilling()
  if (bad) {
    ElMessage.warning(bad)
    return
  }
  if (!isBillingDirty.value) {
    ElMessage.info('本页签没有需要保存的修改')
    return
  }
  const payload: SystemConfigPayload = { Billing: billingPayload.value }
  saving.value = true
  errInfo.value = { message: '', requestId: '' }
  try {
    const res = await putSystemConfig(payload)
    // Affected = 实际写入的键数；不按 1 判断成功
    ElMessage.success(`已保存（本次写入 ${res.Data?.Affected ?? 0} 个键）`)
    // 只把本页签基线推进到刚保存的值，不整体重载，避免清空其他页签未保存的修改
    savedBilling.value = JSON.parse(JSON.stringify(editableBilling.value))
    creditValue.value = `1 积分 = ¥${Number((r.value / 1_000_000).toFixed(6))}（R ÷ 1,000,000）`
  } catch (e: any) {
    errInfo.value = { message: e?.message, requestId: e?.requestId }
  } finally {
    saving.value = false
  }
}

function discardBilling() {
  const base = savedBilling.value
  r.value = base.R
  cnyRate.value = base.CnyRate
  costSample.value = { ...base.CostSample }
  ElMessage.info('已丢弃本页签未保存的修改')
}

// ===== 离开守卫：跳路由 =====
onBeforeRouteLeave(async () => {
  if (!anyDirty.value) return true
  try {
    await ElMessageBox.confirm('计费配置还有未保存的修改，离开后将丢弃。', '未保存的修改', {
      confirmButtonText: '离开并丢弃',
      cancelButtonText: '留在本页',
      type: 'warning',
    })
    return true
  } catch {
    return false
  }
})

// ===== 离开守卫：刷新 / 关闭页面 =====
function onBeforeUnload(e: BeforeUnloadEvent) {
  if (!anyDirty.value) return
  e.preventDefault()
  e.returnValue = '' // Chrome 需要设置该字段才会弹原生确认
}
onMounted(() => window.addEventListener('beforeunload', onBeforeUnload))
onUnmounted(() => window.removeEventListener('beforeunload', onBeforeUnload))

// ===== 全局时段/分档默认值抽屉（属于计费页签的字段）=====
async function openFallback() {
  fallbackOpen.value = true
  fallbackErr.value = { message: '', requestId: '' }
  try {
    const res = await getSystemConfig()
    const tc = res.Data.Billing.TimeConfig as any
    const tiers = res.Data.Billing.ContextTiers || []
    fallbackModel.value = {
      TimeConfig: tc && tc.Periodic ? tc : null,
      ContextTiers: tiers.length ? tiers : null,
    }
  } catch (e: any) {
    fallbackErr.value = { message: e?.message, requestId: e?.requestId }
  }
}

async function saveFallback() {
  fallbackSaving.value = true
  fallbackErr.value = { message: '', requestId: '' }
  try {
    // 抽屉只改计费块里的时段/分档：仍然只提交 Billing 一块
    await putSystemConfig({
      Billing: {
        ContextTiers: fallbackModel.value.ContextTiers || [],
        TimeConfig: fallbackModel.value.TimeConfig || DEFAULT_TIME_CONFIG,
      },
    })
    ElMessage.success('全局时段/分档默认值已保存')
    fallbackOpen.value = false
    // 只刷新抽屉负责的字段，不覆盖计费页签里尚未保存的 R / 汇率 / 样值修改
    try {
      const res = await getSystemConfig()
      if (billingBase.value) {
        billingBase.value = {
          ...billingBase.value,
          TimeConfig: res.Data.Billing.TimeConfig ?? billingBase.value.TimeConfig,
          ContextTiers: res.Data.Billing.ContextTiers ?? billingBase.value.ContextTiers,
        }
      }
    } catch {
      // 保存已成功；刷新失败时保留本地值，下次进入页面会重新读取
    }
  } catch (e: any) {
    fallbackErr.value = { message: e?.message, requestId: e?.requestId }
  } finally {
    fallbackSaving.value = false
  }
}
</script>

<template>
  <div class="page-container system-page">
    <div class="system-body">
      <div v-loading="loading" class="card config-card">
        <el-tabs model-value="billing" class="cfg-tabs">
          <el-tab-pane name="billing">
            <template #label>
              <span class="tab-label">计费<i v-if="isBillingDirty" class="dirty-dot" /></span>
            </template>

            <div class="config-block">
              <div class="block-title">积分换算</div>
              <div class="block-desc">token 计费换算底数与积分价值。R 值决定积分余额量级，积分价值由 R 推导、不可单独修改。</div>

              <div class="form-row">
                <span class="label">R 值（token 缩小分母）</span>
                <el-input-number v-model="r" :min="1" :step="100" />
                <el-tooltip
                  content="token 缩小分母：决定积分余额量级与积分价值。扣费积分 = Σ(token × 倍率) × 时段/分档系数 ÷ R。R 越大，余额数字越小、单次消耗积分越精细。修改只影响之后产生的调用，历史账单不变。"
                  placement="top"
                >
                  <el-icon class="hint-icon" aria-hidden="true"><QuestionFilled /></el-icon>
                </el-tooltip>
              </div>

              <div class="form-row">
                <span class="label">积分价值（只读）</span>
                <span class="static-value">{{ creditValue || '由 R 值推导…' }}</span>
              </div>
            </div>

            <el-divider />

            <div class="config-block">
              <div class="block-title">汇率换算</div>
              <div class="block-desc">仅用于 models.dev 参考价折算：把外部美元报价按汇率换算成倍率后供参考填充。供应商以人民币报价时无需汇率。</div>
              <div class="form-row">
                <span class="label">USD/CNY 汇率</span>
                <el-input-number v-model="cnyRate" :min="0.0001" :precision="4" :step="0.1" />
              </div>
            </div>

            <el-divider />

            <div class="config-block">
              <div class="block-title">计费默认值</div>
              <div class="block-desc">未配置模型级时段/分档的对外模型与渠道内部模型，按此全局默认计费。</div>
              <div class="form-row">
                <span class="label">全局时段/分档默认</span>
                <el-button @click="openFallback">维护默认值</el-button>
                <el-tooltip content="配置时段系数与上下文分档的全局默认值；抽屉保存后只更新这一项，不影响页面里其他未保存的修改。" placement="top">
                  <el-icon class="hint-icon" aria-hidden="true"><QuestionFilled /></el-icon>
                </el-tooltip>
              </div>
            </div>

            <el-divider />

            <div class="config-block">
              <div class="block-title">路由成本比较样值</div>
              <div class="block-desc">
                新会话创建时，以该样值用量代入各候选渠道的成本单价求和，比较「谁更便宜」来决定落点（同优先级内取最低成本）。仅用于路由选择，不参与实际计费。
              </div>
              <div class="form-row">
                <span class="label">输入 tokens</span>
                <el-input-number v-model="costSample.input" :min="0" :step="1000" />
              </div>
              <div class="form-row">
                <span class="label">缓存读 tokens</span>
                <el-input-number v-model="costSample.cache_read" :min="0" :step="1000" />
              </div>
              <div class="form-row">
                <span class="label">输出 tokens</span>
                <el-input-number v-model="costSample.output" :min="0" :step="100" />
              </div>
            </div>

            <div class="tab-actions">
              <span v-if="isBillingDirty" class="dirty-hint">本页签有未保存的修改</span>
              <el-button v-if="isBillingDirty" :disabled="saving" @click="discardBilling">丢弃修改</el-button>
              <el-button type="primary" :loading="saving" @click="saveBilling">保存计费配置</el-button>
            </div>
          </el-tab-pane>
        </el-tabs>

        <template v-if="isAdmin">
          <el-divider />
          <!-- 代理侧管理台：magpie 自己的 web 页面，经 nginx 子路径反代 + ADMIN 票据鉴权 -->
          <div class="config-block">
            <div class="block-title">代理侧管理台</div>
            <div class="block-desc">
              渠道选路、协议互译、上游凭据与用量都在代理侧配置，这里可以直接打开它的管理页面。
              入口每次点击都会换一张 8 小时有效的门票，过期回本页再点一次即可。
            </div>
            <el-alert
              type="warning"
              :closable="false"
              show-icon
              title="管理台里能看到上游明文凭据"
              description="只给管理员开。不要把它的页面链接转给别人——链接本身带着访问门票的会话。"
            />
            <div class="form-row magpie-row">
              <el-button
                v-if="magpieAvailable && !magpieUnavailable"
                type="primary"
                :loading="magpieBusy"
                @click="openMagpieConsole"
              >
                打开代理侧管理台
              </el-button>
              <el-link
                v-if="magpieUrl"
                :href="magpieUrl"
                target="_blank"
                rel="noopener noreferrer"
                type="primary"
              >
                打开代理侧管理台
              </el-link>
              <span v-if="!magpieAvailable" class="dirty-hint">代理侧管理台暂未接入，请先在代理侧完成部署与接入。</span>
              <span v-else-if="magpieHint" class="dirty-hint">{{ magpieHint }}</span>
            </div>
          </div>
        </template>

        <ErrorBubble
          v-if="errInfo.message || errInfo.requestId"
          :message="errInfo.message"
          :request-id="errInfo.requestId"
        />
      </div>
    </div>

    <!-- 全局时段/分档默认值 抽屉 -->
    <el-drawer v-model="fallbackOpen" title="全局时段/分档默认值" :size="'min(720px, 94vw)'">
      <div class="fallback-tip">
        <el-icon aria-hidden="true"><WarningFilled /></el-icon>
        当前积分换算 R 值：{{ r }}。这里仅维护时段系数与上下文分档（属「计费」页签的字段），保存后只更新这一项，不影响本页其他未保存的修改。
      </div>
      <ModelPricing v-if="fallbackOpen" v-model="fallbackModel" show-rates-key="" title="全局默认定价" />
      <ErrorBubble
        v-if="fallbackErr.message || fallbackErr.requestId"
        :message="fallbackErr.message"
        :request-id="fallbackErr.requestId"
      />
      <template #footer>
        <el-button @click="fallbackOpen = false">取消</el-button>
        <el-button type="primary" :loading="fallbackSaving" @click="saveFallback">保存全局默认</el-button>
      </template>
    </el-drawer>
  </div>
</template>

<style scoped>
.system-page {
  display: flex;
  flex-direction: column;
  min-height: 100%;
}
.system-body {
  flex: 1;
}
.config-card {
  padding: 20px 24px;
}
.config-block {
  margin-bottom: 4px;
}
.block-desc {
  color: var(--color-text-secondary);
  font-size: 13px;
  margin-bottom: 14px;
  line-height: 1.6;
}
.form-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
}
.magpie-row {
  margin-top: 12px;
}
.label {
  color: var(--color-text-secondary);
  font-size: 13px;
  min-width: 150px;
}
.static-value {
  color: var(--brand-primary);
  font-size: 13px;
  font-weight: 600;
}
.hint-icon {
  cursor: pointer;
  color: var(--color-text-secondary);
}
.tab-label {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.dirty-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--tone-warn-fg);
  display: inline-block;
}
.tab-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 12px;
  margin-top: 18px;
  padding-top: 14px;
  border-top: 1px solid var(--color-border);
}
.dirty-hint {
  color: var(--tone-warn-fg);
  font-size: 12px;
}
.fallback-tip {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  background: var(--note-info-bg);
  border: 1px dashed var(--note-info-border);
  color: var(--note-info-fg);
  font-size: 12px;
  padding: 8px 12px;
  border-radius: 6px;
  margin-bottom: 12px;
}

/* ≤640px：单列 + 正文 ≥14px（含表格、注记、徽标），标签不再占固定 150px */
@media (max-width: 640px) {
  .config-card {
    padding: 14px 14px;
  }
  .form-row {
    align-items: stretch;
    flex-direction: column;
    gap: 6px;
  }
  .label {
    min-width: 0;
    font-size: 14px;
  }
  .block-desc,
  .hint,
  .hint.warn,
  .static-value,
  .dirty-hint,
  .fallback-tip {
    font-size: 14px;
  }
  :deep(.el-tabs__item) {
    font-size: 14px;
  }
  :deep(.el-table) {
    font-size: 14px;
  }
  :deep(.el-button) {
    font-size: 14px;
  }
  .tab-actions {
    flex-direction: column;
    align-items: stretch;
  }
  .dirty-hint {
    text-align: right;
  }
}
</style>

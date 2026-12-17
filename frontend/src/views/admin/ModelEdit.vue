<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  listExternalModels,
  updateExternalModel,
  applyCatalog,
  revertSaleLegacy,
  type CatalogEntry,
  type CatalogPriceView,
  type ExternalModel,
} from '@/api/admin'
import { useUnsavedGuard } from '@/composables/useUnsavedGuard'
import ModelPricing from '@/components/ModelPricing.vue'
import ModelPriceCatalog from '@/components/ModelPriceCatalog.vue'
import StringListEditor from '@/components/StringListEditor.vue'
import ErrorBubble from '@/components/ErrorBubble.vue'

const route = useRoute()
const router = useRouter()
const id = String(route.params.id)

const loading = ref(false)
const saving = ref(false)
const reverting = ref(false)
const errInfo = ref<{ message: string; requestId: string }>({ message: '', requestId: '' })
// 当前生效售价口径：v2（sale_v2）/ legacy（旧三段）
const pricingMode = ref('legacy')
// v2 生效的四段价（编辑页回显现价，避免运营看不到当前按什么价收费）
const v2Prices = ref<CatalogPriceView | null>(null)

const form = reactive({
  ExternalName: '',
  Description: '',
  Enabled: true,
  // 别名：请求命中任一别名即解析到本模型（不出现在 /v1/models）
  Aliases: [] as string[],
})
const pricing = reactive<Record<string, any>>({
  SaleRates: { Input: 0, Output: 0, CacheRead: 0 },
  TimeConfig: null,
  ContextTiers: null,
})
const { markSaved } = useUnsavedGuard(() => JSON.stringify({ form, pricing }))

// models.dev 参考价市场（公共组件）
const catalogRef = ref<InstanceType<typeof ModelPriceCatalog> | null>(null)

// 数字格式化（diff 预览用）：最多 6 位小数
const fmtNum = (v: number) => String(Math.round((v || 0) * 1e6) / 1e6)

// 应用 models.dev 参考价：先 dry-run 取 diff 预览 → 人工确认 → 写 sale_v2。
// 不再把参考价直接合并进三段表单（旧列归档只读，避免「看着像改了、其实没生效」）。
async function onApplyCatalog(_partial: Record<string, number>, entry?: CatalogEntry) {
  if (!entry) return
  try {
    const preview = await applyCatalog(id, {
      DryRun: true,
      Provider: entry.Provider,
      ModelID: entry.ModelID,
    })
    const p = preview.Data
    const line = (label: string, b: number, a: number) =>
      `${label}：${fmtNum(b)} → ${fmtNum(a)}${b === a ? '（不变）' : ''}`
    const text = [
      `来源：${p.Source.Provider}/${p.Source.ModelID}`,
      `当前口径：${p.Mode === 'v2' ? 'v2 目录价' : '旧三段价'}`,
      '',
      line('输入', p.Before.Input, p.After.Input),
      line('输出', p.Before.Output, p.After.Output),
      line('缓存读', p.Before.CacheRead, p.After.CacheRead),
      line('缓存写', p.Before.CacheWrite, p.After.CacheWrite),
      '',
      '确认后写入 v2 售价（旧三段价归档只读，已配置的 multipliers 规则会保留）。',
    ].join('\n')
    await ElMessageBox.confirm(text, '确认应用 models.dev 参考价', {
      confirmButtonText: '确认应用',
      cancelButtonText: '取消',
      type: 'warning',
    })
    await applyCatalog(id, {
      DryRun: false,
      Provider: entry.Provider,
      ModelID: entry.ModelID,
    })
    ElMessage.success('已切换到 v2 售价')
    pricingMode.value = 'v2'
  } catch (e: any) {
    if (e === 'cancel' || e === 'close') return
    ElMessage.error(e?.message || '应用参考价失败')
  }
}

// 恢复旧三段口径（清除 sale_v2）
async function onRevertLegacy() {
  try {
    await ElMessageBox.confirm(
      '将清除 v2 售价并回到旧三段口径（sale_rates）。确认恢复？',
      '恢复三段口径',
      { confirmButtonText: '恢复', cancelButtonText: '取消', type: 'warning' },
    )
    reverting.value = true
    await revertSaleLegacy(id)
    ElMessage.success('已恢复旧三段口径')
    await loadModel()
  } catch (e: any) {
    if (e === 'cancel' || e === 'close') return
    ElMessage.error(e?.message || '恢复失败')
  } finally {
    reverting.value = false
  }
}

async function loadModel() {
  loading.value = true
  errInfo.value = { message: '', requestId: '' }
  try {
    const res = await listExternalModels()
    const row = (res.Data || []).find((m: ExternalModel) => m.ID === id)
    if (!row) {
      ElMessage.error('对外模型不存在')
      router.push('/admin/models')
      return
    }
    form.ExternalName = row.ExternalName
    form.Description = row.Description
    form.Enabled = row.Enabled
    form.Aliases = row.Aliases ? [...row.Aliases] : []
    pricing.SaleRates = { ...(row.SaleRates || {}) }
    pricing.TimeConfig = row.TimeConfig
    pricing.ContextTiers = row.ContextTiers
    pricingMode.value = row.PricingMode === 'v2' ? 'v2' : 'legacy'
    v2Prices.value = row.V2Prices ?? null
    markSaved()
  } catch (e: any) {
    errInfo.value = { message: e?.message, requestId: e?.requestId }
  } finally {
    loading.value = false
  }
}

// ---- 「从内部模型同步定价」能力已下线 ----
// 原实现读 `channel_models.CostRates`（渠道族成本层，0024 已删表、接口 410）。
// V2 的成本口径只有 ledger / amortized / none，不再有「按渠道成本同步售价」这一套；
// 售价维护改为：手填 / 「从 models.dev 获取参考价」两条路。

onMounted(loadModel)

async function onSubmit() {
  if (!form.ExternalName.trim()) return ElMessage.warning('请填写对外模型名称')

  saving.value = true
  errInfo.value = { message: '', requestId: '' }
  try {
    await updateExternalModel(id, {
      ExternalName: form.ExternalName.trim(),
      Description: form.Description.trim(),
      Enabled: form.Enabled,
      SaleRates: pricing.SaleRates,
      TimeConfig: pricing.TimeConfig,
      ContextTiers: pricing.ContextTiers,
      Aliases: form.Aliases,
    })
    ElMessage.success('对外模型已更新')
    markSaved()
    router.push('/admin/models')
  } catch (e: any) {
    errInfo.value = { message: e?.message, requestId: e?.requestId }
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="page-container">
    <div v-loading="loading" class="card">
      <el-form label-width="110px" class="me-grid">
        <el-form-item label="对外名称" required>
          <el-input v-model="form.ExternalName" />
        </el-form-item>
        <el-form-item label="描述">
          <el-input v-model="form.Description" placeholder="用途说明（可选）" />
        </el-form-item>
        <el-form-item label="启用"><el-switch v-model="form.Enabled" /></el-form-item>

        <el-form-item label="别名" class="span-2">
          <StringListEditor
            v-model="form.Aliases"
            placeholder="输入别名后回车（仅用于模型名解析，不出现在 /v1/models）"
          />
        </el-form-item>

        <div v-if="pricingMode === 'v2'" class="span-2">
          <el-alert
            type="success"
            :closable="false"
            show-icon
            title="当前为 v2 目录价（sale_v2）"
            description="手动三段价保存不会生效。用「从 models.dev 获取参考价」重新应用，或点「恢复三段口径」回到旧三段。"
          />
          <div v-if="v2Prices" class="v2-prices">
            <span>当前生效（人民币/百万 token）：</span>
            <span>input {{ v2Prices.Input }}</span>
            <span>output {{ v2Prices.Output }}</span>
            <span>cache_read {{ v2Prices.CacheRead }}</span>
            <span>cache_write {{ v2Prices.CacheWrite }}</span>
          </div>
          <div class="v2-actions">
            <el-button size="small" @click="catalogRef?.open()">从 models.dev 获取参考价</el-button>
            <el-button size="small" type="warning" plain :loading="reverting" @click="onRevertLegacy">
              恢复三段口径
            </el-button>
          </div>
        </div>

        <div v-else class="span-2">
          <ModelPricing
            :model-value="pricing"
            show-rates-key="SaleRates"
            title="售价"
            @update:model-value="Object.assign(pricing, $event)"
          >
            <template #title-extra>
              <el-button size="small" @click="catalogRef?.open()">
                从 models.dev 获取参考价
              </el-button>
            </template>
          </ModelPricing>
        </div>

        <el-form-item class="span-2 form-actions">
          <el-button type="primary" :loading="saving" @click="onSubmit">保存</el-button>
          <el-button @click="router.push('/admin/models')">取消</el-button>
        </el-form-item>
      </el-form>

      <ErrorBubble
        v-if="errInfo.message || errInfo.requestId"
        :message="errInfo.message"
        :request-id="errInfo.requestId"
      />
    </div>

    <!-- models.dev 参考价市场（公共组件） -->
    <ModelPriceCatalog
      ref="catalogRef"
      :model-name="form.ExternalName"
      label="售价"
      @apply="onApplyCatalog"
    />

  </div>
</template>

<style scoped>
/* 两列表单栅格 */
.me-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 0 28px;
}
.me-grid .span-2 {
  grid-column: 1 / -1;
}
@media (max-width: 900px) {
  .me-grid {
    grid-template-columns: 1fr;
  }
}
.form-actions {
  margin-top: 16px;
  border-top: 1px solid var(--color-border);
  padding-top: 16px;
}
.v2-actions {
  display: flex;
  gap: 8px;
  margin-top: 10px;
}
.v2-prices {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 16px;
  margin-top: 8px;
  font-size: 12px;
  color: var(--color-text-secondary);
  font-variant-numeric: tabular-nums;
}
/* 从内部模型同步定价 */
.sync-body {
  min-height: 120px;
}
.sync-row {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 12px;
}
.sync-label {
  font-size: 13px;
  color: var(--color-text-secondary);
  white-space: nowrap;
}
.sync-preview {
  border: 1px solid var(--color-border);
  border-radius: 8px;
  padding: 10px 12px;
  background: var(--panel-2);
}
.sp-title {
  font-size: 13px;
  font-weight: 600;
  margin-bottom: 8px;
}
.sp-rates {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 16px;
}
.sp-rate {
  font-size: 12px;
  color: var(--color-text-secondary);
  font-variant-numeric: tabular-nums;
}
.sp-meta {
  font-size: 12px;
  color: var(--color-text-secondary);
  margin-top: 8px;
}
</style>

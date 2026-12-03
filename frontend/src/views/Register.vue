<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { genCaptcha, register } from '@/api/auth'
import { useAuthStore } from '@/stores/auth'
import ErrorBubble from '@/components/ErrorBubble.vue'

const router = useRouter()
const auth = useAuthStore()

const formRef = ref()
const loading = ref(false)
const errMsg = ref('')
const errReqId = ref('')

const form = reactive({ username: '', password: '', nickname: '', captchaCode: '' })
// 图形验证码：注册前获取（公开接口），点击图片可刷新。
// ImageDataURI 是后端返回的完整 data URI，直接用作 img src，前端不再拼接前缀。
const captcha = ref<{ CaptchaID: string; ImageDataURI: string }>({ CaptchaID: '', ImageDataURI: '' })
const captchaLoading = ref(false)

// 口令强度校验：≥8 位且至少包含两类字符（小写/大写/数字/符号），与后端规则保持一致
function passwordClassCount(pwd: string): number {
  let lower = false, upper = false, digit = false, symbol = false
  for (const ch of pwd) {
    if (ch >= 'a' && ch <= 'z') lower = true
    else if (ch >= 'A' && ch <= 'Z') upper = true
    else if (ch >= '0' && ch <= '9') digit = true
    else symbol = true
  }
  return [lower, upper, digit, symbol].filter(Boolean).length
}

const rules = {
  username: [{ required: true, message: '请输入用户名', trigger: 'blur' }],
  password: [
    { required: true, message: '请输入密码', trigger: 'blur' },
    { min: 8, message: '密码至少 8 位', trigger: 'blur' },
    {
      validator: (_rule: unknown, value: string, cb: (err?: Error) => void) => {
        if (value && passwordClassCount(value) < 2) {
          cb(new Error('密码需至少包含字母、数字、符号中的两类'))
          return
        }
        cb()
      },
      trigger: 'blur',
    },
  ],
  captchaCode: [{ required: true, message: '请输入验证码', trigger: 'blur' }],
}

// 刷新验证码：captchaLoading 作并发防护，忽略重复点击
async function refreshCaptcha() {
  if (captchaLoading.value) return
  captchaLoading.value = true
  try {
    const res = await genCaptcha()
    captcha.value = res.Data
  } catch (e: any) {
    errMsg.value = e?.message || '验证码获取失败'
    errReqId.value = e?.requestId || ''
  } finally {
    captchaLoading.value = false
  }
}

async function onSubmit() {
  if (loading.value) return
  loading.value = true
  errMsg.value = ''
  errReqId.value = ''
  try {
    await formRef.value.validate()
  } catch {
    loading.value = false
    return
  }
  try {
    const res = await register({
      Username: form.username,
      Password: form.password,
      Nickname: form.nickname,
      CaptchaID: captcha.value.CaptchaID,
      CaptchaCode: form.captchaCode,
    })
    const d = res.Data
    // 注册成功即签发会话，直接进入控制台
    auth.setAuth(d.Token!, d.User!.Role, d.User!.Username, false, false)
    ElMessage.success('注册成功')
    router.push('/dev')
  } catch (e: any) {
    errMsg.value = e?.message || '注册失败'
    errReqId.value = e?.requestId || ''
    refreshCaptcha()
  } finally {
    loading.value = false
  }
}

onMounted(refreshCaptcha)
</script>

<template>
  <div class="register-page">
    <div class="aura" aria-hidden="true"></div>
    <div class="grid" aria-hidden="true"></div>

    <main class="register-main">
      <!-- 真实品牌标识：public/brand/lockup.svg，放在背景上、卡片之外 -->
      <img class="logo" src="/brand/lockup.svg" alt="灵枢 LingShu" />

      <div class="register-card">
        <div class="form-head">
          <div class="form-title">创建账号</div>
          <p class="form-sub">注册成功后即可进入控制台</p>
        </div>

        <el-form ref="formRef" :model="form" :rules="rules" size="large" @keyup.enter="onSubmit">
          <el-form-item prop="username">
            <el-input v-model="form.username" placeholder="用户名" clearable />
          </el-form-item>
          <el-form-item prop="password">
            <el-input v-model="form.password" type="password" placeholder="密码" show-password />
          </el-form-item>
          <div class="field-hint">密码需至少 8 位，且包含字母、数字、符号中的至少两类</div>
          <el-form-item prop="nickname">
            <el-input v-model="form.nickname" placeholder="昵称（选填）" clearable />
          </el-form-item>
          <el-form-item prop="captchaCode">
            <div class="captcha-row">
              <el-input v-model="form.captchaCode" placeholder="验证码" clearable @keyup.enter="onSubmit" />
              <div
                v-if="captcha.ImageDataURI"
                class="captcha-wrap"
                :class="{ 'is-loading': captchaLoading }"
                @click="refreshCaptcha"
              >
                <img class="captcha-img" :src="captcha.ImageDataURI" alt="验证码" />
                <!-- 默认不显示文字，悬停时出半透明蒙版提示刷新 -->
                <div class="captcha-mask">
                  <svg
                    viewBox="0 0 24 24"
                    width="15"
                    height="15"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="2"
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    aria-hidden="true"
                  >
                    <path d="M21 12a9 9 0 1 1-2.64-6.36" />
                    <path d="M21 3v6h-6" />
                  </svg>
                  点击刷新
                </div>
              </div>
              <span v-else class="captcha-placeholder" @click="refreshCaptcha">点击获取</span>
            </div>
          </el-form-item>
          <el-form-item>
            <el-button type="primary" class="submit-btn" :loading="loading" @click="onSubmit">注 册</el-button>
          </el-form-item>
        </el-form>

        <div class="back-login">
          <el-link type="info" @click="router.push('/login')">返回登录</el-link>
        </div>
        <ErrorBubble v-if="errMsg || errReqId" :message="errMsg" :request-id="errReqId" />
      </div>
    </main>
  </div>
</template>

<style scoped>
.register-page {
  position: relative;
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  background: #06080f;
  padding: 40px 20px;
  box-sizing: border-box;
}

/* 呼吸渐变光晕（与登录页一致） */
.aura {
  position: absolute;
  width: 120vmax;
  height: 120vmax;
  left: 50%;
  top: 50%;
  transform: translate(-50%, -50%);
  background: conic-gradient(
    from 0deg at 50% 50%,
    #4c6fe8 0%,
    #7b5cf0 18%,
    #101a30 32%,
    #06080f 45%,
    #06080f 55%,
    #101a30 68%,
    #4c6fe8 84%,
    #4c6fe8 100%
  );
  filter: blur(90px);
  opacity: 0.34;
  animation: breathe 14s ease-in-out infinite, spin 46s linear infinite;
  pointer-events: none;
}
@keyframes breathe {
  0%,
  100% {
    opacity: 0.24;
    transform: translate(-50%, -50%) scale(1);
  }
  50% {
    opacity: 0.46;
    transform: translate(-50%, -50%) scale(1.08);
  }
}
@keyframes spin {
  to {
    transform: translate(-50%, -50%) rotate(360deg) scale(1.04);
  }
}
.grid {
  position: absolute;
  inset: 0;
  background-image: linear-gradient(#ffffff08 1px, transparent 1px),
    linear-gradient(90deg, #ffffff08 1px, transparent 1px);
  background-size: 44px 44px;
  mask-image: radial-gradient(70% 60% at 50% 45%, #000 0%, transparent 100%);
  pointer-events: none;
}

.register-main {
  position: relative;
  z-index: 2;
  width: 100%;
  max-width: 420px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 22px;
}

/* 大号 Logo：放在背景上，不再塞进卡片 */
.logo {
  width: 300px;
  max-width: 82%;
  height: auto;
  display: block;
  filter: drop-shadow(0 12px 30px rgba(76, 111, 232, 0.35));
}

.register-card {
  width: 100%;
  padding: 28px 28px 22px;
  border-radius: 16px;
  border: 1px solid #26324a;
  background: linear-gradient(175deg, rgba(16, 23, 40, 0.92), rgba(9, 13, 21, 0.94));
  box-shadow: 0 40px 90px -46px #4c6fe8aa, inset 0 1px #ffffff0a;
  backdrop-filter: blur(10px);
}

.form-head {
  text-align: center;
  margin-bottom: 20px;
}
.form-title {
  font-size: 22px;
  font-weight: 800;
  color: var(--ink);
  letter-spacing: 0.3px;
}
.form-sub {
  margin: 8px 0 0;
  font-size: 12.5px;
  color: var(--ink-3);
}
.field-hint {
  margin: -4px 0 12px;
  font-size: 11.5px;
  line-height: 1.6;
  color: var(--ink-3);
}

:deep(.el-form-item) {
  margin-bottom: 16px;
}
:deep(.el-input__wrapper) {
  background: #0b101c;
  box-shadow: 0 0 0 1px #222c40 inset;
}
:deep(.el-input__inner) {
  color: var(--ink);
}

.captcha-row {
  display: flex;
  align-items: center;
  gap: 12px;
  width: 100%;
}
/* 验证码：白底 + 固定比例，PNG 透明底也能看清数字 */
.captcha-wrap {
  position: relative;
  width: 120px;
  height: 44px;
  border-radius: 9px;
  overflow: hidden;
  border: 1px solid #26324a;
  background: #fff;
  cursor: pointer;
  flex-shrink: 0;
}
.captcha-img {
  width: 100%;
  height: 100%;
  object-fit: contain;
  background: #fff;
  display: block;
}
.captcha-mask {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  background: rgba(6, 8, 15, 0.56);
  color: #fff;
  font-size: 12px;
  font-weight: 500;
  opacity: 0;
  transition: opacity 0.15s ease;
}
.captcha-wrap:hover .captcha-mask,
.captcha-wrap:focus-visible .captcha-mask {
  opacity: 1;
}
.captcha-wrap.is-loading {
  opacity: 0.6;
  cursor: not-allowed;
}
.captcha-placeholder {
  width: 120px;
  height: 44px;
  border-radius: 9px;
  border: 1px dashed #26324a;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 12px;
  color: var(--ink-3);
  cursor: pointer;
  flex-shrink: 0;
}

.submit-btn {
  width: 100%;
  height: 42px;
  border-radius: 9px;
  font-size: 14px;
  letter-spacing: 4px;
}

.back-login {
  margin-top: 14px;
  text-align: center;
}

@media (max-width: 520px) {
  .logo {
    width: 220px;
  }
  .register-card {
    padding: 22px 18px;
  }
}
</style>

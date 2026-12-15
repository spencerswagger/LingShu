// 主题切换：暗色 = <html class="dark">；亮色 = 无 class。
// 选择持久化到 localStorage；首次访问默认暗色（保持原有品牌观感）。
export type Theme = 'dark' | 'light'

const STORAGE_KEY = 'lingshu.theme'

export function getTheme(): Theme {
  const saved = localStorage.getItem(STORAGE_KEY)
  if (saved === 'dark' || saved === 'light') return saved
  return 'dark'
}

export function applyTheme(theme: Theme): void {
  const el = document.documentElement
  el.classList.toggle('dark', theme === 'dark')
  el.dataset.theme = theme
  localStorage.setItem(STORAGE_KEY, theme)
}

// 启动时应用主题（在 mount 之前调用，避免首屏闪烁）。
export function initTheme(): Theme {
  const theme = getTheme()
  const el = document.documentElement
  el.classList.toggle('dark', theme === 'dark')
  el.dataset.theme = theme
  return theme
}

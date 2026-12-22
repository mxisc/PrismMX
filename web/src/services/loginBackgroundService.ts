import type { LoginBackgroundConfig } from '../types'

export const CONSOLE_BACKGROUND_CACHE_KEY = 'prismmx_console_background_url'

export const DEFAULT_LOGIN_BACKGROUND_CONFIG: LoginBackgroundConfig = {
  customUrl: '',
}

export function sanitizeBackgroundUrl(raw?: string | null): string {
  return (raw ?? '').trim().replace(/["'\\\r\n]/g, '')
}

export function buildLoginBackgroundUrl(config: LoginBackgroundConfig): string {
  return sanitizeBackgroundUrl(config.customUrl)
}

export function readCachedConsoleBackgroundUrl(): string {
  if (typeof window === 'undefined') return ''
  try {
    return sanitizeBackgroundUrl(window.localStorage.getItem(CONSOLE_BACKGROUND_CACHE_KEY))
  } catch {
    return ''
  }
}

export function writeCachedConsoleBackgroundUrl(raw?: string | null) {
  if (typeof window === 'undefined') return
  const cleaned = sanitizeBackgroundUrl(raw)
  try {
    if (cleaned) {
      window.localStorage.setItem(CONSOLE_BACKGROUND_CACHE_KEY, cleaned)
    } else {
      window.localStorage.removeItem(CONSOLE_BACKGROUND_CACHE_KEY)
    }
  } catch {
    // Ignore storage quota or private-mode errors.
  }
}

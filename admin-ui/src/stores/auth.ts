import { defineStore } from 'pinia'

const BASE_URL_KEY = 'msggw.baseUrl'
const API_KEY_KEY = 'msggw.apiKey'
// Not a secret: kept across sessions so people don't retype it.
const OPERATOR_KEY = 'msggw.operator'

/** Name sent as the Basic auth username; the gateway records it in the activity log. */
export function cleanOperator(name: string): string {
  return name.replace(/[:\u0000-\u001f]/g, '').trim().slice(0, 64)
}

function base64Utf8(s: string): string {
  let bin = ''
  for (const b of new TextEncoder().encode(s)) bin += String.fromCharCode(b)
  return btoa(bin)
}

function normalizeBaseUrl(url: string): string {
  return url.trim().replace(/\/+$/, '')
}

export const useAuthStore = defineStore('auth', {
  state: () => ({
    baseUrl: normalizeBaseUrl(sessionStorage.getItem(BASE_URL_KEY) || ''),
    apiKey: sessionStorage.getItem(API_KEY_KEY) || '',
    operator: localStorage.getItem(OPERATOR_KEY) || '',
  }),
  getters: {
    isConnected: (s) => s.apiKey.length > 0,
    authHeader: (s) => `Basic ${base64Utf8(`${s.operator || 'apikey'}:${s.apiKey}`)}`,
    displayUrl: (s) => s.baseUrl || window.location.origin,
  },
  actions: {
    connect(baseUrl: string, apiKey: string, operator?: string) {
      this.baseUrl = normalizeBaseUrl(baseUrl)
      this.apiKey = apiKey.trim()
      this.operator = cleanOperator(operator ?? this.operator)
      if (this.operator) localStorage.setItem(OPERATOR_KEY, this.operator)
      else localStorage.removeItem(OPERATOR_KEY)
      sessionStorage.setItem(BASE_URL_KEY, this.baseUrl)
      sessionStorage.setItem(API_KEY_KEY, this.apiKey)
    },
    disconnect() {
      this.baseUrl = ''
      this.apiKey = ''
      sessionStorage.removeItem(BASE_URL_KEY)
      sessionStorage.removeItem(API_KEY_KEY)
    },
  },
})

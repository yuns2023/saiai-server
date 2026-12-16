import type { AdminDataImportPayload } from '@/types'
import { isSupportedPlatform } from '@/utils/platforms'

export interface UnsupportedImportAccount {
  /** 在导入文件 accounts[] 中的下标（从 0 开始） */
  index: number
  name: string
  platform: string
}

export type ImportPayloadCheck =
  | { ok: true; payload: AdminDataImportPayload }
  | { ok: false; unsupported: UnsupportedImportAccount[] }

function describePlatform(value: unknown): string {
  if (typeof value === 'string') return value || '(empty)'
  if (value === undefined) return '(missing)'
  return JSON.stringify(value) ?? String(value)
}

/**
 * 导入前检查 accounts[].platform：只要有一条不是受支持的平台，就整次拒绝并逐条列出，
 * 不静默丢弃。其余字段的校验仍交给后端。
 */
export function checkImportPayloadPlatforms(raw: unknown): ImportPayloadCheck {
  const accounts = raw && typeof raw === 'object' ? (raw as { accounts?: unknown }).accounts : undefined
  const unsupported: UnsupportedImportAccount[] = []
  if (Array.isArray(accounts)) {
    accounts.forEach((item, index) => {
      const record = item && typeof item === 'object' ? (item as Record<string, unknown>) : {}
      const platform = record.platform
      if (typeof platform === 'string' && isSupportedPlatform(platform)) return
      unsupported.push({
        index,
        name: typeof record.name === 'string' && record.name ? record.name : `#${index + 1}`,
        platform: describePlatform(platform)
      })
    })
  }
  if (unsupported.length > 0) return { ok: false, unsupported }
  // 平台字段已逐条确认；其余结构由后端校验。
  return { ok: true, payload: raw as AdminDataImportPayload }
}

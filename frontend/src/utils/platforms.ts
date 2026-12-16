import type { SupportedPlatform } from '@/types'

/**
 * Platforms that can still be created, edited, scheduled or picked in a form.
 * Historic data may carry other (retired) platform strings; readers show them as raw
 * text and never offer them for new writes.
 */
export const SUPPORTED_PLATFORMS: readonly SupportedPlatform[] = ['anthropic', 'openai']

export function isSupportedPlatform(platform: string | null | undefined): platform is SupportedPlatform {
  return !!platform && (SUPPORTED_PLATFORMS as readonly string[]).includes(platform)
}

/** Display label for a platform value read from the server (unknown values shown as-is). */
export function platformLabel(platform: string | null | undefined): string {
  if (platform === 'anthropic') return 'Anthropic'
  if (platform === 'openai') return 'OpenAI'
  return platform || ''
}

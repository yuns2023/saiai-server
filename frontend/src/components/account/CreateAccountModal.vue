<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.createAccount')"
    width="wide"
    @close="handleClose"
  >
    <!-- Step Indicator for OAuth accounts -->
    <div v-if="isOAuthFlow" class="mb-6 flex items-center justify-center">
      <div class="flex items-center space-x-4">
        <div class="flex items-center">
          <div
            :class="[
              'flex h-8 w-8 items-center justify-center rounded-full text-sm font-semibold',
              step >= 1 ? 'bg-primary-500 text-white' : 'bg-gray-200 text-gray-500 dark:bg-dark-600'
            ]"
          >
            1
          </div>
          <span class="ml-2 text-sm font-medium text-gray-700 dark:text-gray-300">{{
            t('admin.accounts.oauth.authMethod')
          }}</span>
        </div>
        <div class="h-0.5 w-8 bg-gray-300 dark:bg-dark-600" />
        <div class="flex items-center">
          <div
            :class="[
              'flex h-8 w-8 items-center justify-center rounded-full text-sm font-semibold',
              step >= 2 ? 'bg-primary-500 text-white' : 'bg-gray-200 text-gray-500 dark:bg-dark-600'
            ]"
          >
            2
          </div>
          <span class="ml-2 text-sm font-medium text-gray-700 dark:text-gray-300">{{
            oauthStepTitle
          }}</span>
        </div>
      </div>
    </div>

    <!-- Step 1: Basic Info -->
    <form
      v-if="step === 1"
      id="create-account-form"
      @submit.prevent="handleSubmit"
      class="space-y-5"
    >
      <div>
        <label class="input-label">{{ t('admin.accounts.accountName') }}</label>
        <input
          v-model="form.name"
          type="text"
          :required="!isAntigravity && !isGrok"
          class="input"
          :placeholder="isAntigravity ? t('admin.accounts.antigravity.namePlaceholder') : isGrok ? t('admin.accounts.grok.namePlaceholder') : t('admin.accounts.enterAccountName')"
          data-tour="account-form-name"
        />
        <p v-if="isAntigravity" class="input-hint" data-testid="antigravity-name-hint">
          {{ t('admin.accounts.antigravity.nameHint') }}
        </p>
        <p v-if="isGrok" class="input-hint" data-testid="grok-name-hint">
          {{ t('admin.accounts.grok.nameHint') }}
        </p>
      </div>
      <div>
        <label class="input-label">{{ t('admin.accounts.notes') }}</label>
        <textarea
          v-model="form.notes"
          rows="3"
          class="input"
          :placeholder="t('admin.accounts.notesPlaceholder')"
        ></textarea>
        <p class="input-hint">{{ t('admin.accounts.notesHint') }}</p>
      </div>

      <!-- Platform Selection - Segmented Control Style -->
      <div>
        <label class="input-label">{{ t('admin.accounts.platform') }}</label>
        <div class="mt-2 flex rounded-lg bg-gray-100 p-1 dark:bg-dark-700" data-tour="account-form-platform">
          <button
            type="button"
            @click="form.platform = 'anthropic'"
            :class="[
              'flex flex-1 items-center justify-center gap-2 rounded-md px-4 py-2.5 text-sm font-medium transition-all',
              form.platform === 'anthropic'
                ? 'bg-white text-orange-600 shadow-xs dark:bg-dark-600 dark:text-orange-400'
                : 'text-gray-600 hover:text-gray-900 dark:text-gray-400 dark:hover:text-gray-200'
            ]"
          >
            <Icon name="sparkles" size="sm" />
            Anthropic
          </button>
          <button
            type="button"
            @click="form.platform = 'openai'"
            :class="[
              'flex flex-1 items-center justify-center gap-2 rounded-md px-4 py-2.5 text-sm font-medium transition-all',
              form.platform === 'openai'
                ? 'bg-white text-green-600 shadow-xs dark:bg-dark-600 dark:text-green-400'
                : 'text-gray-600 hover:text-gray-900 dark:text-gray-400 dark:hover:text-gray-200'
            ]"
          >
            <svg
              class="h-4 w-4"
              fill="none"
              viewBox="0 0 24 24"
              stroke="currentColor"
              stroke-width="1.5"
            >
              <path
                stroke-linecap="round"
                stroke-linejoin="round"
                d="M3.75 13.5l10.5-11.25L12 10.5h8.25L9.75 21.75 12 13.5H3.75z"
              />
            </svg>
            OpenAI
          </button>
          <button
            v-if="antigravityPlatformEnabled"
            type="button"
            data-testid="platform-antigravity"
            @click="form.platform = 'antigravity'"
            :class="[
              'flex flex-1 items-center justify-center gap-2 rounded-md px-4 py-2.5 text-sm font-medium transition-all',
              form.platform === 'antigravity'
                ? 'bg-white text-indigo-600 shadow-xs dark:bg-dark-600 dark:text-indigo-400'
                : 'text-gray-600 hover:text-gray-900 dark:text-gray-400 dark:hover:text-gray-200'
            ]"
          >
            <Icon name="sparkles" size="sm" />
            Antigravity
          </button>
          <button
            v-if="grokPlatformEnabled"
            type="button"
            data-testid="platform-grok"
            @click="form.platform = 'grok'"
            :class="[
              'flex flex-1 items-center justify-center gap-2 rounded-md px-4 py-2.5 text-sm font-medium transition-all',
              form.platform === 'grok'
                ? 'bg-white text-violet-600 shadow-xs dark:bg-dark-600 dark:text-violet-400'
                : 'text-gray-600 hover:text-gray-900 dark:text-gray-400 dark:hover:text-gray-200'
            ]"
          >
            <Icon name="sparkles" size="sm" />
            Grok
          </button>
        </div>
      </div>

      <!-- Antigravity OAuth-only notice -->
      <div
        v-if="isAntigravity"
        data-testid="antigravity-oauth-only-notice"
        class="rounded-lg border border-indigo-200 bg-indigo-50 p-3 text-sm text-indigo-800 dark:border-indigo-700/50 dark:bg-indigo-900/20 dark:text-indigo-200"
      >
        {{ t('admin.accounts.antigravity.oauthOnlyNotice') }}
      </div>

      <!-- Grok OAuth Device Code notice -->
      <div
        v-if="isGrok"
        data-testid="grok-oauth-only-notice"
        class="rounded-lg border border-violet-200 bg-violet-50 p-3 text-sm text-violet-800 dark:border-violet-700/50 dark:bg-violet-900/20 dark:text-violet-200"
      >
        {{ t('admin.accounts.grok.oauthOnlyNotice') }}
      </div>

      <!-- Account Type Selection (Anthropic) -->
      <div v-if="form.platform === 'anthropic'">
        <label class="input-label">{{ t('admin.accounts.accountType') }}</label>
        <div class="mt-2 grid grid-cols-3 gap-3" data-tour="account-form-type">
          <button
            type="button"
            @click="accountCategory = 'oauth-based'"
            :class="[
              'flex items-center gap-3 rounded-lg border-2 p-3 text-left transition-all',
              accountCategory === 'oauth-based'
                ? 'border-orange-500 bg-orange-50 dark:bg-orange-900/20'
                : 'border-gray-200 hover:border-orange-300 dark:border-dark-600 dark:hover:border-orange-700'
            ]"
          >
            <div
              :class="[
                'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg',
                accountCategory === 'oauth-based'
                  ? 'bg-orange-500 text-white'
                  : 'bg-gray-100 text-gray-500 dark:bg-dark-600 dark:text-gray-400'
              ]"
            >
              <Icon name="sparkles" size="sm" />
            </div>
            <div>
              <span class="block text-sm font-medium text-gray-900 dark:text-white">{{
                t('admin.accounts.claudeCode')
              }}</span>
              <span class="text-xs text-gray-500 dark:text-gray-400">{{
                t('admin.accounts.oauthSetupToken')
              }}</span>
            </div>
          </button>

          <button
            type="button"
            @click="accountCategory = 'apikey'"
            :class="[
              'flex items-center gap-3 rounded-lg border-2 p-3 text-left transition-all',
              accountCategory === 'apikey'
                ? 'border-purple-500 bg-purple-50 dark:bg-purple-900/20'
                : 'border-gray-200 hover:border-purple-300 dark:border-dark-600 dark:hover:border-purple-700'
            ]"
          >
            <div
              :class="[
                'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg',
                accountCategory === 'apikey'
                  ? 'bg-purple-500 text-white'
                  : 'bg-gray-100 text-gray-500 dark:bg-dark-600 dark:text-gray-400'
              ]"
            >
              <Icon name="key" size="sm" />
            </div>
            <div>
              <span class="block text-sm font-medium text-gray-900 dark:text-white">{{
                t('admin.accounts.claudeConsole')
              }}</span>
              <span class="text-xs text-gray-500 dark:text-gray-400">{{
                t('admin.accounts.apiKey')
              }}</span>
            </div>
          </button>

          <button
            type="button"
            @click="accountCategory = 'bedrock'"
            :class="[
              'flex items-center gap-3 rounded-lg border-2 p-3 text-left transition-all',
              accountCategory === 'bedrock'
                ? 'border-amber-500 bg-amber-50 dark:bg-amber-900/20'
                : 'border-gray-200 hover:border-amber-300 dark:border-dark-600 dark:hover:border-amber-700'
            ]"
          >
            <div
              :class="[
                'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg',
                accountCategory === 'bedrock'
                  ? 'bg-amber-500 text-white'
                  : 'bg-gray-100 text-gray-500 dark:bg-dark-600 dark:text-gray-400'
              ]"
            >
              <Icon name="cloud" size="sm" />
            </div>
            <div>
              <span class="block text-sm font-medium text-gray-900 dark:text-white">{{
                t('admin.accounts.bedrockLabel')
              }}</span>
              <span class="text-xs text-gray-500 dark:text-gray-400">{{
                t('admin.accounts.bedrockDesc')
              }}</span>
            </div>
          </button>

        </div>
      </div>

      <!-- Account Type Selection (OpenAI) -->
      <div v-if="form.platform === 'openai'">
        <label class="input-label">{{ t('admin.accounts.accountType') }}</label>
        <div class="mt-2 grid grid-cols-2 gap-3" data-tour="account-form-type">
          <button
            type="button"
            @click="accountCategory = 'oauth-based'"
            :class="[
              'flex items-center gap-3 rounded-lg border-2 p-3 text-left transition-all',
              accountCategory === 'oauth-based'
                ? 'border-green-500 bg-green-50 dark:bg-green-900/20'
                : 'border-gray-200 hover:border-green-300 dark:border-dark-600 dark:hover:border-green-700'
            ]"
          >
            <div
              :class="[
                'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg',
                accountCategory === 'oauth-based'
                  ? 'bg-green-500 text-white'
                  : 'bg-gray-100 text-gray-500 dark:bg-dark-600 dark:text-gray-400'
              ]"
            >
              <Icon name="key" size="sm" />
            </div>
            <div>
              <span class="block text-sm font-medium text-gray-900 dark:text-white">OAuth</span>
              <span class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.types.chatgptOauth') }}</span>
            </div>
          </button>

          <button
            type="button"
            @click="accountCategory = 'apikey'"
            :class="[
              'flex items-center gap-3 rounded-lg border-2 p-3 text-left transition-all',
              accountCategory === 'apikey'
                ? 'border-purple-500 bg-purple-50 dark:bg-purple-900/20'
                : 'border-gray-200 hover:border-purple-300 dark:border-dark-600 dark:hover:border-purple-700'
            ]"
          >
            <div
              :class="[
                'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg',
                accountCategory === 'apikey'
                  ? 'bg-purple-500 text-white'
                  : 'bg-gray-100 text-gray-500 dark:bg-dark-600 dark:text-gray-400'
              ]"
            >
              <Icon name="key" size="sm" />
            </div>
            <div>
              <span class="block text-sm font-medium text-gray-900 dark:text-white">API Key</span>
              <span class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.types.responsesApi') }}</span>
            </div>
          </button>
        </div>
      </div>

      <!-- Add Method (only for Anthropic OAuth-based type) -->
      <div v-if="form.platform === 'anthropic' && isOAuthFlow">
        <label class="input-label">{{ t('admin.accounts.addMethod') }}</label>
        <div class="mt-2 flex gap-4">
          <label class="flex cursor-pointer items-center">
            <input
              v-model="addMethod"
              type="radio"
              value="oauth"
              class="mr-2 text-primary-600 focus:ring-primary-500"
            />
            <span class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.accounts.types.oauth') }}</span>
          </label>
          <label class="flex cursor-pointer items-center">
            <input
              v-model="addMethod"
              type="radio"
              value="setup-token"
              class="mr-2 text-primary-600 focus:ring-primary-500"
            />
            <span class="text-sm text-gray-700 dark:text-gray-300">{{
              t('admin.accounts.setupTokenLongLived')
            }}</span>
          </label>
        </div>
      </div>

      <!-- API Key input -->
      <div v-if="form.type === 'apikey'" class="space-y-4">
        <div>
          <label class="input-label">{{ t('admin.accounts.baseUrl') }}</label>
          <input
            v-model="apiKeyBaseUrl"
            type="text"
            class="input"
            :placeholder="
              form.platform === 'openai'
                ? 'https://api.openai.com'
                : 'https://api.anthropic.com'
            "
          />
          <p class="input-hint">{{ baseUrlHint }}</p>
        </div>
        <div>
          <label class="input-label">{{ t('admin.accounts.apiKeyRequired') }}</label>
          <input
            v-model="apiKeyValue"
            type="password"
            required
            class="input font-mono"
            :placeholder="
              form.platform === 'openai'
                ? 'sk-proj-...'
                : 'sk-ant-...'
            "
          />
          <p class="input-hint">{{ apiKeyHint }}</p>
        </div>

        <div v-if="form.platform === 'openai'">
          <label class="input-label">{{ t('admin.accounts.openai.upstreamProtocol') }}</label>
          <select v-model="openaiUpstreamProtocol" class="input">
            <option :value="OPENAI_UPSTREAM_PROTOCOL_PLATFORM_COMPAT">
              {{ t('admin.accounts.openai.upstreamProtocolPlatformCompat') }}
            </option>
            <option :value="OPENAI_UPSTREAM_PROTOCOL_CODEX_NATIVE_RELAY_V1">
              {{ t('admin.accounts.openai.upstreamProtocolCodexNativeRelayV1') }}
            </option>
          </select>
          <p class="input-hint">
            {{
              isOpenAINativeRelay
                ? t('admin.accounts.openai.upstreamProtocolCodexNativeRelayV1Desc')
                : t('admin.accounts.openai.upstreamProtocolPlatformCompatDesc')
            }}
          </p>
          <div
            v-if="isOpenAINativeRelay"
            class="mt-2 rounded-lg bg-amber-50 p-3 text-xs text-amber-700 dark:bg-amber-900/20 dark:text-amber-400"
          >
            {{ t('admin.accounts.openai.upstreamProtocolCodexNativeRelayV1Warning') }}
          </div>
        </div>

        <!-- Model Restriction Section (OpenAI 走透传，不在中转层做白名单/映射) -->
        <div
          v-if="form.platform !== 'openai'"
          class="border-t border-gray-200 pt-4 dark:border-dark-600"
        >
          <label class="input-label">{{ t('admin.accounts.modelRestriction') }}</label>

          <!-- Mode Toggle -->
          <div class="mb-4 flex gap-2">
              <button
                type="button"
                @click="modelRestrictionMode = 'whitelist'"
                :class="[
                  'flex-1 rounded-lg px-4 py-2 text-sm font-medium transition-all',
                  modelRestrictionMode === 'whitelist'
                    ? 'bg-primary-100 text-primary-700 dark:bg-primary-900/30 dark:text-primary-400'
                    : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
                ]"
              >
                <svg
                  class="mr-1.5 inline h-4 w-4"
                  fill="none"
                  viewBox="0 0 24 24"
                  stroke="currentColor"
                >
                  <path
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    stroke-width="2"
                    d="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z"
                  />
                </svg>
                {{ t('admin.accounts.modelWhitelist') }}
              </button>
              <button
                type="button"
                @click="modelRestrictionMode = 'mapping'"
                :class="[
                  'flex-1 rounded-lg px-4 py-2 text-sm font-medium transition-all',
                  modelRestrictionMode === 'mapping'
                    ? 'bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-400'
                    : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
                ]"
              >
                <svg
                  class="mr-1.5 inline h-4 w-4"
                  fill="none"
                  viewBox="0 0 24 24"
                  stroke="currentColor"
                >
                  <path
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    stroke-width="2"
                    d="M8 7h12m0 0l-4-4m4 4l-4 4m0 6H4m0 0l4 4m-4-4l4-4"
                  />
                </svg>
                {{ t('admin.accounts.modelMapping') }}
              </button>
            </div>

            <!-- Whitelist Mode -->
            <div v-if="modelRestrictionMode === 'whitelist'">
              <ModelWhitelistSelector v-model="allowedModels" :platform="form.platform" />
              <p class="text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.selectedModels', { count: allowedModels.length }) }}
                <span v-if="allowedModels.length === 0">{{
                  t('admin.accounts.supportsAllModels')
                }}</span>
              </p>
            </div>

            <!-- Mapping Mode -->
            <div v-else>
              <div class="mb-3 rounded-lg bg-purple-50 p-3 dark:bg-purple-900/20">
                <p class="text-xs text-purple-700 dark:text-purple-400">
                  <svg
                    class="mr-1 inline h-4 w-4"
                    fill="none"
                    viewBox="0 0 24 24"
                    stroke="currentColor"
                  >
                    <path
                      stroke-linecap="round"
                      stroke-linejoin="round"
                      stroke-width="2"
                      d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"
                    />
                  </svg>
                  {{ t('admin.accounts.mapRequestModels') }}
                </p>
              </div>

            <!-- Model Mapping List -->
            <div v-if="modelMappings.length > 0" class="mb-3 space-y-2">
              <div
                v-for="(mapping, index) in modelMappings"
                :key="getModelMappingKey(mapping)"
                class="flex items-center gap-2"
              >
                <input
                  v-model="mapping.from"
                  type="text"
                  class="input flex-1"
                  :placeholder="t('admin.accounts.requestModel')"
                />
                <svg
                  class="h-4 w-4 flex-shrink-0 text-gray-400"
                  fill="none"
                  viewBox="0 0 24 24"
                  stroke="currentColor"
                >
                  <path
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    stroke-width="2"
                    d="M14 5l7 7m0 0l-7 7m7-7H3"
                  />
                </svg>
                <input
                  v-model="mapping.to"
                  type="text"
                  class="input flex-1"
                  :placeholder="t('admin.accounts.actualModel')"
                />
                <button
                  type="button"
                  @click="removeModelMapping(index)"
                  class="rounded-lg p-2 text-red-500 transition-colors hover:bg-red-50 hover:text-red-600 dark:hover:bg-red-900/20"
                >
                  <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                    <path
                      stroke-linecap="round"
                      stroke-linejoin="round"
                      stroke-width="2"
                      d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16"
                    />
                  </svg>
                </button>
              </div>
            </div>

            <button
              type="button"
              @click="addModelMapping"
              class="mb-3 w-full rounded-lg border-2 border-dashed border-gray-300 px-4 py-2 text-gray-600 transition-colors hover:border-gray-400 hover:text-gray-700 dark:border-dark-500 dark:text-gray-400 dark:hover:border-dark-400 dark:hover:text-gray-300"
            >
              <svg
                class="mr-1 inline h-4 w-4"
                fill="none"
                viewBox="0 0 24 24"
                stroke="currentColor"
              >
                <path
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  stroke-width="2"
                  d="M12 4v16m8-8H4"
                />
              </svg>
              {{ t('admin.accounts.addMapping') }}
            </button>

              <!-- Quick Add Buttons -->
              <div class="flex flex-wrap gap-2">
                <button
                  v-for="preset in presetMappings"
                  :key="preset.label"
                  type="button"
                  @click="addPresetMapping(preset.from, preset.to)"
                  :class="['rounded-lg px-3 py-1 text-xs transition-colors', preset.color]"
                >
                  + {{ preset.label }}
                </button>
              </div>
            </div>
        </div>

        <!-- Pool Mode Section -->
        <div v-if="!isOpenAINativeRelay" class="border-t border-gray-200 pt-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between">
            <div>
              <label class="input-label mb-0">{{ t('admin.accounts.poolMode') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.poolModeHint') }}
              </p>
            </div>
            <button
              type="button"
              @click="poolModeEnabled = !poolModeEnabled"
              :class="[
                'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                poolModeEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                  poolModeEnabled ? 'translate-x-5' : 'translate-x-0'
                ]"
              />
            </button>
          </div>
          <div v-if="poolModeEnabled" class="rounded-lg bg-blue-50 p-3 dark:bg-blue-900/20">
            <p class="text-xs text-blue-700 dark:text-blue-400">
              <Icon name="exclamationCircle" size="sm" class="mr-1 inline" :stroke-width="2" />
              {{ t('admin.accounts.poolModeInfo') }}
            </p>
          </div>
          <div v-if="poolModeEnabled" class="mt-3">
            <label class="input-label">{{ t('admin.accounts.poolModeRetryCount') }}</label>
            <input
              v-model.number="poolModeRetryCount"
              type="number"
              min="0"
              :max="MAX_POOL_MODE_RETRY_COUNT"
              step="1"
              class="input"
            />
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{
                t('admin.accounts.poolModeRetryCountHint', {
                  default: DEFAULT_POOL_MODE_RETRY_COUNT,
                  max: MAX_POOL_MODE_RETRY_COUNT
                })
              }}
            </p>
          </div>
        </div>

        <!-- Custom Error Codes Section -->
        <div v-if="!isOpenAINativeRelay" class="border-t border-gray-200 pt-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between">
            <div>
              <label class="input-label mb-0">{{ t('admin.accounts.customErrorCodes') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.customErrorCodesHint') }}
              </p>
            </div>
            <button
              type="button"
              @click="customErrorCodesEnabled = !customErrorCodesEnabled"
              :class="[
                'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                customErrorCodesEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                  customErrorCodesEnabled ? 'translate-x-5' : 'translate-x-0'
                ]"
              />
            </button>
          </div>

          <div v-if="customErrorCodesEnabled" class="space-y-3">
            <div class="rounded-lg bg-amber-50 p-3 dark:bg-amber-900/20">
              <p class="text-xs text-amber-700 dark:text-amber-400">
                <Icon name="exclamationTriangle" size="sm" class="mr-1 inline" :stroke-width="2" />
                {{ t('admin.accounts.customErrorCodesWarning') }}
              </p>
            </div>

            <!-- Error Code Buttons -->
            <div class="flex flex-wrap gap-2">
              <button
                v-for="code in commonErrorCodes"
                :key="code.value"
                type="button"
                @click="toggleErrorCode(code.value)"
                :class="[
                  'rounded-lg px-3 py-1.5 text-sm font-medium transition-colors',
                  selectedErrorCodes.includes(code.value)
                    ? 'bg-red-100 text-red-700 ring-1 ring-red-500 dark:bg-red-900/30 dark:text-red-400'
                    : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
                ]"
              >
                {{ code.value }} {{ code.label }}
              </button>
            </div>

            <!-- Manual input -->
            <div class="flex items-center gap-2">
              <input
                v-model.number="customErrorCodeInput"
                type="number"
                min="100"
                max="599"
                class="input flex-1"
                :placeholder="t('admin.accounts.enterErrorCode')"
                @keyup.enter="addCustomErrorCode"
              />
              <button type="button" @click="addCustomErrorCode" class="btn btn-secondary px-3">
                <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                  <path
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    stroke-width="2"
                    d="M12 4v16m8-8H4"
                  />
                </svg>
              </button>
            </div>

            <!-- Selected codes summary -->
            <div class="flex flex-wrap gap-1.5">
              <span
                v-for="code in selectedErrorCodes.sort((a, b) => a - b)"
                :key="code"
                class="inline-flex items-center gap-1 rounded-full bg-red-100 px-2.5 py-0.5 text-sm font-medium text-red-700 dark:bg-red-900/30 dark:text-red-400"
              >
                {{ code }}
                <button
                  type="button"
                  @click="removeErrorCode(code)"
                  class="hover:text-red-900 dark:hover:text-red-300"
                >
                  <Icon name="x" size="sm" :stroke-width="2" />
                </button>
              </span>
              <span v-if="selectedErrorCodes.length === 0" class="text-xs text-gray-400">
                {{ t('admin.accounts.noneSelectedUsesDefault') }}
              </span>
            </div>
          </div>
        </div>

      </div>

      <!-- Bedrock credentials (only for Anthropic Bedrock type) -->
      <div v-if="form.platform === 'anthropic' && accountCategory === 'bedrock'" class="space-y-4">
        <!-- Auth Mode Radio -->
        <div>
          <label class="input-label">{{ t('admin.accounts.bedrockAuthMode') }}</label>
          <div class="mt-2 flex gap-4">
            <label class="flex cursor-pointer items-center">
              <input
                v-model="bedrockAuthMode"
                type="radio"
                value="sigv4"
                class="mr-2 text-primary-600 focus:ring-primary-500"
              />
              <span class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.accounts.bedrockAuthModeSigv4') }}</span>
            </label>
            <label class="flex cursor-pointer items-center">
              <input
                v-model="bedrockAuthMode"
                type="radio"
                value="apikey"
                class="mr-2 text-primary-600 focus:ring-primary-500"
              />
              <span class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.accounts.bedrockAuthModeApikey') }}</span>
            </label>
          </div>
        </div>

        <!-- SigV4 fields -->
        <template v-if="bedrockAuthMode === 'sigv4'">
          <div>
            <label class="input-label">{{ t('admin.accounts.bedrockAccessKeyId') }}</label>
            <input
              v-model="bedrockAccessKeyId"
              type="text"
              required
              class="input font-mono"
              placeholder="AKIA..."
            />
          </div>
          <div>
            <label class="input-label">{{ t('admin.accounts.bedrockSecretAccessKey') }}</label>
            <input
              v-model="bedrockSecretAccessKey"
              type="password"
              required
              class="input font-mono"
            />
          </div>
          <div>
            <label class="input-label">{{ t('admin.accounts.bedrockSessionToken') }}</label>
            <input
              v-model="bedrockSessionToken"
              type="password"
              class="input font-mono"
            />
            <p class="input-hint">{{ t('admin.accounts.bedrockSessionTokenHint') }}</p>
          </div>
        </template>

        <!-- API Key field -->
        <div v-if="bedrockAuthMode === 'apikey'">
          <label class="input-label">{{ t('admin.accounts.bedrockApiKeyInput') }}</label>
          <input
            v-model="bedrockApiKeyValue"
            type="password"
            required
            class="input font-mono"
          />
        </div>

        <!-- Shared: Region -->
        <div>
          <label class="input-label">{{ t('admin.accounts.bedrockRegion') }}</label>
          <select v-model="bedrockRegion" class="input">
            <optgroup label="US">
              <option value="us-east-1">us-east-1 (N. Virginia)</option>
              <option value="us-east-2">us-east-2 (Ohio)</option>
              <option value="us-west-1">us-west-1 (N. California)</option>
              <option value="us-west-2">us-west-2 (Oregon)</option>
              <option value="us-gov-east-1">us-gov-east-1 (GovCloud US-East)</option>
              <option value="us-gov-west-1">us-gov-west-1 (GovCloud US-West)</option>
            </optgroup>
            <optgroup label="Europe">
              <option value="eu-west-1">eu-west-1 (Ireland)</option>
              <option value="eu-west-2">eu-west-2 (London)</option>
              <option value="eu-west-3">eu-west-3 (Paris)</option>
              <option value="eu-central-1">eu-central-1 (Frankfurt)</option>
              <option value="eu-central-2">eu-central-2 (Zurich)</option>
              <option value="eu-south-1">eu-south-1 (Milan)</option>
              <option value="eu-south-2">eu-south-2 (Spain)</option>
              <option value="eu-north-1">eu-north-1 (Stockholm)</option>
            </optgroup>
            <optgroup label="Asia Pacific">
              <option value="ap-northeast-1">ap-northeast-1 (Tokyo)</option>
              <option value="ap-northeast-2">ap-northeast-2 (Seoul)</option>
              <option value="ap-northeast-3">ap-northeast-3 (Osaka)</option>
              <option value="ap-south-1">ap-south-1 (Mumbai)</option>
              <option value="ap-south-2">ap-south-2 (Hyderabad)</option>
              <option value="ap-southeast-1">ap-southeast-1 (Singapore)</option>
              <option value="ap-southeast-2">ap-southeast-2 (Sydney)</option>
            </optgroup>
            <optgroup label="Canada">
              <option value="ca-central-1">ca-central-1 (Canada)</option>
            </optgroup>
            <optgroup label="South America">
              <option value="sa-east-1">sa-east-1 (São Paulo)</option>
            </optgroup>
          </select>
          <p class="input-hint">{{ t('admin.accounts.bedrockRegionHint') }}</p>
        </div>

        <!-- Shared: Force Global -->
        <div>
          <label class="flex items-center gap-2 cursor-pointer">
            <input
              v-model="bedrockForceGlobal"
              type="checkbox"
              class="rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500 dark:border-dark-500"
            />
            <span class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.accounts.bedrockForceGlobal') }}</span>
          </label>
          <p class="input-hint mt-1">{{ t('admin.accounts.bedrockForceGlobalHint') }}</p>
        </div>

        <!-- Model Restriction Section for Bedrock -->
        <div class="border-t border-gray-200 pt-4 dark:border-dark-600">
          <label class="input-label">{{ t('admin.accounts.modelRestriction') }}</label>

          <!-- Mode Toggle -->
          <div class="mb-4 flex gap-2">
            <button
              type="button"
              @click="modelRestrictionMode = 'whitelist'"
              :class="[
                'flex-1 rounded-lg px-4 py-2 text-sm font-medium transition-all',
                modelRestrictionMode === 'whitelist'
                  ? 'bg-primary-100 text-primary-700 dark:bg-primary-900/30 dark:text-primary-400'
                  : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
              ]"
            >
              {{ t('admin.accounts.modelWhitelist') }}
            </button>
            <button
              type="button"
              @click="modelRestrictionMode = 'mapping'"
              :class="[
                'flex-1 rounded-lg px-4 py-2 text-sm font-medium transition-all',
                modelRestrictionMode === 'mapping'
                  ? 'bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-400'
                  : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
              ]"
            >
              {{ t('admin.accounts.modelMapping') }}
            </button>
          </div>

          <!-- Whitelist Mode -->
          <div v-if="modelRestrictionMode === 'whitelist'">
            <ModelWhitelistSelector v-model="allowedModels" platform="anthropic" />
            <p class="text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.selectedModels', { count: allowedModels.length }) }}
              <span v-if="allowedModels.length === 0">{{ t('admin.accounts.supportsAllModels') }}</span>
            </p>
          </div>

          <!-- Mapping Mode -->
          <div v-else class="space-y-3">
            <div v-for="(mapping, index) in modelMappings" :key="index" class="flex items-center gap-2">
              <input v-model="mapping.from" type="text" class="input flex-1" :placeholder="t('admin.accounts.fromModel')" />
              <span class="text-gray-400">→</span>
              <input v-model="mapping.to" type="text" class="input flex-1" :placeholder="t('admin.accounts.toModel')" />
              <button type="button" @click="modelMappings.splice(index, 1)" class="text-red-500 hover:text-red-700">
                <Icon name="trash" size="sm" />
              </button>
            </div>
            <button type="button" @click="modelMappings.push({ from: '', to: '' })" class="btn btn-secondary text-sm">
              + {{ t('admin.accounts.addMapping') }}
            </button>
            <!-- Bedrock Preset Mappings -->
            <div class="flex flex-wrap gap-2">
              <button
                v-for="preset in bedrockPresets"
                :key="preset.from"
                type="button"
                @click="addPresetMapping(preset.from, preset.to)"
                :class="['rounded-lg px-3 py-1 text-xs transition-colors', preset.color]"
              >
                + {{ preset.label }}
              </button>
            </div>
          </div>
        </div>

        <!-- Pool Mode Section for Bedrock -->
        <div class="border-t border-gray-200 pt-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between">
            <div>
              <label class="input-label mb-0">{{ t('admin.accounts.poolMode') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.poolModeHint') }}
              </p>
            </div>
            <button
              type="button"
              @click="poolModeEnabled = !poolModeEnabled"
              :class="[
                'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                poolModeEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                  poolModeEnabled ? 'translate-x-5' : 'translate-x-0'
                ]"
              />
            </button>
          </div>
          <div v-if="poolModeEnabled" class="rounded-lg bg-blue-50 p-3 dark:bg-blue-900/20">
            <p class="text-xs text-blue-700 dark:text-blue-400">
              <Icon name="exclamationCircle" size="sm" class="mr-1 inline" :stroke-width="2" />
              {{ t('admin.accounts.poolModeInfo') }}
            </p>
          </div>
          <div v-if="poolModeEnabled" class="mt-3">
            <label class="input-label">{{ t('admin.accounts.poolModeRetryCount') }}</label>
            <input
              v-model.number="poolModeRetryCount"
              type="number"
              min="0"
              :max="MAX_POOL_MODE_RETRY_COUNT"
              step="1"
              class="input"
            />
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{
                t('admin.accounts.poolModeRetryCountHint', {
                  default: DEFAULT_POOL_MODE_RETRY_COUNT,
                  max: MAX_POOL_MODE_RETRY_COUNT
                })
              }}
            </p>
          </div>
        </div>
      </div>

      <!-- API Key / Bedrock 账号配额限制 -->
      <div v-if="form.type === 'apikey' || form.type === 'bedrock'" class="border-t border-gray-200 pt-4 dark:border-dark-600 space-y-4">
        <div class="mb-3">
          <h3 class="input-label mb-0 text-base font-semibold">{{ t('admin.accounts.quotaLimit') }}</h3>
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.accounts.quotaLimitHint') }}
          </p>
        </div>
        <QuotaLimitCard
          :totalLimit="editQuotaLimit"
          :dailyLimit="editQuotaDailyLimit"
          :weeklyLimit="editQuotaWeeklyLimit"
          :dailyResetMode="editDailyResetMode"
          :dailyResetHour="editDailyResetHour"
          :weeklyResetMode="editWeeklyResetMode"
          :weeklyResetDay="editWeeklyResetDay"
          :weeklyResetHour="editWeeklyResetHour"
          :resetTimezone="editResetTimezone"
          @update:totalLimit="editQuotaLimit = $event"
          @update:dailyLimit="editQuotaDailyLimit = $event"
          @update:weeklyLimit="editQuotaWeeklyLimit = $event"
          @update:dailyResetMode="editDailyResetMode = $event"
          @update:dailyResetHour="editDailyResetHour = $event"
          @update:weeklyResetMode="editWeeklyResetMode = $event"
          @update:weeklyResetDay="editWeeklyResetDay = $event"
          @update:weeklyResetHour="editWeeklyResetHour = $event"
          @update:resetTimezone="editResetTimezone = $event"
        />
      </div>

      <!-- 透传哲学：OpenAI 账号不再支持账号级模型白名单/映射；上游不识别就直接拒绝。-->

      <!-- Temp Unschedulable Rules -->
      <div v-if="!isAntigravity && !isGrok" class="border-t border-gray-200 pt-4 dark:border-dark-600 space-y-4">
        <div class="mb-3 flex items-center justify-between">
          <div>
            <label class="input-label mb-0">{{ t('admin.accounts.tempUnschedulable.title') }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.tempUnschedulable.hint') }}
            </p>
          </div>
          <button
            type="button"
            @click="tempUnschedEnabled = !tempUnschedEnabled"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              tempUnschedEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
            ]"
          >
            <span
              :class="[
                'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                tempUnschedEnabled ? 'translate-x-5' : 'translate-x-0'
              ]"
            />
          </button>
        </div>

        <div v-if="tempUnschedEnabled" class="space-y-3">
          <div class="rounded-lg bg-blue-50 p-3 dark:bg-blue-900/20">
              <p class="text-xs text-blue-700 dark:text-blue-400">
                <Icon name="exclamationTriangle" size="sm" class="mr-1 inline" :stroke-width="2" />
                {{ t('admin.accounts.tempUnschedulable.notice') }}
              </p>
            </div>

          <div class="flex flex-wrap gap-2">
            <button
              v-for="preset in tempUnschedPresets"
              :key="preset.label"
              type="button"
              @click="addTempUnschedRule(preset.rule)"
              class="rounded-lg bg-gray-100 px-3 py-1.5 text-xs font-medium text-gray-600 transition-colors hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-300 dark:hover:bg-dark-500"
            >
              + {{ preset.label }}
            </button>
          </div>

          <div v-if="tempUnschedRules.length > 0" class="space-y-3">
            <div
              v-for="(rule, index) in tempUnschedRules"
              :key="getTempUnschedRuleKey(rule)"
              class="rounded-lg border border-gray-200 p-3 dark:border-dark-600"
            >
              <div class="mb-2 flex items-center justify-between">
                <span class="text-xs font-medium text-gray-500 dark:text-gray-400">
                  {{ t('admin.accounts.tempUnschedulable.ruleIndex', { index: index + 1 }) }}
                </span>
                <div class="flex items-center gap-2">
                  <button
                    type="button"
                    :disabled="index === 0"
                    @click="moveTempUnschedRule(index, -1)"
                    class="rounded-sm p-1 text-gray-400 transition-colors hover:text-gray-600 disabled:cursor-not-allowed disabled:opacity-40 dark:hover:text-gray-200"
                  >
                    <Icon name="chevronUp" size="sm" :stroke-width="2" />
                  </button>
                  <button
                    type="button"
                    :disabled="index === tempUnschedRules.length - 1"
                    @click="moveTempUnschedRule(index, 1)"
                    class="rounded-sm p-1 text-gray-400 transition-colors hover:text-gray-600 disabled:cursor-not-allowed disabled:opacity-40 dark:hover:text-gray-200"
                  >
                    <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                      <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7" />
                    </svg>
                  </button>
                  <button
                    type="button"
                    @click="removeTempUnschedRule(index)"
                    class="rounded-sm p-1 text-red-500 transition-colors hover:text-red-600"
                  >
                    <Icon name="x" size="sm" :stroke-width="2" />
                  </button>
                </div>
              </div>

              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label class="input-label">{{ t('admin.accounts.tempUnschedulable.errorCode') }}</label>
                  <input
                    v-model.number="rule.error_code"
                    type="number"
                    min="100"
                    max="599"
                    class="input"
                    :placeholder="t('admin.accounts.tempUnschedulable.errorCodePlaceholder')"
                  />
                </div>
                <div>
                  <label class="input-label">{{ t('admin.accounts.tempUnschedulable.durationMinutes') }}</label>
                  <input
                    v-model.number="rule.duration_minutes"
                    type="number"
                    min="1"
                    class="input"
                    :placeholder="t('admin.accounts.tempUnschedulable.durationPlaceholder')"
                  />
                </div>
                <div class="sm:col-span-2">
                  <label class="input-label">{{ t('admin.accounts.tempUnschedulable.keywords') }}</label>
                  <input
                    v-model="rule.keywords"
                    type="text"
                    class="input"
                    :placeholder="t('admin.accounts.tempUnschedulable.keywordsPlaceholder')"
                  />
                  <p class="input-hint">{{ t('admin.accounts.tempUnschedulable.keywordsHint') }}</p>
                </div>
                <div class="sm:col-span-2">
                  <label class="input-label">{{ t('admin.accounts.tempUnschedulable.description') }}</label>
                  <input
                    v-model="rule.description"
                    type="text"
                    class="input"
                    :placeholder="t('admin.accounts.tempUnschedulable.descriptionPlaceholder')"
                  />
                </div>
              </div>
            </div>
          </div>

          <button
            type="button"
            @click="addTempUnschedRule()"
            class="w-full rounded-lg border-2 border-dashed border-gray-300 px-4 py-2 text-sm text-gray-600 transition-colors hover:border-gray-400 hover:text-gray-700 dark:border-dark-500 dark:text-gray-400 dark:hover:border-dark-400 dark:hover:text-gray-300"
          >
            <svg
              class="mr-1 inline h-4 w-4"
              fill="none"
              viewBox="0 0 24 24"
              stroke="currentColor"
            >
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 4v16m8-8H4" />
            </svg>
            {{ t('admin.accounts.tempUnschedulable.addRule') }}
          </button>
        </div>
      </div>

      <!-- Intercept Warmup Requests (Anthropic) -->
      <div
        v-if="form.platform === 'anthropic'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <div class="flex items-center justify-between">
          <div>
            <label class="input-label mb-0">{{
              t('admin.accounts.interceptWarmupRequests')
            }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.interceptWarmupRequestsDesc') }}
            </p>
          </div>
          <button
            type="button"
            @click="interceptWarmupRequests = !interceptWarmupRequests"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              interceptWarmupRequests ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
            ]"
          >
            <span
              :class="[
                'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                interceptWarmupRequests ? 'translate-x-5' : 'translate-x-0'
              ]"
            />
          </button>
        </div>
      </div>

      <!-- Quota Control Section (Anthropic OAuth/SetupToken only) -->
      <div
        v-if="form.platform === 'anthropic' && accountCategory === 'oauth-based'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600 space-y-4"
      >
        <div class="mb-3">
          <h3 class="input-label mb-0 text-base font-semibold">{{ t('admin.accounts.quotaControl.title') }}</h3>
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.accounts.quotaControl.hint') }}
          </p>
        </div>

        <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="space-y-3">
            <div>
              <label class="input-label mb-0">Claude OAuth Mode</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                `carpool` keeps real client headers and normally limits new devices per account; the limit can be disabled explicitly. `shared` folds all devices into a fixed number of shared buckets. `pinned` keeps real headers and lets each real device persistently bind to one or more pinned accounts in the same group, choosing the least-loaded bound account at request time. `single_device` keeps one fixed device/account identity and dynamically learns per-UA slots for header templates.
              </p>
            </div>
            <div class="flex gap-2">
              <button
                type="button"
                @click="claudeOAuthMode = 'carpool'"
                :class="[
                  'flex-1 rounded-lg px-3 py-2 text-sm font-medium transition-all',
                  claudeOAuthMode === 'carpool'
                    ? 'bg-primary-100 text-primary-700 dark:bg-primary-900/30 dark:text-primary-400'
                    : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
                ]"
              >
                carpool
              </button>
              <button
                type="button"
                @click="claudeOAuthMode = 'shared'"
                :class="[
                  'flex-1 rounded-lg px-3 py-2 text-sm font-medium transition-all',
                  claudeOAuthMode === 'shared'
                    ? 'bg-primary-100 text-primary-700 dark:bg-primary-900/30 dark:text-primary-400'
                    : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
                ]"
              >
                shared
              </button>
              <button
                type="button"
                @click="claudeOAuthMode = 'pinned'"
                :class="[
                  'flex-1 rounded-lg px-3 py-2 text-sm font-medium transition-all',
                  claudeOAuthMode === 'pinned'
                    ? 'bg-primary-100 text-primary-700 dark:bg-primary-900/30 dark:text-primary-400'
                    : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
                ]"
              >
                pinned
              </button>
              <button
                type="button"
                @click="claudeOAuthMode = 'single_device'"
                :class="[
                  'flex-1 rounded-lg px-3 py-2 text-sm font-medium transition-all',
                  claudeOAuthMode === 'single_device'
                    ? 'bg-primary-100 text-primary-700 dark:bg-primary-900/30 dark:text-primary-400'
                    : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
                ]"
              >
                single_device
              </button>
            </div>
            <div v-if="claudeOAuthMode === 'shared' || claudeOAuthMode === 'carpool'" class="space-y-3">
              <label v-if="claudeOAuthMode === 'carpool'" class="flex items-start gap-3 rounded-lg border border-gray-200 px-3 py-2 dark:border-dark-600">
                <input v-model="claudeOAuthCarpoolTrustedOnly" data-testid="carpool-trusted-only" type="checkbox" class="mt-0.5 h-4 w-4 rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500" />
                <span>
                  <span class="block text-sm font-medium text-gray-900 dark:text-white">{{ t('admin.accounts.carpoolTrustedOnly') }}</span>
                  <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.carpoolTrustedOnlyHint') }}</span>
                </span>
              </label>
              <label
                v-if="claudeOAuthMode === 'carpool'"
                class="flex items-start gap-3 rounded-lg border border-gray-200 px-3 py-2 dark:border-dark-600"
              >
                <input
                  v-model="claudeOAuthCarpoolUnlimitedDevices"
                  data-testid="carpool-unlimited-devices"
                  type="checkbox"
                  class="mt-0.5 h-4 w-4 rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500"
                />
                <span>
                  <span class="block text-sm font-medium text-gray-900 dark:text-white">Unlimited devices</span>
                  <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">
                    Admit every valid carpool device without maintaining the local device-slot registry.
                  </span>
                </span>
              </label>
              <div v-if="claudeOAuthMode === 'shared' || !claudeOAuthCarpoolUnlimitedDevices" class="grid grid-cols-2 gap-4">
                <div>
                  <label class="input-label">{{ claudeOAuthMode === 'shared' ? 'Shared bucket count' : 'Carpool device limit' }}</label>
                  <input
                    v-model.number="claudeOAuthCurrentLimit"
                    data-testid="claude-oauth-current-limit"
                    type="number"
                    min="1"
                    max="32"
                    step="1"
                    class="input"
                    placeholder="5"
                  />
                  <p class="input-hint">
                    {{ claudeOAuthMode === 'shared'
                      ? 'Default 5. All devices are folded into this many shared buckets.'
                      : 'Default 5. The next unseen device is rejected after the limit is reached.' }}
                  </p>
                </div>
                <label
                  v-if="claudeOAuthMode === 'carpool'"
                  class="col-span-2 flex items-start gap-3 rounded-lg border border-gray-200 px-3 py-2 dark:border-dark-600"
                >
                  <input
                    v-model="claudeOAuthCarpoolAutoExpand"
                    data-testid="carpool-auto-expand"
                    type="checkbox"
                    class="mt-0.5 h-4 w-4 rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500"
                  />
                  <span>
                    <span class="block text-sm font-medium text-gray-900 dark:text-white">定期开放新设备名额</span>
                    <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">
                      名额大于 0 时，每周期限制新设备接纳数量，并在周期调整时按需移除最久未使用、且闲置达到设定时长的设备。0 表示不限制周期接纳数量，也不自动腾位。
                    </span>
                  </span>
                </label>
                <div v-if="claudeOAuthMode === 'carpool' && claudeOAuthCarpoolAutoExpand" class="col-span-2">
                  <label class="input-label">执行间隔（小时）</label>
                  <input v-model.number="carpoolMaintenanceIntervalHours" data-testid="carpool-maintenance-interval" type="number" min="1" max="720" step="1" class="input" />
                  <label class="input-label mt-3">每周期新设备名额</label>
                  <input v-model.number="carpoolAdmissionsPerCycle" data-testid="carpool-admissions-per-cycle" type="number" min="0" :max="claudeOAuthCarpoolDeviceLimit" step="1" class="input" />
                  <p class="input-hint">默认 0，表示不限周期接纳数量，仍受设备总上限约束。大于 0 时，首次启用后约一分钟内按需释放首轮设备位，此后按执行间隔调整；每轮最多移除配置数量的最久未使用设备，已有空位足够时不移除。已登记设备不消耗名额，未用完的名额不累计。修改名额保存后立即生效，保留本轮已用数量和重置时间。</p>
                  <label class="input-label mt-3">腾位所需最短闲置时长（小时）</label>
                  <input v-model.number="carpoolEvictIdleHours" data-testid="carpool-evict-idle-hours" type="number" min="0" max="720" step="1" class="input" />
                  <p class="input-hint">默认 24。周期调整需要腾位时，只移除至少这么多小时没有使用过的设备（仍从最久未使用的开始）；没有符合条件的设备就不移除，本周期不再重试，等下次调整。执行间隔短于该时长且设备都在持续使用时，可能连续多轮开放 0 个名额。0 表示不限制闲置时长（旧行为）。</p>
                </div>
              </div>
              <p v-else class="text-xs text-gray-500 dark:text-gray-400">
                Existing bounded-mode records are preserved for use if the limit is enabled again, but unlimited-mode devices are not added to that registry.
              </p>
            </div>
            <div v-else-if="claudeOAuthMode === 'pinned'" class="rounded-lg border border-dashed border-gray-200 px-3 py-2 text-xs text-gray-500 dark:border-dark-600 dark:text-gray-400">
              `pinned` uses the number of pinned Claude OAuth accounts in the same group as the effective device-slot pool. No extra limit field is configured here.
            </div>
            <div v-else-if="claudeOAuthMode === 'single_device'" class="space-y-4 rounded-lg border border-dashed border-gray-200 p-4 text-xs text-gray-500 dark:border-dark-600 dark:text-gray-400">
              <div class="grid grid-cols-2 gap-4">
                <div>
                  <label class="input-label">
                    Fixed Account UUID{{ addMethod === 'setup-token' ? ' (not used for setup-token)' : '' }}
                  </label>
                  <input
                    v-model="claudeOAuthFixedAccountUUID"
                    data-testid="claude-oauth-fixed-account-uuid"
                    type="text"
                    class="input"
                    :disabled="addMethod === 'setup-token'"
                    :placeholder="addMethod === 'setup-token' ? 'Forwarded as empty' : 'e.g. 00000000-0000-4000-8000-000000000001'"
                  />
                  <p v-if="addMethod === 'setup-token'" class="input-hint">Setup-token requests always forward an empty account UUID.</p>
                </div>
                <div>
                  <label class="input-label">Fixed Device ID</label>
                  <input
                    v-model="claudeOAuthFixedDeviceID"
                    type="text"
                    class="input"
                    placeholder="Paste fixed device_id"
                  />
                </div>
              </div>
              <div class="space-y-3 rounded-lg border border-gray-200 p-3 dark:border-dark-600">
                <label class="flex items-center gap-2"><input v-model="claudeOAuthSingleDeviceAdmissionEnabled" type="checkbox" data-testid="single-device-admission-enabled" />Limit incoming devices</label>
                <template v-if="claudeOAuthSingleDeviceAdmissionEnabled">
                  <label class="input-label">Incoming device limit</label>
                  <input v-model.number="claudeOAuthSingleDeviceAdmissionLimit" type="number" min="1" max="32" class="input" />
                  <label class="flex items-center gap-2"><input v-model="claudeOAuthSingleDeviceAdmissionAutoExpand" type="checkbox" data-testid="single-device-admission-auto-expand" />Daily automatic expansion and rotation</label>
                  <template v-if="claudeOAuthSingleDeviceAdmissionAutoExpand">
                    <label class="input-label">Automatic maintenance target</label>
                    <input v-model.number="claudeOAuthSingleDeviceAdmissionTarget" type="number" min="1" max="32" class="input" />
                    <p class="input-hint">At midnight, increase the limit by one until the target. When full at the target, remove the least recently seen incoming device. The upstream device ID stays fixed.</p>
                  </template>
                </template>
              </div>
              <div>
                <label class="flex items-center gap-2 mb-2"><input v-model="claudeOAuthFixedHeadersEnabled" type="checkbox" data-testid="single-device-fixed-headers-enabled" />Enable fixed headers</label>
                <label class="input-label">Fixed headers</label>
                <textarea
                  v-model="claudeOAuthFixedHeadersText"
                  :disabled="!claudeOAuthFixedHeadersEnabled"
                  class="input min-h-[160px] font-mono text-xs"
                  placeholder="User-Agent: claude-cli/2.1.109 (external, cli)&#10;X-Stainless-Arch: x64&#10;X-Stainless-Lang: js&#10;X-Stainless-OS: Linux"
                />
                <p class="input-hint">每行一个 Header，格式为 <code>Key: Value</code>。允许任意请求头；若固定了 <code>User-Agent</code>，系统将不再按新请求自动更新 UA。</p>
              </div>
              <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
                <div class="rounded-lg border border-gray-200 p-3 dark:border-dark-600">
                  <div class="flex items-center justify-between gap-3">
                    <div>
                      <label class="input-label mb-0">Disable token auto refresh</label>
                      <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                        Default ON for single_device mode. Both request-path refresh and background refresh stay disabled.
                      </p>
                    </div>
                    <button
                      type="button"
                      @click="claudeOAuthDisableTokenRefresh = !claudeOAuthDisableTokenRefresh"
                      :class="[
                        'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                        claudeOAuthDisableTokenRefresh ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
                      ]"
                    >
                      <span
                        :class="[
                          'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                          claudeOAuthDisableTokenRefresh ? 'translate-x-5' : 'translate-x-0'
                        ]"
                      />
                    </button>
                  </div>
                </div>
                <div v-if="claudeOAuthDisableTokenRefresh">
                  <label class="input-label">Disable scheduling before expiry (minutes)</label>
                  <input
                    v-model.number="claudeOAuthTokenDisableBeforeExpiryMinutes"
                    type="number"
                    min="0"
                    step="1"
                    class="input"
                    placeholder="3"
                  />
                  <p class="input-hint">
                    Default 3. If token expiry is within this window, the account becomes unschedulable.
                  </p>
                </div>
              </div>
            </div>
            <div>
              <label class="input-label">5h usage temporary rate-limit threshold (%)</label>
              <input
                v-model.number="claudeOAuthFiveHourRateLimitThresholdPercent"
                type="number"
                min="0"
                max="100"
                step="0.1"
                class="input"
                placeholder="0"
              />
              <p class="input-hint">
                0 disables this guard. When Anthropic 5h utilization reaches this percentage, the account is temporarily rate-limited until the upstream 5h reset time.
              </p>
            </div>
            <div class="rounded-lg border border-gray-200 p-3 dark:border-dark-600">
              <div class="flex items-center justify-between gap-3">
                <div>
                  <label class="input-label mb-0">{{ t('admin.accounts.quotaControl.fiveHourNewSessionGuard.label') }}</label>
                  <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.accounts.quotaControl.fiveHourNewSessionGuard.hint') }}
                  </p>
                </div>
                <button
                  type="button"
                  role="switch"
                  data-testid="claude-5h-new-session-guard-toggle"
                  :aria-checked="claudeOAuthFiveHourNewSessionGuardEnabled ? 'true' : 'false'"
                  :aria-label="t('admin.accounts.quotaControl.fiveHourNewSessionGuard.label')"
                  @click="claudeOAuthFiveHourNewSessionGuardEnabled = !claudeOAuthFiveHourNewSessionGuardEnabled"
                  :class="[
                    'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                    claudeOAuthFiveHourNewSessionGuardEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
                  ]"
                >
                  <span
                    :class="[
                      'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                      claudeOAuthFiveHourNewSessionGuardEnabled ? 'translate-x-5' : 'translate-x-0'
                    ]"
                  />
                </button>
              </div>
              <div class="mt-3">
                <label class="input-label text-xs">{{ t('admin.accounts.quotaControl.fiveHourNewSessionGuard.thresholdLabel') }}</label>
                <input
                  v-model.number="claudeOAuthFiveHourNewSessionGuardThresholdPercent"
                  data-testid="claude-5h-new-session-guard-threshold"
                  type="number"
                  min="1"
                  max="100"
                  step="0.1"
                  :disabled="!claudeOAuthFiveHourNewSessionGuardEnabled"
                  class="input"
                  :class="!claudeOAuthFiveHourNewSessionGuardEnabled && 'cursor-not-allowed opacity-50'"
                  placeholder="80"
                />
                <p class="input-hint">
                  {{ t('admin.accounts.quotaControl.fiveHourNewSessionGuard.thresholdHint') }}
                </p>
              </div>
            </div>
          </div>
        </div>

        <!-- Window Cost Limit -->
        <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between">
            <div>
              <label class="input-label mb-0">{{ t('admin.accounts.quotaControl.windowCost.label') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.quotaControl.windowCost.hint') }}
              </p>
            </div>
            <button
              type="button"
              @click="windowCostEnabled = !windowCostEnabled"
              :class="[
                'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                windowCostEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                  windowCostEnabled ? 'translate-x-5' : 'translate-x-0'
                ]"
              />
            </button>
          </div>

          <div v-if="windowCostEnabled" class="grid grid-cols-2 gap-4">
            <div>
              <label class="input-label">{{ t('admin.accounts.quotaControl.windowCost.limit') }}</label>
              <div class="relative">
                <span class="absolute left-3 top-1/2 -translate-y-1/2 text-gray-500 dark:text-gray-400">$</span>
                <input
                  v-model.number="windowCostLimit"
                  type="number"
                  min="0"
                  step="1"
                  class="input pl-7"
                  :placeholder="t('admin.accounts.quotaControl.windowCost.limitPlaceholder')"
                />
              </div>
              <p class="input-hint">{{ t('admin.accounts.quotaControl.windowCost.limitHint') }}</p>
            </div>
            <div>
              <label class="input-label">{{ t('admin.accounts.quotaControl.windowCost.stickyReserve') }}</label>
              <div class="relative">
                <span class="absolute left-3 top-1/2 -translate-y-1/2 text-gray-500 dark:text-gray-400">$</span>
                <input
                  v-model.number="windowCostStickyReserve"
                  type="number"
                  min="0"
                  step="1"
                  class="input pl-7"
                  :placeholder="t('admin.accounts.quotaControl.windowCost.stickyReservePlaceholder')"
                />
              </div>
              <p class="input-hint">{{ t('admin.accounts.quotaControl.windowCost.stickyReserveHint') }}</p>
            </div>
          </div>
        </div>

        <!-- Session Limit -->
        <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between">
            <div>
              <label class="input-label mb-0">{{ t('admin.accounts.quotaControl.sessionLimit.label') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.quotaControl.sessionLimit.hint') }}
              </p>
            </div>
            <button
              type="button"
              @click="toggleSessionLimit"
              :class="[
                'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                sessionLimitEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                  sessionLimitEnabled ? 'translate-x-5' : 'translate-x-0'
                ]"
              />
            </button>
          </div>

          <div v-if="sessionLimitEnabled" class="grid grid-cols-2 gap-4">
            <div>
              <label class="input-label">{{ t('admin.accounts.quotaControl.sessionLimit.maxSessions') }}</label>
              <input
                v-model.number="maxSessions"
                type="number"
                min="1"
                step="1"
                class="input"
                :placeholder="t('admin.accounts.quotaControl.sessionLimit.maxSessionsPlaceholder')"
              />
              <p class="input-hint">{{ t('admin.accounts.quotaControl.sessionLimit.maxSessionsHint') }}</p>
            </div>
            <div>
              <label class="input-label">{{ t('admin.accounts.quotaControl.sessionLimit.idleTimeout') }}</label>
              <div class="relative">
                <input
                  v-model.number="sessionIdleTimeout"
                  type="number"
                  min="1"
                  max="1440"
                  step="1"
                  class="input pr-12"
                  :placeholder="t('admin.accounts.quotaControl.sessionLimit.idleTimeoutPlaceholder')"
                />
                <span class="absolute right-3 top-1/2 -translate-y-1/2 text-gray-500 dark:text-gray-400">{{ t('common.minutes') }}</span>
              </div>
              <p class="input-hint">{{ t('admin.accounts.quotaControl.sessionLimit.idleTimeoutHint') }}</p>
            </div>
          </div>
        </div>

        <!-- RPM Limit -->
        <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between">
            <div>
              <label class="input-label mb-0">{{ t('admin.accounts.quotaControl.rpmLimit.label') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.quotaControl.rpmLimit.hint') }}
              </p>
            </div>
            <button
              type="button"
              @click="rpmLimitEnabled = !rpmLimitEnabled"
              :class="[
                'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                rpmLimitEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                  rpmLimitEnabled ? 'translate-x-5' : 'translate-x-0'
                ]"
              />
            </button>
          </div>

          <div v-if="rpmLimitEnabled" class="space-y-4">
            <div>
              <label class="input-label">{{ t('admin.accounts.quotaControl.rpmLimit.baseRpm') }}</label>
              <input
                v-model.number="baseRpm"
                type="number"
                min="1"
                max="1000"
                step="1"
                class="input"
                :placeholder="t('admin.accounts.quotaControl.rpmLimit.baseRpmPlaceholder')"
              />
              <p class="input-hint">{{ t('admin.accounts.quotaControl.rpmLimit.baseRpmHint') }}</p>
            </div>

            <div>
              <label class="input-label">{{ t('admin.accounts.quotaControl.rpmLimit.strategy') }}</label>
              <div class="flex gap-2">
                <button
                  type="button"
                  @click="rpmStrategy = 'tiered'"
                  :class="[
                    'flex-1 rounded-lg px-3 py-2 text-sm font-medium transition-all',
                    rpmStrategy === 'tiered'
                      ? 'bg-primary-100 text-primary-700 dark:bg-primary-900/30 dark:text-primary-400'
                      : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
                  ]"
                >
                  <div class="text-center">
                    <div>{{ t('admin.accounts.quotaControl.rpmLimit.strategyTiered') }}</div>
                    <div class="mt-0.5 text-[10px] opacity-70">{{ t('admin.accounts.quotaControl.rpmLimit.strategyTieredHint') }}</div>
                  </div>
                </button>
                <button
                  type="button"
                  @click="rpmStrategy = 'sticky_exempt'"
                  :class="[
                    'flex-1 rounded-lg px-3 py-2 text-sm font-medium transition-all',
                    rpmStrategy === 'sticky_exempt'
                      ? 'bg-primary-100 text-primary-700 dark:bg-primary-900/30 dark:text-primary-400'
                      : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-600 dark:text-gray-400 dark:hover:bg-dark-500'
                  ]"
                >
                  <div class="text-center">
                    <div>{{ t('admin.accounts.quotaControl.rpmLimit.strategyStickyExempt') }}</div>
                    <div class="mt-0.5 text-[10px] opacity-70">{{ t('admin.accounts.quotaControl.rpmLimit.strategyStickyExemptHint') }}</div>
                  </div>
                </button>
              </div>
            </div>

            <div v-if="rpmStrategy === 'tiered'">
              <label class="input-label">{{ t('admin.accounts.quotaControl.rpmLimit.stickyBuffer') }}</label>
              <input
                v-model.number="rpmStickyBuffer"
                type="number"
                min="1"
                step="1"
                class="input"
                :placeholder="t('admin.accounts.quotaControl.rpmLimit.stickyBufferPlaceholder')"
              />
              <p class="input-hint">{{ t('admin.accounts.quotaControl.rpmLimit.stickyBufferHint') }}</p>
            </div>

          </div>

          <!-- 用户消息限速模式（独立于 RPM 开关，始终可见） -->
          <div class="mt-4">
            <label class="input-label">{{ t('admin.accounts.quotaControl.rpmLimit.userMsgQueue') }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400 mb-2">
              {{ t('admin.accounts.quotaControl.rpmLimit.userMsgQueueHint') }}
            </p>
            <div class="flex space-x-2">
              <button type="button" v-for="opt in umqModeOptions" :key="opt.value"
                @click="userMsgQueueMode = opt.value"
                :class="[
                  'px-3 py-1.5 text-sm rounded-md border transition-colors',
                  userMsgQueueMode === opt.value
                    ? 'bg-primary-600 text-white border-primary-600'
                    : 'bg-white dark:bg-dark-700 text-gray-700 dark:text-gray-300 border-gray-300 dark:border-dark-500 hover:bg-gray-50 dark:hover:bg-dark-600'
                ]">
                {{ opt.label }}
              </button>
            </div>
          </div>
        </div>

        <!-- TLS Fingerprint -->
        <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="flex items-center justify-between">
            <div>
              <label class="input-label mb-0">{{ t('admin.accounts.quotaControl.tlsFingerprint.label') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.quotaControl.tlsFingerprint.hint') }}
              </p>
            </div>
            <button
              type="button"
              role="switch"
              :aria-checked="tlsFingerprintEnabled"
              :aria-label="t('admin.accounts.quotaControl.tlsFingerprint.label')"
              @click="tlsFingerprintEnabled = !tlsFingerprintEnabled"
              :class="[
                'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                tlsFingerprintEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                  tlsFingerprintEnabled ? 'translate-x-5' : 'translate-x-0'
                ]"
              />
            </button>
          </div>
        </div>

        <!-- Session ID Masking -->
        <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="flex items-center justify-between">
            <div>
              <label class="input-label mb-0">{{ t('admin.accounts.quotaControl.sessionIdMasking.label') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.quotaControl.sessionIdMasking.hint') }}
              </p>
            </div>
            <button
              type="button"
              @click="sessionIdMaskingEnabled = !sessionIdMaskingEnabled"
              :class="[
                'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                sessionIdMaskingEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                  sessionIdMaskingEnabled ? 'translate-x-5' : 'translate-x-0'
                ]"
              />
            </button>
          </div>
        </div>

        <!-- Cache TTL Override -->
        <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="flex items-center justify-between">
            <div>
              <label class="input-label mb-0">{{ t('admin.accounts.quotaControl.cacheTTLOverride.label') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.quotaControl.cacheTTLOverride.hint') }}
              </p>
            </div>
            <button
              type="button"
              @click="cacheTTLOverrideEnabled = !cacheTTLOverrideEnabled"
              :class="[
                'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
                cacheTTLOverrideEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                  cacheTTLOverrideEnabled ? 'translate-x-5' : 'translate-x-0'
                ]"
              />
            </button>
          </div>
          <div v-if="cacheTTLOverrideEnabled" class="mt-3">
            <label class="input-label text-xs">{{ t('admin.accounts.quotaControl.cacheTTLOverride.target') }}</label>
            <select
              v-model="cacheTTLOverrideTarget"
              class="mt-1 block w-full rounded-md border border-gray-300 bg-white px-3 py-2 text-sm shadow-xs focus:border-primary-500 focus:outline-hidden focus:ring-1 focus:ring-primary-500 dark:border-dark-500 dark:bg-dark-700 dark:text-white"
            >
              <option value="5m">5m</option>
              <option value="1h">1h</option>
            </select>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.quotaControl.cacheTTLOverride.targetHint') }}
            </p>
          </div>
        </div>
      </div>

      <div>
        <label class="input-label">{{ t('admin.accounts.proxy') }}</label>
        <ProxySelector v-model="form.proxy_id" :proxies="proxies" />
      </div>

      <div :class="isAntigravity ? 'grid grid-cols-2 gap-4' : isGrok ? 'grid grid-cols-3 gap-4' : 'grid grid-cols-2 gap-4 lg:grid-cols-4'">
        <div>
          <label class="input-label">{{ t('admin.accounts.concurrency') }}</label>
          <input v-model.number="form.concurrency" type="number" min="1" class="input"
            @input="form.concurrency = Math.max(1, form.concurrency || 1)" />
          <p v-if="isAntigravity" class="input-hint">{{ t('admin.accounts.antigravity.concurrencyHint') }}</p>
        </div>
        <div v-if="!isAntigravity && !isGrok">
          <label class="input-label">{{ t('admin.accounts.loadFactor') }}</label>
          <input v-model.number="form.load_factor" type="number" min="1"
            class="input" :placeholder="String(form.concurrency || 1)"
            @input="form.load_factor = (form.load_factor &amp;&amp; form.load_factor >= 1) ? form.load_factor : null" />
          <p class="input-hint">{{ t('admin.accounts.loadFactorHint') }}</p>
        </div>
        <div>
          <label class="input-label">{{ t('admin.accounts.priority') }}</label>
          <input
            v-model.number="form.priority"
            type="number"
            min="1"
            class="input"
            data-tour="account-form-priority"
          />
          <p class="input-hint">{{ t('admin.accounts.priorityHint') }}</p>
        </div>
        <div v-if="!isAntigravity">
          <label class="input-label">{{ t('admin.accounts.billingRateMultiplier') }}</label>
          <input v-model.number="form.rate_multiplier" type="number" min="0" step="0.001" class="input" />
          <p class="input-hint">{{ t('admin.accounts.billingRateMultiplierHint') }}</p>
        </div>
      </div>
      <div v-if="!isAntigravity && !isGrok" class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <label class="input-label">{{ t('admin.accounts.expiresAt') }}</label>
        <input v-model="expiresAtInput" type="datetime-local" class="input" />
        <p class="input-hint">{{ t('admin.accounts.expiresAtHint') }}</p>
      </div>

      <!-- OpenAI WS Mode 三态（off/ctx_pool/passthrough） -->
      <div
        v-if="form.platform === 'openai' && (accountCategory === 'oauth-based' || (accountCategory === 'apikey' && !isOpenAINativeRelay))"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <div class="flex items-center justify-between">
          <div>
            <label class="input-label mb-0">{{ t('admin.accounts.openai.wsMode') }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.openai.wsModeDesc') }}
            </p>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t(openAIWSModeConcurrencyHintKey) }}
            </p>
          </div>
          <div class="w-52">
            <Select v-model="openaiResponsesWebSocketV2Mode" :options="openAIWSModeOptions" />
          </div>
        </div>
      </div>

      <!-- Anthropic API Key 自动透传开关 -->
      <div
        v-if="form.platform === 'anthropic' && accountCategory === 'apikey'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <div class="flex items-center justify-between">
          <div>
            <label class="input-label mb-0">{{ t('admin.accounts.anthropic.apiKeyPassthrough') }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.anthropic.apiKeyPassthroughDesc') }}
            </p>
          </div>
          <button
            type="button"
            @click="toggleAnthropicPassthrough"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              anthropicPassthroughEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
            ]"
          >
            <span
              :class="[
                'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                anthropicPassthroughEnabled ? 'translate-x-5' : 'translate-x-0'
              ]"
            />
          </button>
        </div>
      </div>

      <!-- Platform relay: may be listed in free pricing (ask) tiers -->
      <div
        v-if="form.platform === 'anthropic' && accountCategory === 'apikey'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
        data-testid="market-platform-relay"
      >
        <div class="flex items-center justify-between">
          <div>
            <label class="input-label mb-0">{{ t('admin.accounts.anthropic.marketPlatformRelay') }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.anthropic.marketPlatformRelayDesc') }}
            </p>
          </div>
          <button
            type="button"
            data-testid="market-platform-relay-toggle"
            :aria-pressed="marketPlatformRelayEnabled"
            @click="toggleMarketPlatformRelay"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              marketPlatformRelayEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
            ]"
          >
            <span
              :class="[
                'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                marketPlatformRelayEnabled ? 'translate-x-5' : 'translate-x-0'
              ]"
            />
          </button>
        </div>
      </div>

      <!-- OpenAI OAuth Codex 官方客户端限制开关 -->
      <div
        v-if="form.platform === 'openai' && accountCategory === 'oauth-based'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <div class="flex items-center justify-between">
          <div>
            <label class="input-label mb-0">{{ t('admin.accounts.openai.codexCLIOnly') }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.openai.codexCLIOnlyDesc') }}
            </p>
          </div>
          <button
            type="button"
            @click="codexCLIOnlyEnabled = !codexCLIOnlyEnabled"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              codexCLIOnlyEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
            ]"
          >
            <span
              :class="[
                'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                codexCLIOnlyEnabled ? 'translate-x-5' : 'translate-x-0'
              ]"
            />
          </button>
        </div>
      </div>

      <!-- OpenAI OAuth Codex TLS 指纹（默认关闭，与 Anthropic 默认开启的开关相互独立） -->
      <div
        v-if="form.platform === 'openai' && accountCategory === 'oauth-based'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <div class="flex items-center justify-between">
          <div>
            <label class="input-label mb-0">{{ t('admin.accounts.openai.codexTLSFingerprint') }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.openai.codexTLSFingerprintDesc') }}
            </p>
          </div>
          <button
            type="button"
            role="switch"
            :aria-checked="codexTLSFingerprintEnabled"
            :aria-label="t('admin.accounts.openai.codexTLSFingerprint')"
            data-testid="codex-tls-fingerprint-toggle"
            @click="codexTLSFingerprintEnabled = !codexTLSFingerprintEnabled"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              codexTLSFingerprintEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
            ]"
          >
            <span
              :class="[
                'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                codexTLSFingerprintEnabled ? 'translate-x-5' : 'translate-x-0'
              ]"
            />
          </button>
        </div>
      </div>

      <!-- OpenAI OAuth Codex installation-id 改写策略 -->
      <div
        v-if="form.platform === 'openai' && accountCategory === 'oauth-based'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <label class="input-label" for="create-codex-installation-id-mode">
          {{ t('admin.accounts.openai.codexInstallationIDMode') }}
        </label>
        <select
          id="create-codex-installation-id-mode"
          v-model="codexInstallationIDMode"
          data-testid="codex-installation-id-mode-select"
          class="input"
        >
          <option value="passthrough">{{ t('admin.accounts.openai.codexInstallationIDModePassthrough') }}</option>
          <option value="platform">{{ t('admin.accounts.openai.codexInstallationIDModePlatform') }}</option>
          <option value="device">{{ t('admin.accounts.openai.codexInstallationIDModeDevice') }}</option>
        </select>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
          {{
            codexInstallationIDMode === 'platform'
              ? t('admin.accounts.openai.codexInstallationIDModePlatformHint')
              : codexInstallationIDMode === 'device'
                ? t('admin.accounts.openai.codexInstallationIDModeDeviceHint')
                : t('admin.accounts.openai.codexInstallationIDModePassthroughHint')
          }}
        </p>
      </div>

      <!-- OpenAI OAuth Codex UA 策略（关闭 / 同系统归一化 / 固定单一 UA） -->
      <div
        v-if="form.platform === 'openai' && accountCategory === 'oauth-based'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <label for="create-codex-ua-mode" class="input-label mb-1">
          {{ t('admin.accounts.openai.codexUAPolicy') }}
        </label>
        <p class="mb-2 text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.openai.codexUAPolicyDesc') }}
        </p>
        <select
          id="create-codex-ua-mode"
          v-model="codexUAMode"
          data-testid="codex-ua-mode-select"
          class="input"
        >
          <option value="off">{{ t('admin.accounts.openai.codexUAModeOff') }}</option>
          <option value="normalize">{{ t('admin.accounts.openai.codexUAModeNormalize') }}</option>
          <option value="fixed">{{ t('admin.accounts.openai.codexUAModeFixed') }}</option>
        </select>
        <div v-if="codexUAMode === 'fixed'" class="mt-3">
          <label for="create-codex-ua-fixed-preset" class="input-label mb-1">
            {{ t('admin.accounts.openai.codexUAFixedPreset') }}
          </label>
          <select
            id="create-codex-ua-fixed-preset"
            v-model="codexUAFixedPreset"
            data-testid="codex-ua-fixed-preset-select"
            class="input"
          >
            <option value="linux">{{ t('admin.accounts.openai.codexUAFixedPresetLinux') }}</option>
            <option value="windows">{{ t('admin.accounts.openai.codexUAFixedPresetWindows') }}</option>
            <option value="macos">{{ t('admin.accounts.openai.codexUAFixedPresetMacOS') }}</option>
          </select>
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.accounts.openai.codexUAFixedPresetHint') }}
          </p>
        </div>
      </div>

      <!-- 客户端系统路由策略（Anthropic OAuth/SetupToken 与 OpenAI OAuth） -->
      <div
        v-if="(form.platform === 'anthropic' || form.platform === 'openai') && accountCategory === 'oauth-based'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <ClientOSRoutingField
          v-model:mode="clientOSRoutingMode"
          v-model:targets="clientOSRoutingTargets"
          id-prefix="create-client-os-routing"
        />
      </div>

      <!-- OpenAI OAuth Session Limit -->
      <div
        v-if="form.platform === 'openai' && accountCategory === 'oauth-based'"
        class="rounded-lg border border-gray-200 p-4 dark:border-dark-600"
      >
        <div class="mb-3 flex items-center justify-between">
          <div>
            <label class="input-label mb-0">{{ t('admin.accounts.quotaControl.sessionLimit.label') }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.quotaControl.sessionLimit.hint') }}
            </p>
          </div>
          <button
            type="button"
            role="switch"
            :aria-checked="sessionLimitEnabled"
            :aria-label="t('admin.accounts.quotaControl.sessionLimit.label')"
            data-testid="openai-session-limit-toggle"
            @click="toggleSessionLimit"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              sessionLimitEnabled ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
            ]"
          >
            <span
              :class="[
                'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                sessionLimitEnabled ? 'translate-x-5' : 'translate-x-0'
              ]"
            />
          </button>
        </div>

        <div v-if="sessionLimitEnabled" class="grid grid-cols-2 gap-4">
          <div>
            <label class="input-label">{{ t('admin.accounts.quotaControl.sessionLimit.maxSessions') }}</label>
            <input
              v-model.number="maxSessions"
              type="number"
              min="1"
              step="1"
              class="input"
              placeholder="10"
            />
            <p class="input-hint">{{ t('admin.accounts.quotaControl.sessionLimit.maxSessionsHint') }}</p>
          </div>
          <div>
            <label class="input-label">{{ t('admin.accounts.quotaControl.sessionLimit.idleTimeout') }}</label>
            <div class="relative">
              <input
                v-model.number="sessionIdleTimeout"
                type="number"
                min="1"
                max="1440"
                step="1"
                class="input pr-12"
                placeholder="15"
              />
              <span class="absolute right-3 top-1/2 -translate-y-1/2 text-gray-500 dark:text-gray-400">{{ t('common.minutes') }}</span>
            </div>
            <p class="input-hint">{{ t('admin.accounts.quotaControl.sessionLimit.idleTimeoutHint') }}</p>
          </div>
        </div>
      </div>

      <div
        v-if="form.platform === 'anthropic'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <label class="input-label" for="create-account-blocked-model-patterns">
          {{ t('admin.accounts.accountBlockedModels') }}
        </label>
        <textarea
          id="create-account-blocked-model-patterns"
          v-model="blockedModelPatternsText"
          rows="3"
          class="input font-mono text-sm"
          :placeholder="t('admin.accounts.accountBlockedModelsPlaceholder')"
        />
        <p class="input-hint">{{ t('admin.accounts.accountBlockedModelsHint') }}</p>
      </div>

      <!-- Account-level allowlists (specified users or API keys) -->
      <AccountAllowListSection
        v-if="!isAntigravity"
        v-model:enabled="carpoolUsersOnly"
        v-model:user-ids="carpoolUserIDs"
        v-model:api-keys="carpoolAPIKeys"
      />

      <div v-if="!isAntigravity && !isGrok">
        <div class="flex items-center justify-between">
          <div>
            <label class="input-label mb-0">{{
              t('admin.accounts.autoPauseOnExpired')
            }}</label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.accounts.autoPauseOnExpiredDesc') }}
            </p>
          </div>
          <button
            type="button"
            @click="autoPauseOnExpired = !autoPauseOnExpired"
            :class="[
              'relative inline-flex h-6 w-11 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2',
              autoPauseOnExpired ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'
            ]"
          >
            <span
              :class="[
                'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out',
                autoPauseOnExpired ? 'translate-x-5' : 'translate-x-0'
              ]"
            />
          </button>
        </div>
      </div>

      <div v-if="!authStore.isSimpleMode" class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <!-- Group Selection - 仅标准模式显示 -->
        <p
          v-if="(isAntigravity || isGrok) && effectiveGroupsLoadState !== 'loaded'"
          data-testid="antigravity-groups-unavailable"
          class="mb-2 text-xs text-amber-700 dark:text-amber-400"
        >
          {{ isGrok ? t('admin.accounts.grok.groupsLoadRequired') : t('admin.accounts.antigravity.groupsLoadRequired') }}
        </p>
        <div :class="(isAntigravity || isGrok) && effectiveGroupsLoadState !== 'loaded' && 'pointer-events-none opacity-50'">
          <GroupSelector
            v-model="form.group_ids"
            :groups="createGroupOptions"
            :platform="form.platform"
            data-tour="account-form-groups"
          />
        </div>
        <p v-if="isAntigravity" class="input-hint mt-1">
          {{ t('admin.accounts.antigravity.selfUseGroupHint') }}
        </p>
        <p v-if="isGrok" class="input-hint mt-1">
          {{ t('admin.accounts.grok.groupHint') }}
        </p>
      </div>

    </form>

    <!-- Step 2: OAuth Authorization -->
    <div v-else class="space-y-5">
      <GrokDeviceCodeFlow
        v-if="isGrok"
        :session-id="grokOAuth.sessionId.value"
        :user-code="grokOAuth.userCode.value"
        :verification-uri="grokOAuth.verificationUri.value"
        :verification-uri-complete="grokOAuth.verificationUriComplete.value"
        :expires-at="grokOAuth.expiresAt.value"
        :loading="grokOAuth.loading.value"
        :pending-hint="grokOAuth.pendingHint.value"
        :error="grokOAuth.error.value"
        @generate="handleGenerateUrl"
      />
      <OAuthAuthorizationFlow
        v-else
        ref="oauthFlowRef"
        :add-method="form.platform === 'anthropic' ? addMethod : 'oauth'"
        :auth-url="currentAuthUrl"
        :session-id="currentSessionId"
        :loading="currentOAuthLoading"
        :error="currentOAuthError"
        :show-help="form.platform === 'anthropic'"
        :show-proxy-warning="form.platform === 'anthropic' && !!form.proxy_id"
        :allow-multiple="form.platform === 'anthropic'"
        :show-cookie-option="form.platform === 'anthropic'"
        :show-refresh-token-option="form.platform === 'openai'"
        :show-credentials-json-option="form.platform === 'anthropic' && addMethod === 'oauth' && claudeOAuthMode === 'single_device'"
        :show-setup-token-option="form.platform === 'anthropic' && addMethod === 'setup-token'"
        :platform="form.platform"
        @generate-url="handleGenerateUrl"
        @cookie-auth="handleCookieAuth"
        @validate-refresh-token="handleValidateRefreshToken"
        @import-claude-credentials-json="handleImportClaudeCredentialsJson"
        @import-claude-setup-token="handleImportClaudeSetupToken"
      />

    </div>

    <template #footer>
      <div v-if="step === 1" class="flex justify-end gap-3">
        <button @click="handleClose" type="button" class="btn btn-secondary">
          {{ t('common.cancel') }}
        </button>
        <button
          type="submit"
          form="create-account-form"
          :disabled="submitting"
          class="btn btn-primary"
          data-tour="account-form-submit"
        >
          <svg
            v-if="submitting"
            class="-ml-1 mr-2 h-4 w-4 animate-spin"
            fill="none"
            viewBox="0 0 24 24"
          >
            <circle
              class="opacity-25"
              cx="12"
              cy="12"
              r="10"
              stroke="currentColor"
              stroke-width="4"
            ></circle>
            <path
              class="opacity-75"
              fill="currentColor"
              d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
            ></path>
          </svg>
          {{
            isOAuthFlow
              ? t('common.next')
              : submitting
                ? t('admin.accounts.creating')
                : t('common.create')
          }}
        </button>
      </div>
      <div v-else class="flex justify-between gap-3">
        <button
          type="button"
          class="btn btn-secondary disabled:cursor-not-allowed disabled:opacity-50"
          :disabled="(isAntigravity || isGrok) && currentOAuthLoading"
          @click="goBackToBasicInfo"
        >
          {{ t('common.back') }}
        </button>
        <button
          v-if="isManualInputMethod"
          type="button"
          :disabled="!canExchangeCode"
          :data-testid="isGrok ? 'grok-complete-auth' : undefined"
          class="btn btn-primary"
          @click="handleExchangeCode"
        >
          <svg
            v-if="currentOAuthLoading"
            class="-ml-1 mr-2 h-4 w-4 animate-spin"
            fill="none"
            viewBox="0 0 24 24"
          >
            <circle
              class="opacity-25"
              cx="12"
              cy="12"
              r="10"
              stroke="currentColor"
              stroke-width="4"
            ></circle>
            <path
              class="opacity-75"
              fill="currentColor"
              d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
            ></path>
          </svg>
          {{
            currentOAuthLoading
              ? t('admin.accounts.oauth.verifying')
              : isGrok
                ? t('admin.accounts.grok.completeAndCreate')
                : t('admin.accounts.oauth.completeAuth')
          }}
        </button>
      </div>
    </template>
  </BaseDialog>

  <HostedOwnerPromptDialog :question="hostedOwnerQuestion" @choose="chooseHostedOwner" />
</template>

<script setup lang="ts">
import { ref, reactive, computed, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import {
  claudeModels,
  getPresetMappingsByPlatform,
  getModelsByPlatform,
  commonErrorCodes,
  buildModelMappingObject
} from '@/composables/useModelWhitelist'
import { useAuthStore } from '@/stores/auth'
import { adminAPI } from '@/api/admin'
import {
  useAccountOAuth,
  type AddMethod,
  type AuthInputMethod
} from '@/composables/useAccountOAuth'
import { useOpenAIOAuth } from '@/composables/useOpenAIOAuth'
import {
  resolveAntigravityExchangeParams,
  useAntigravityOAuth,
  type AntigravityCallbackParseResult
} from '@/composables/useAntigravityOAuth'
import { useGrokOAuth } from '@/composables/useGrokOAuth'
import { localizeAntigravityWarnings } from '@/api/admin/antigravity'
import {
  antigravityPlatformEnabled,
  grokPlatformEnabled,
  isAntigravityAccountBindableGroup,
  isGrokAccountBindableGroup
} from '@/utils/platforms'
import type {
  CarpoolAPIKeyRef,
  Proxy,
  AdminGroup,
  AccountPlatform,
  AccountWritablePlatform,
  AccountType,
  CreateAccountRequest
} from '@/types'
import AccountAllowListSection from './AccountAllowListSection.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import ModelWhitelistSelector from '@/components/account/ModelWhitelistSelector.vue'
import QuotaLimitCard from '@/components/account/QuotaLimitCard.vue'
import { applyInterceptWarmup } from '@/components/account/credentialsBuilder'
import { formatDateTimeLocalInput, parseDateTimeLocalInput } from '@/utils/format'
import { createStableObjectKeyResolver } from '@/utils/stableObjectKey'
import { normalizeCarpoolEvictIdleHours } from '@/utils/carpoolEvictIdle'
import { buildClaudeSetupTokenCredentials } from '@/utils/claudeSetupToken'
import { parseAccountBlockedModelPatterns } from '@/utils/accountBlockedModels'
import {
  // OPENAI_WS_MODE_CTX_POOL,
  OPENAI_WS_MODE_OFF,
  OPENAI_WS_MODE_PASSTHROUGH,
  isOpenAIWSModeEnabled,
  resolveOpenAIWSModeConcurrencyHintKey,
  type OpenAIWSMode
} from '@/utils/openaiWsMode'
import {
  OPENAI_UPSTREAM_PROTOCOL_CODEX_NATIVE_RELAY_V1,
  OPENAI_UPSTREAM_PROTOCOL_PLATFORM_COMPAT,
  type OpenAIUpstreamProtocol
} from '@/utils/openaiUpstreamProtocol'
import OAuthAuthorizationFlow from './OAuthAuthorizationFlow.vue'
import GrokDeviceCodeFlow from './GrokDeviceCodeFlow.vue'
import ClientOSRoutingField, {
  type ClientOSRoutingMode,
  type ClientOSFamily
} from './ClientOSRoutingField.vue'
import HostedOwnerPromptDialog from '@/components/admin/account/HostedOwnerPromptDialog.vue'
import { useHostedOwnerPrompt, type HostedOwnerOffer } from '@/composables/useHostedOwnerPrompt'
import type { HostedOwnerAssignRequest } from '@/utils/hostedOwnerPrompt'

// Type for exposed OAuthAuthorizationFlow component
// Note: defineExpose automatically unwraps refs, so we use the unwrapped types
interface OAuthFlowExposed {
  authCode: string
  oauthState: string
  antigravityCallback?: AntigravityCallbackParseResult
  sessionKey: string
  refreshToken: string
  sessionToken: string
  credentialsJson?: string
  setupToken?: string
  inputMethod: AuthInputMethod
  reset: () => void
}

const { t } = useI18n()
const authStore = useAuthStore()

const oauthStepTitle = computed(() => {
  if (form.platform === 'openai') return t('admin.accounts.oauth.openai.title')
  if (form.platform === 'antigravity') return t('admin.accounts.oauth.antigravity.title')
  if (form.platform === 'grok') return t('admin.accounts.grok.deviceFlowTitle')
  return t('admin.accounts.oauth.title')
})

// Platform-specific hints for API Key type
const baseUrlHint = computed(() => {
  if (form.platform === 'openai') return t('admin.accounts.openai.baseUrlHint')
  return t('admin.accounts.baseUrlHint')
})

const apiKeyHint = computed(() => {
  if (form.platform === 'openai') return t('admin.accounts.openai.apiKeyHint')
  return t('admin.accounts.apiKeyHint')
})

interface Props {
  show: boolean
  proxies: Proxy[]
  groups: AdminGroup[]
  /** false while the group list is loading or failed to load (an empty selection's default group is then unknown). */
  groupsLoaded?: boolean
  groupsLoadState?: 'loading' | 'loaded' | 'failed'
}

const props = withDefaults(defineProps<Props>(), { groupsLoaded: true })
const effectiveGroupsLoadState = computed<'loading' | 'loaded' | 'failed'>(
  () => props.groupsLoadState ?? (props.groupsLoaded ? 'loaded' : 'failed')
)
const emit = defineEmits<{
  close: []
  created: []
  /** Accounts created with the hosted group the admin chose to make the owner's (set after the save). */
  'owner-assign': [request: HostedOwnerAssignRequest]
}>()

const appStore = useAppStore()

// Hosted group owner (托管组号主). Confirming step 1 takes ONE binding snapshot — the admin
// group ids, judged once (the prompt), with the owner choice for them — and every later
// step of that save uses the snapshot: every create of a batch, the result. A snapshot
// whose groups no longer match the form when the prompt returns (or that a later submit
// replaced) never advances or saves: the admin submits
// again and the new groups are judged again. Step-2 actions take the snapshot confirmed
// in step 1 when they start, so a batch never reads groups changed after "返回". The
// parent sets the owner, after the save, for exactly the accounts created with the group.
const { question: hostedOwnerQuestion, choose: chooseHostedOwner, resolvePlan: resolveHostedOwnerPlan } = useHostedOwnerPrompt()
interface HostedOwnerSession {
  offer: HostedOwnerOffer
  /** The platform and default-group bindings at the time of the choice (empty selection). */
  platform: string
  defaultGroupIds: number[]
  created: Array<{ id: number; name: string }>
}
interface StandardCreateBinding {
  kind: 'standard'
  seq: number
  platform: AccountPlatform
  /** The account type at confirmation (oauth / setup-token / apikey / bedrock). */
  type: AccountType
  groupIds: number[]
  owner: HostedOwnerSession | null
}
interface AntigravityCreateBinding {
  kind: 'antigravity'
  seq: number
  platform: 'antigravity'
  type: 'oauth'
  name: string
  notes: string
  proxyId: number | null
  concurrency: number
  priority: number
  groupIds: number[]
}
interface GrokCreateBinding {
  kind: 'grok'
  seq: number
  platform: 'grok'
  type: 'oauth'
  name: string
  notes: string
  proxyId: number | null
  concurrency: number
  priority: number
  rateMultiplier: number
  groupIds: number[]
  carpoolUsersOnly: boolean
  carpoolUserIds: number[]
  carpoolApiKeyIds: number[]
}
type CreateBinding = StandardCreateBinding | AntigravityCreateBinding | GrokCreateBinding
/** The binding confirmed in step 1, read only when a step-2 action starts. */
let step2Binding: CreateBinding | null = null
let bindingSeq = 0
let modalGen = 0

// With no group the server binds `<platform>-default`; null = unknown (the group list is
// not loaded, so whether such a group exists, and whose it is, cannot be told).
const defaultCreateGroupIds = (platform: string): number[] | null =>
  effectiveGroupsLoadState.value === 'loaded'
    ? props.groups.filter(g => g.platform === platform && g.name === `${platform}-default`).map(g => g.id)
    : null

const sameGroupIds = (a: readonly number[], b: readonly number[]) => {
  const left = new Set(a)
  const right = new Set(b)
  return left.size === right.size && [...left].every(id => right.has(id))
}

/** Still the latest confirmation, and the form still has the groups it was judged on. */
const bindingUsable = (binding: CreateBinding): boolean => {
  if (binding.seq !== bindingSeq) return false
  if (binding.platform !== form.platform || binding.type !== form.type || !sameGroupIds(binding.groupIds, form.group_ids)) {
    appStore.showInfo(t('admin.accounts.hostedOwner.groupsChanged'))
    return false
  }
  return true
}

const requireStandardBinding = (): StandardCreateBinding | null => {
  const binding = step2Binding
  if (!binding || binding.kind !== 'standard') {
    appStore.showInfo(t('admin.accounts.hostedOwner.groupsChanged'))
    return null
  }
  return binding
}

/** Judges the form's groups once; null = the admin went back (or the groups changed meanwhile). */
const confirmCreateBinding = async (): Promise<StandardCreateBinding | null> => {
  if (form.platform !== 'anthropic' && form.platform !== 'openai') return null
  const seq = ++bindingSeq
  const platform: AccountPlatform = form.platform
  const type = form.type
  // 只保留属于当前平台的分组（切换平台前选的分组不能带到另一个平台）
  const platformGroupIds = new Set(props.groups.filter(g => g.platform === platform).map(g => g.id))
  if (form.group_ids.some(id => !platformGroupIds.has(id))) {
    form.group_ids = form.group_ids.filter(id => platformGroupIds.has(id))
  }
  const groupIds = [...form.group_ids]
  const defaults = groupIds.length > 0 ? [] : defaultCreateGroupIds(platform)
  const { proceed, plan } = await resolveHostedOwnerPlan({
    groupIds: groupIds.length > 0 ? groupIds : (defaults ?? []),
    groups: props.groups,
    bindingsUnknown: defaults === null
  })
  if (!proceed) return null
  const binding: StandardCreateBinding = {
    kind: 'standard',
    seq,
    platform,
    type,
    groupIds,
    owner: plan ? { offer: plan, platform, defaultGroupIds: defaults ?? [], created: [] } : null
  }
  return bindingUsable(binding) ? binding : null
}

const createAccountRecorded = async (payload: CreateAccountRequest, owner: HostedOwnerSession | null) => {
  const extra: Record<string, unknown> = { ...((payload.extra as Record<string, unknown>) || {}) }
  if (carpoolUsersOnly.value) {
    extra.claude_oauth_carpool_users_only = true
  }
  const enrichedPayload: CreateAccountRequest = {
    ...payload,
    extra: Object.keys(extra).length > 0 ? extra : payload.extra
  }
  const created = await adminAPI.accounts.create(enrichedPayload)
  // A successful create has bound its groups (the server fails the request otherwise).
  const bound = payload.group_ids && payload.group_ids.length > 0
    ? payload.group_ids
    : owner && payload.platform === owner.platform ? owner.defaultGroupIds : []
  if (owner && created?.id && bound.includes(owner.offer.groupId)) {
    owner.created.push({ id: created.id, name: created.name || payload.name })
  }
  return created
}

const notifyCreated = (owner: HostedOwnerSession | null) => {
  emit('created')
  // splice: never handed over twice (a later batch retry reports only its own accounts).
  const accounts = owner ? owner.created.splice(0) : []
  if (owner && accounts.length > 0) {
    const { groupId, groupName, ownerUserId, ownerEmail } = owner.offer
    emit('owner-assign', { groupId, groupName, ownerUserId, ownerEmail, accounts })
  }
}

// OAuth composables
const oauth = useAccountOAuth() // For Anthropic OAuth
const openaiOAuth = useOpenAIOAuth() // For OpenAI OAuth
const antigravityOAuth = useAntigravityOAuth() // For Antigravity OAuth
const grokOAuth = useGrokOAuth() // For Grok Device Code OAuth

// Computed: current OAuth state for template binding
const currentAuthUrl = computed(() => {
  if (form.platform === 'openai') return openaiOAuth.authUrl.value
  if (form.platform === 'antigravity') return antigravityOAuth.authUrl.value
  if (form.platform === 'anthropic') return oauth.authUrl.value
  return ''
})

const currentSessionId = computed(() => {
  if (form.platform === 'openai') return openaiOAuth.sessionId.value
  if (form.platform === 'antigravity') return antigravityOAuth.sessionId.value
  if (form.platform === 'grok') return grokOAuth.sessionId.value
  if (form.platform === 'anthropic') return oauth.sessionId.value
  return ''
})

const currentOAuthLoading = computed(() => {
  if (form.platform === 'openai') return openaiOAuth.loading.value
  if (form.platform === 'antigravity') return antigravityOAuth.loading.value
  if (form.platform === 'grok') return grokOAuth.loading.value
  if (form.platform === 'anthropic') return oauth.loading.value
  return false
})

const currentOAuthError = computed(() => {
  if (form.platform === 'openai') return openaiOAuth.error.value
  if (form.platform === 'antigravity') return antigravityOAuth.error.value
  if (form.platform === 'grok') return grokOAuth.error.value
  if (form.platform === 'anthropic') return oauth.error.value
  return ''
})

// Refs
const oauthFlowRef = ref<OAuthFlowExposed | null>(null)

// Model mapping type
interface ModelMapping {
  from: string
  to: string
}

interface TempUnschedRuleForm {
  error_code: number | null
  keywords: string
  duration_minutes: number | null
  description: string
}

// State
const step = ref(1)
const submitting = ref(false)
const accountCategory = ref<'oauth-based' | 'apikey' | 'bedrock'>('oauth-based') // UI selection for account category
const addMethod = ref<AddMethod>('oauth') // For oauth-based: 'oauth' or 'setup-token'
const apiKeyBaseUrl = ref('https://api.anthropic.com')
const apiKeyValue = ref('')
const editQuotaLimit = ref<number | null>(null)
const editQuotaDailyLimit = ref<number | null>(null)
const editQuotaWeeklyLimit = ref<number | null>(null)
const editDailyResetMode = ref<'rolling' | 'fixed' | null>(null)
const editDailyResetHour = ref<number | null>(null)
const editWeeklyResetMode = ref<'rolling' | 'fixed' | null>(null)
const editWeeklyResetDay = ref<number | null>(null)
const editWeeklyResetHour = ref<number | null>(null)
const editResetTimezone = ref<string | null>(null)
const modelMappings = ref<ModelMapping[]>([])
const modelRestrictionMode = ref<'whitelist' | 'mapping'>('whitelist')
const allowedModels = ref<string[]>([])
const blockedModelPatternsText = ref('')
const DEFAULT_POOL_MODE_RETRY_COUNT = 3
const MAX_POOL_MODE_RETRY_COUNT = 10
const poolModeEnabled = ref(false)
const poolModeRetryCount = ref(DEFAULT_POOL_MODE_RETRY_COUNT)
const customErrorCodesEnabled = ref(false)
const selectedErrorCodes = ref<number[]>([])
const customErrorCodeInput = ref<number | null>(null)
const interceptWarmupRequests = ref(false)
const autoPauseOnExpired = ref(true)
const openaiOAuthResponsesWebSocketV2Mode = ref<OpenAIWSMode>(OPENAI_WS_MODE_PASSTHROUGH)
const openaiAPIKeyResponsesWebSocketV2Mode = ref<OpenAIWSMode>(OPENAI_WS_MODE_PASSTHROUGH)
const openaiUpstreamProtocol = ref<OpenAIUpstreamProtocol>(OPENAI_UPSTREAM_PROTOCOL_PLATFORM_COMPAT)
const isOpenAINativeRelay = computed(
  () =>
    form.platform === 'openai' &&
    accountCategory.value === 'apikey' &&
    openaiUpstreamProtocol.value === OPENAI_UPSTREAM_PROTOCOL_CODEX_NATIVE_RELAY_V1
)
const codexCLIOnlyEnabled = ref(false)
// Per-platform default: OpenAI OAuth Codex TLS fingerprint is opt-in (off),
// independent of the Anthropic toggle (tlsFingerprintEnabled, default on).
const codexTLSFingerprintEnabled = ref(false)
const codexInstallationIDMode = ref<'passthrough' | 'platform' | 'device'>('passthrough')
const codexUAMode = ref<'off' | 'normalize' | 'fixed'>('off')
const codexUAFixedPreset = ref<'linux' | 'windows' | 'macos'>('linux')
const clientOSRoutingMode = ref<ClientOSRoutingMode>('off')
const clientOSRoutingTargets = ref<ClientOSFamily[]>([])
const anthropicPassthroughEnabled = ref(false)
// Platform relay (extra.market_platform_relay): excludes passthrough.
const marketPlatformRelayEnabled = ref(false)
const toggleAnthropicPassthrough = () => {
  anthropicPassthroughEnabled.value = !anthropicPassthroughEnabled.value
  if (anthropicPassthroughEnabled.value) marketPlatformRelayEnabled.value = false
}
const toggleMarketPlatformRelay = () => {
  marketPlatformRelayEnabled.value = !marketPlatformRelayEnabled.value
  if (marketPlatformRelayEnabled.value) anthropicPassthroughEnabled.value = false
}
const bedrockPresets = computed(() => getPresetMappingsByPlatform('bedrock'))

// Bedrock credentials
const bedrockAuthMode = ref<'sigv4' | 'apikey'>('sigv4')
const bedrockAccessKeyId = ref('')
const bedrockSecretAccessKey = ref('')
const bedrockSessionToken = ref('')
const bedrockRegion = ref('us-east-1')
const bedrockForceGlobal = ref(false)
const bedrockApiKeyValue = ref('')
const tempUnschedEnabled = ref(false)
const tempUnschedRules = ref<TempUnschedRuleForm[]>([])
const getModelMappingKey = createStableObjectKeyResolver<ModelMapping>('create-model-mapping')
const getTempUnschedRuleKey = createStableObjectKeyResolver<TempUnschedRuleForm>('create-temp-unsched-rule')

// Quota control state (Anthropic OAuth/SetupToken only)
const windowCostEnabled = ref(false)
const windowCostLimit = ref<number | null>(null)
const windowCostStickyReserve = ref<number | null>(null)
const sessionLimitEnabled = ref(false)
const maxSessions = ref<number | null>(null)
const sessionIdleTimeout = ref<number | null>(null)
const toggleSessionLimit = () => {
  sessionLimitEnabled.value = !sessionLimitEnabled.value
  if (sessionLimitEnabled.value && form.platform === 'openai' && accountCategory.value === 'oauth-based') {
    if (maxSessions.value == null || maxSessions.value <= 0) {
      maxSessions.value = 10
    }
    if (sessionIdleTimeout.value == null || sessionIdleTimeout.value <= 0) {
      sessionIdleTimeout.value = 15
    }
  }
}
const rpmLimitEnabled = ref(false)
const baseRpm = ref<number | null>(null)
const rpmStrategy = ref<'tiered' | 'sticky_exempt'>('tiered')
const rpmStickyBuffer = ref<number | null>(null)
const userMsgQueueMode = ref('')
const umqModeOptions = computed(() => [
  { value: '', label: t('admin.accounts.quotaControl.rpmLimit.umqModeOff') },
  { value: 'throttle', label: t('admin.accounts.quotaControl.rpmLimit.umqModeThrottle') },
  { value: 'serialize', label: t('admin.accounts.quotaControl.rpmLimit.umqModeSerialize') },
])
const tlsFingerprintEnabled = ref(true)
const sessionIdMaskingEnabled = ref(false)
const cacheTTLOverrideEnabled = ref(false)
const cacheTTLOverrideTarget = ref<string>('5m')
const claudeOAuthMode = ref<'carpool' | 'shared' | 'pinned' | 'single_device'>('carpool')
const claudeOAuthCarpoolDeviceLimit = ref<number>(5)
const claudeOAuthCarpoolTrustedOnly = ref(false)
const carpoolUsersOnly = ref(false)
const carpoolUserIDs = ref<number[]>([])
const carpoolAPIKeys = ref<CarpoolAPIKeyRef[]>([])
const claudeOAuthCarpoolUnlimitedDevices = ref(false)
const claudeOAuthCarpoolAutoExpand = ref(false)
const carpoolMaintenanceIntervalHours = ref<number>(24)
const carpoolAdmissionsPerCycle = ref<number>(0)
const carpoolEvictIdleHours = ref<number>(24)
const claudeOAuthSharedBucketCount = ref<number>(5)
const claudeOAuthFiveHourRateLimitThresholdPercent = ref<number>(0)
const claudeOAuthFiveHourNewSessionGuardEnabled = ref(true)
const claudeOAuthFiveHourNewSessionGuardThresholdPercent = ref<number>(80)
const isValidFiveHourNewSessionGuardThreshold = (value: unknown): value is number =>
  typeof value === 'number' && Number.isFinite(value) && value >= 1 && value <= 100
const claudeOAuthDisableTokenRefresh = ref(true)
const claudeOAuthTokenDisableBeforeExpiryMinutes = ref<number>(3)
const claudeOAuthFixedAccountUUID = ref('')
const claudeOAuthFixedDeviceID = ref('')
const claudeOAuthFixedHeadersText = ref('')
const claudeOAuthFixedHeadersEnabled = ref(false)
const claudeOAuthSingleDeviceAdmissionEnabled = ref(false)
const claudeOAuthSingleDeviceAdmissionLimit = ref(5)
const claudeOAuthSingleDeviceAdmissionAutoExpand = ref(false)
const claudeOAuthSingleDeviceAdmissionTarget = ref(16)
const claudeOAuthCurrentLimit = computed({
  get: () => (claudeOAuthMode.value === 'shared' ? claudeOAuthSharedBucketCount.value : claudeOAuthCarpoolDeviceLimit.value),
  set: (value: number) => {
    if (claudeOAuthMode.value === 'shared') {
      claudeOAuthSharedBucketCount.value = value
      return
    }
    claudeOAuthCarpoolDeviceLimit.value = value
  }
})

const openAIWSModeOptions = computed(() => [
  { value: OPENAI_WS_MODE_OFF, label: t('admin.accounts.openai.wsModeOff') },
  // TODO: ctx_pool 选项暂时隐藏，待测试完成后恢复
  // { value: OPENAI_WS_MODE_CTX_POOL, label: t('admin.accounts.openai.wsModeCtxPool') },
  { value: OPENAI_WS_MODE_PASSTHROUGH, label: t('admin.accounts.openai.wsModePassthrough') }
])

const openaiResponsesWebSocketV2Mode = computed({
  get: () => {
    if (form.platform === 'openai' && accountCategory.value === 'apikey') {
      return openaiAPIKeyResponsesWebSocketV2Mode.value
    }
    return openaiOAuthResponsesWebSocketV2Mode.value
  },
  set: (mode: OpenAIWSMode) => {
    if (form.platform === 'openai' && accountCategory.value === 'apikey') {
      openaiAPIKeyResponsesWebSocketV2Mode.value = mode
      return
    }
    openaiOAuthResponsesWebSocketV2Mode.value = mode
  }
})

const openAIWSModeConcurrencyHintKey = computed(() =>
  resolveOpenAIWSModeConcurrencyHintKey(openaiResponsesWebSocketV2Mode.value)
)

// OpenAI 走透传，账号级模型白名单/映射功能已下线，OpenAI 平台始终视为禁用模型限制。
const isOpenAIModelRestrictionDisabled = computed(() => form.platform === 'openai')

// Computed: current preset mappings based on platform
const presetMappings = computed(() => getPresetMappingsByPlatform(form.platform))
const tempUnschedPresets = computed(() => [
  {
    label: t('admin.accounts.tempUnschedulable.presets.overloadLabel'),
    rule: {
      error_code: 529,
      keywords: 'overloaded, too many',
      duration_minutes: 60,
      description: t('admin.accounts.tempUnschedulable.presets.overloadDesc')
    }
  },
  {
    label: t('admin.accounts.tempUnschedulable.presets.rateLimitLabel'),
    rule: {
      error_code: 429,
      keywords: 'rate limit, too many requests',
      duration_minutes: 10,
      description: t('admin.accounts.tempUnschedulable.presets.rateLimitDesc')
    }
  },
  {
    label: t('admin.accounts.tempUnschedulable.presets.unavailableLabel'),
    rule: {
      error_code: 503,
      keywords: 'unavailable, maintenance',
      duration_minutes: 30,
      description: t('admin.accounts.tempUnschedulable.presets.unavailableDesc')
    }
  }
])

const form = reactive({
  name: '',
  notes: '',
  platform: 'anthropic' as AccountWritablePlatform,
  type: 'oauth' as AccountType, // Will be 'oauth', 'setup-token', or 'apikey'
  credentials: {} as Record<string, unknown>,
  proxy_id: null as number | null,
  concurrency: 10,
  load_factor: null as number | null,
  priority: 1,
  rate_multiplier: 1,
  group_ids: [] as number[],
  expires_at: null as number | null
})

const isAntigravity = computed(() => form.platform === 'antigravity')
const isGrok = computed(() => form.platform === 'grok')
const createGroupOptions = computed(() => {
  if (isAntigravity.value) return props.groups.filter(isAntigravityAccountBindableGroup)
  if (isGrok.value) return props.groups.filter(isGrokAccountBindableGroup)
  return props.groups
})

// Helper to check if current type needs OAuth flow
const isOAuthFlow = computed(() => {
  if (form.platform === 'antigravity' || form.platform === 'grok') return true
  // Bedrock 类型不需要 OAuth 流程
  if (form.platform === 'anthropic' && accountCategory.value === 'bedrock') {
    return false
  }
  return accountCategory.value === 'oauth-based'
})

const isManualInputMethod = computed(() => {
  if (form.platform === 'antigravity' || form.platform === 'grok') return true
  return oauthFlowRef.value?.inputMethod === 'manual'
})

const expiresAtInput = computed({
  get: () => formatDateTimeLocal(form.expires_at),
  set: (value: string) => {
    form.expires_at = parseDateTimeLocal(value)
  }
})

const canExchangeCode = computed(() => {
  if (form.platform === 'antigravity') {
    return (
      antigravityPlatformEnabled.value &&
      Boolean(antigravityOAuth.sessionId.value) &&
      !antigravityOAuth.loading.value &&
      resolveAntigravityExchangeParams(
        oauthFlowRef.value?.antigravityCallback,
        antigravityOAuth.oauthState.value
      ) !== null
    )
  }
  if (form.platform === 'grok') {
    return (
      grokPlatformEnabled.value &&
      Boolean(grokOAuth.sessionId.value) &&
      !grokOAuth.loading.value
    )
  }
  const authCode = oauthFlowRef.value?.authCode || ''
  if (form.platform === 'openai') {
    return authCode.trim() && openaiOAuth.sessionId.value && !openaiOAuth.loading.value
  }
  if (form.platform === 'anthropic') {
    return authCode.trim() && oauth.sessionId.value && !oauth.loading.value
  }
  return false
})

// Watchers
watch(
  () => props.show,
  (newVal) => {
    if (newVal) {
      modalGen += 1
      // Modal opened - fill related models
      allowedModels.value = [...getModelsByPlatform(form.platform)]
    } else {
      resetForm()
    }
  }
)

watch(antigravityPlatformEnabled, (enabled) => {
  if (!enabled && form.platform === 'antigravity') {
    antigravityOAuth.resetState()
    oauthFlowRef.value?.reset()
    step2Binding = null
    bindingSeq += 1
    modalGen += 1
    if (props.show) {
      step.value = 1
      form.platform = 'anthropic'
    }
  }
})

watch(grokPlatformEnabled, (enabled) => {
  if (!enabled && form.platform === 'grok') {
    grokOAuth.resetState()
    step2Binding = null
    bindingSeq += 1
    modalGen += 1
    if (props.show) {
      step.value = 1
      form.platform = 'anthropic'
    }
  }
})

onUnmounted(() => {
  modalGen += 1
  step2Binding = null
  bindingSeq += 1
  oauth.resetState()
  openaiOAuth.resetState()
  antigravityOAuth.resetState()
  grokOAuth.resetState()
  oauthFlowRef.value?.reset()
})

// Sync form.type based on accountCategory and addMethod
watch(
  [accountCategory, addMethod, () => form.platform],
  ([category, method, platform]) => {
    if (platform === 'antigravity' || platform === 'grok') {
      form.type = 'oauth'
      return
    }
    // Bedrock 类型
    if (platform === 'anthropic' && category === 'bedrock') {
      form.type = 'bedrock' as AccountType
      return
    }
    if (category === 'oauth-based') {
      form.type = method as AccountType // 'oauth' or 'setup-token'
    } else {
      form.type = 'apikey'
    }
  },
  { immediate: true }
)

// Reset platform-specific settings when platform changes
watch(
  () => form.platform,
  (newPlatform) => {
    // 分组按平台区分：切换平台时清空已选分组
    form.group_ids = []
    if (newPlatform === 'antigravity') {
      accountCategory.value = 'oauth-based'
      addMethod.value = 'oauth'
      form.type = 'oauth'
      form.concurrency = 5
    }
    // Reset base URL based on platform
    apiKeyBaseUrl.value =
      newPlatform === 'openai'
        ? 'https://api.openai.com'
        : 'https://api.anthropic.com'
    // Clear model-related settings
    allowedModels.value = []
    modelMappings.value = []
    // Reset Bedrock fields when switching platforms
    bedrockAccessKeyId.value = ''
    bedrockSecretAccessKey.value = ''
    bedrockSessionToken.value = ''
    bedrockRegion.value = 'us-east-1'
    bedrockForceGlobal.value = false
    bedrockAuthMode.value = 'sigv4'
    bedrockApiKeyValue.value = ''
    // Reset Anthropic-specific settings when switching to other platforms
    if (newPlatform !== 'anthropic') {
      interceptWarmupRequests.value = false
    }
    if (newPlatform !== 'openai') {
      openaiOAuthResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_PASSTHROUGH
      openaiAPIKeyResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_PASSTHROUGH
      openaiUpstreamProtocol.value = OPENAI_UPSTREAM_PROTOCOL_PLATFORM_COMPAT
      codexCLIOnlyEnabled.value = false
      codexTLSFingerprintEnabled.value = false
      codexInstallationIDMode.value = 'passthrough'
      codexUAMode.value = 'off'
      codexUAFixedPreset.value = 'linux'
    }
    if (newPlatform !== 'anthropic') {
      anthropicPassthroughEnabled.value = false
      marketPlatformRelayEnabled.value = false
    }
    if (newPlatform !== 'anthropic' && newPlatform !== 'openai') {
      clientOSRoutingMode.value = 'off'
      clientOSRoutingTargets.value = []
    }
    sessionLimitEnabled.value = false
    maxSessions.value = null
    sessionIdleTimeout.value = null
    // Reset OAuth states
    oauth.resetState()
    openaiOAuth.resetState()
    antigravityOAuth.resetState()
    oauthFlowRef.value?.reset()
  }
)

watch(
  [accountCategory, () => form.platform],
  ([category, platform]) => {
    if (platform === 'openai' && category !== 'oauth-based') {
      codexCLIOnlyEnabled.value = false
      codexTLSFingerprintEnabled.value = false
      codexInstallationIDMode.value = 'passthrough'
      codexUAMode.value = 'off'
      codexUAFixedPreset.value = 'linux'
      sessionLimitEnabled.value = false
      maxSessions.value = null
      sessionIdleTimeout.value = null
    }
    if (platform !== 'anthropic' || category !== 'apikey') {
      anthropicPassthroughEnabled.value = false
      marketPlatformRelayEnabled.value = false
    }
    if ((platform !== 'anthropic' && platform !== 'openai') || category !== 'oauth-based') {
      clientOSRoutingMode.value = 'off'
      clientOSRoutingTargets.value = []
    }
  }
)

// Auto-fill related models when switching to whitelist mode or changing platform
watch(
  [modelRestrictionMode, () => form.platform],
  ([newMode]) => {
    if (newMode === 'whitelist') {
      allowedModels.value = [...getModelsByPlatform(form.platform)]
    }
  }
)

// Model mapping helpers
const addModelMapping = () => {
  modelMappings.value.push({ from: '', to: '' })
}

const removeModelMapping = (index: number) => {
  modelMappings.value.splice(index, 1)
}

const addPresetMapping = (from: string, to: string) => {
  if (modelMappings.value.some((m) => m.from === from)) {
    appStore.showInfo(t('admin.accounts.mappingExists', { model: from }))
    return
  }
  modelMappings.value.push({ from, to })
}

// Error code toggle helper
const toggleErrorCode = (code: number) => {
  const index = selectedErrorCodes.value.indexOf(code)
  if (index === -1) {
    // Adding code - check for 429/529 warning
    if (code === 429) {
      if (!confirm(t('admin.accounts.customErrorCodes429Warning'))) {
        return
      }
    } else if (code === 529) {
      if (!confirm(t('admin.accounts.customErrorCodes529Warning'))) {
        return
      }
    }
    selectedErrorCodes.value.push(code)
  } else {
    selectedErrorCodes.value.splice(index, 1)
  }
}

// Add custom error code from input
const addCustomErrorCode = () => {
  const code = customErrorCodeInput.value
  if (code === null || code < 100 || code > 599) {
    appStore.showError(t('admin.accounts.invalidErrorCode'))
    return
  }
  if (selectedErrorCodes.value.includes(code)) {
    appStore.showInfo(t('admin.accounts.errorCodeExists'))
    return
  }
  // Check for 429/529 warning
  if (code === 429) {
    if (!confirm(t('admin.accounts.customErrorCodes429Warning'))) {
      return
    }
  } else if (code === 529) {
    if (!confirm(t('admin.accounts.customErrorCodes529Warning'))) {
      return
    }
  }
  selectedErrorCodes.value.push(code)
  customErrorCodeInput.value = null
}

// Remove error code
const removeErrorCode = (code: number) => {
  const index = selectedErrorCodes.value.indexOf(code)
  if (index !== -1) {
    selectedErrorCodes.value.splice(index, 1)
  }
}

const addTempUnschedRule = (preset?: TempUnschedRuleForm) => {
  if (preset) {
    tempUnschedRules.value.push({ ...preset })
    return
  }
  tempUnschedRules.value.push({
    error_code: null,
    keywords: '',
    duration_minutes: 30,
    description: ''
  })
}

const removeTempUnschedRule = (index: number) => {
  tempUnschedRules.value.splice(index, 1)
}

const moveTempUnschedRule = (index: number, direction: number) => {
  const target = index + direction
  if (target < 0 || target >= tempUnschedRules.value.length) return
  const rules = tempUnschedRules.value
  const current = rules[index]
  rules[index] = rules[target]
  rules[target] = current
}

const buildTempUnschedRules = (rules: TempUnschedRuleForm[]) => {
  const out: Array<{
    error_code: number
    keywords: string[]
    duration_minutes: number
    description: string
  }> = []

  for (const rule of rules) {
    const errorCode = Number(rule.error_code)
    const duration = Number(rule.duration_minutes)
    const keywords = splitTempUnschedKeywords(rule.keywords)
    if (!Number.isFinite(errorCode) || errorCode < 100 || errorCode > 599) {
      continue
    }
    if (!Number.isFinite(duration) || duration <= 0) {
      continue
    }
    if (keywords.length === 0) {
      continue
    }
    out.push({
      error_code: Math.trunc(errorCode),
      keywords,
      duration_minutes: Math.trunc(duration),
      description: rule.description.trim()
    })
  }

  return out
}

const applyTempUnschedConfig = (credentials: Record<string, unknown>) => {
  if (!tempUnschedEnabled.value) {
    delete credentials.temp_unschedulable_enabled
    delete credentials.temp_unschedulable_rules
    return true
  }

  const rules = buildTempUnschedRules(tempUnschedRules.value)
  if (rules.length === 0) {
    appStore.showError(t('admin.accounts.tempUnschedulable.rulesInvalid'))
    return false
  }

  credentials.temp_unschedulable_enabled = true
  credentials.temp_unschedulable_rules = rules
  return true
}

const splitTempUnschedKeywords = (value: string) => {
  return value
    .split(/[,;]/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
}

const submitCreateAccount = async (payload: CreateAccountRequest, binding: StandardCreateBinding) => {
  const owner = binding.owner
  submitting.value = true
  try {
    const normalizedPayload = payload.platform === 'openai'
      ? payload
      : { ...payload, extra: buildAccountBlockedModelsExtra(payload.extra as Record<string, unknown> | undefined) }
    await createAccountRecorded({ ...normalizedPayload, carpool_user_ids: carpoolUserIDs.value, carpool_api_key_ids: carpoolAPIKeys.value.map(k => k.id) }, owner)
    appStore.showSuccess(t('admin.accounts.accountCreated'))
    notifyCreated(owner)
    handleClose()
  } catch (error: any) {
    appStore.showError(error.response?.data?.message || error.response?.data?.detail || t('admin.accounts.failedToCreate'))
  } finally {
    submitting.value = false
  }
}

// Methods
const resetForm = () => {
  modalGen += 1
  step.value = 1
  // Saves already under way keep their own snapshot; pending step-1 checks are dropped.
  step2Binding = null
  bindingSeq += 1
  form.name = ''
  form.notes = ''
  form.platform = 'anthropic'
  form.type = 'oauth'
  form.credentials = {}
  form.proxy_id = null
  form.concurrency = 10
  form.load_factor = null
  form.priority = 1
  form.rate_multiplier = 1
  form.group_ids = []
  form.expires_at = null
  accountCategory.value = 'oauth-based'
  addMethod.value = 'oauth'
  apiKeyBaseUrl.value = 'https://api.anthropic.com'
  apiKeyValue.value = ''
  editQuotaLimit.value = null
  editQuotaDailyLimit.value = null
  editQuotaWeeklyLimit.value = null
  editDailyResetMode.value = null
  editDailyResetHour.value = null
  editWeeklyResetMode.value = null
  editWeeklyResetDay.value = null
  editWeeklyResetHour.value = null
  editResetTimezone.value = null
  modelMappings.value = []
  modelRestrictionMode.value = 'whitelist'
  allowedModels.value = [...claudeModels] // Default fill related models

  poolModeEnabled.value = false
  poolModeRetryCount.value = DEFAULT_POOL_MODE_RETRY_COUNT
  customErrorCodesEnabled.value = false
  selectedErrorCodes.value = []
  customErrorCodeInput.value = null
  interceptWarmupRequests.value = false
  autoPauseOnExpired.value = true
  openaiOAuthResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_PASSTHROUGH
  openaiAPIKeyResponsesWebSocketV2Mode.value = OPENAI_WS_MODE_PASSTHROUGH
  openaiUpstreamProtocol.value = OPENAI_UPSTREAM_PROTOCOL_PLATFORM_COMPAT
  codexCLIOnlyEnabled.value = false
  codexTLSFingerprintEnabled.value = false
  codexInstallationIDMode.value = 'passthrough'
  codexUAMode.value = 'off'
  codexUAFixedPreset.value = 'linux'
  clientOSRoutingMode.value = 'off'
  clientOSRoutingTargets.value = []
  anthropicPassthroughEnabled.value = false
  marketPlatformRelayEnabled.value = false
  // Reset quota control state
  windowCostEnabled.value = false
  windowCostLimit.value = null
  windowCostStickyReserve.value = null
  sessionLimitEnabled.value = false
  maxSessions.value = null
  sessionIdleTimeout.value = null
  rpmLimitEnabled.value = false
  baseRpm.value = null
  rpmStrategy.value = 'tiered'
  rpmStickyBuffer.value = null
  userMsgQueueMode.value = ''
  tlsFingerprintEnabled.value = true
  sessionIdMaskingEnabled.value = false
  cacheTTLOverrideEnabled.value = false
  cacheTTLOverrideTarget.value = '5m'
  claudeOAuthMode.value = 'carpool'
  claudeOAuthCarpoolDeviceLimit.value = 5
  claudeOAuthCarpoolTrustedOnly.value = false
  carpoolUsersOnly.value = false
  carpoolUserIDs.value = []
  carpoolAPIKeys.value = []
  claudeOAuthCarpoolUnlimitedDevices.value = false
  claudeOAuthCarpoolAutoExpand.value = false
  carpoolMaintenanceIntervalHours.value = 24
  carpoolAdmissionsPerCycle.value = 0
  carpoolEvictIdleHours.value = 24
  claudeOAuthSharedBucketCount.value = 5
  claudeOAuthFiveHourRateLimitThresholdPercent.value = 0
  claudeOAuthFiveHourNewSessionGuardEnabled.value = true
  claudeOAuthFiveHourNewSessionGuardThresholdPercent.value = 80
  claudeOAuthDisableTokenRefresh.value = true
  claudeOAuthTokenDisableBeforeExpiryMinutes.value = 3
  claudeOAuthFixedAccountUUID.value = ''
  claudeOAuthFixedDeviceID.value = ''
  claudeOAuthFixedHeadersText.value = ''
  claudeOAuthFixedHeadersEnabled.value = false
  claudeOAuthSingleDeviceAdmissionEnabled.value = false
  claudeOAuthSingleDeviceAdmissionLimit.value = 5
  claudeOAuthSingleDeviceAdmissionAutoExpand.value = false
  claudeOAuthSingleDeviceAdmissionTarget.value = 16
  blockedModelPatternsText.value = ''
  tempUnschedEnabled.value = false
  tempUnschedRules.value = []
  oauth.resetState()
  openaiOAuth.resetState()
  antigravityOAuth.resetState()
  grokOAuth.resetState()
  oauthFlowRef.value?.reset()
}

const handleClose = () => {
  emit('close')
}

const buildOpenAIExtra = (base?: Record<string, unknown>): Record<string, unknown> | undefined => {
  if (form.platform !== 'openai') {
    return base
  }

  const extra: Record<string, unknown> = { ...(base || {}) }
  if (accountCategory.value === 'oauth-based') {
    extra.openai_oauth_responses_websockets_v2_mode = openaiOAuthResponsesWebSocketV2Mode.value
    extra.openai_oauth_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(openaiOAuthResponsesWebSocketV2Mode.value)
  } else if (accountCategory.value === 'apikey') {
    extra.openai_upstream_protocol = openaiUpstreamProtocol.value
    const wsMode = isOpenAINativeRelay.value ? OPENAI_WS_MODE_PASSTHROUGH : openaiAPIKeyResponsesWebSocketV2Mode.value
    extra.openai_apikey_responses_websockets_v2_mode = wsMode
    extra.openai_apikey_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(wsMode)
  }
  // 清理兼容旧键，统一改用分类型开关。
  delete extra.responses_websockets_v2_enabled
  delete extra.openai_ws_enabled
  // OpenAI 自动透传开关已下线
  delete extra.openai_passthrough
  delete extra.openai_oauth_passthrough

  if (accountCategory.value === 'oauth-based' && codexCLIOnlyEnabled.value) {
    extra.codex_cli_only = true
  } else {
    delete extra.codex_cli_only
  }

  if (accountCategory.value === 'oauth-based' && codexTLSFingerprintEnabled.value) {
    extra.enable_tls_fingerprint = true
  } else {
    delete extra.enable_tls_fingerprint
  }

  if (accountCategory.value === 'oauth-based' && codexInstallationIDMode.value !== 'passthrough') {
    extra.openai_codex_installation_id_mode = codexInstallationIDMode.value
  } else {
    delete extra.openai_codex_installation_id_mode
  }

  delete extra.openai_codex_ua_normalize_enabled
  if (accountCategory.value === 'oauth-based' && codexUAMode.value === 'normalize') {
    extra.openai_codex_ua_mode = 'normalize'
    delete extra.openai_codex_ua_fixed_preset
  } else if (accountCategory.value === 'oauth-based' && codexUAMode.value === 'fixed') {
    extra.openai_codex_ua_mode = 'fixed'
    extra.openai_codex_ua_fixed_preset = codexUAFixedPreset.value
  } else {
    delete extra.openai_codex_ua_mode
    delete extra.openai_codex_ua_fixed_preset
  }

  if (accountCategory.value === 'oauth-based' && clientOSRoutingMode.value !== 'off' && clientOSRoutingTargets.value.length > 0) {
    extra.client_os_routing_mode = clientOSRoutingMode.value
    extra.client_os_routing_targets = [...clientOSRoutingTargets.value]
  } else {
    delete extra.client_os_routing_mode
    delete extra.client_os_routing_targets
  }

  if (accountCategory.value === 'oauth-based' && sessionLimitEnabled.value && maxSessions.value != null && maxSessions.value > 0) {
    extra.max_sessions = maxSessions.value
    extra.session_idle_timeout_minutes = sessionIdleTimeout.value ?? 15
  } else {
    delete extra.max_sessions
    delete extra.session_idle_timeout_minutes
  }

  return Object.keys(extra).length > 0 ? extra : undefined
}

const buildAnthropicExtra = (base?: Record<string, unknown>): Record<string, unknown> | undefined => {
  if (form.platform !== 'anthropic' || accountCategory.value !== 'apikey') {
    return base
  }

  const extra: Record<string, unknown> = { ...(base || {}) }
  if (anthropicPassthroughEnabled.value) {
    extra.anthropic_passthrough = true
  } else {
    delete extra.anthropic_passthrough
  }
  if (marketPlatformRelayEnabled.value) {
    extra.market_platform_relay = true
  } else {
    delete extra.market_platform_relay
  }

  return Object.keys(extra).length > 0 ? extra : undefined
}

const buildAccountBlockedModelsExtra = (base?: Record<string, unknown>): Record<string, unknown> | undefined => {
  const extra: Record<string, unknown> = { ...(base || {}) }
  const patterns = parseAccountBlockedModelPatterns(blockedModelPatternsText.value)
  if (patterns.length > 0) {
    extra.blocked_model_patterns = patterns
  } else {
    delete extra.blocked_model_patterns
  }
  return Object.keys(extra).length > 0 ? extra : undefined
}

// stillValid: step-1 saves only — the snapshot must still match the form when the save starts.
const doCreateAccount = async (payload: CreateAccountRequest, binding: StandardCreateBinding, stillValid?: () => boolean) => {
  if (stillValid && !stillValid()) return
  await submitCreateAccount(payload, binding)
}

const normalizePoolModeRetryCount = (value: number) => {
  if (!Number.isFinite(value)) {
    return DEFAULT_POOL_MODE_RETRY_COUNT
  }
  const normalized = Math.trunc(value)
  if (normalized < 0) {
    return 0
  }
  if (normalized > MAX_POOL_MODE_RETRY_COUNT) {
    return MAX_POOL_MODE_RETRY_COUNT
  }
  return normalized
}

const handleSubmit = async () => {
  // Antigravity is strictly OAuth-only and skips hosted-owner prompt / <platform>-default.
  if (form.platform === 'antigravity') {
    if (!antigravityPlatformEnabled.value) return
    if (form.group_ids.length > 0 && effectiveGroupsLoadState.value !== 'loaded') {
      appStore.showError(t('admin.accounts.antigravity.groupsLoadRequired'))
      return
    }
    const allowedIds = new Set(createGroupOptions.value.map(g => g.id))
    const sanitizedGroupIds = form.group_ids.filter(id => allowedIds.has(id))
    form.group_ids = sanitizedGroupIds
    const seq = ++bindingSeq
    step2Binding = {
      kind: 'antigravity',
      seq,
      platform: 'antigravity',
      type: 'oauth',
      name: form.name.trim(),
      notes: form.notes,
      proxyId: form.proxy_id,
      concurrency: Number.isFinite(form.concurrency) && form.concurrency > 0 ? Math.trunc(form.concurrency) : 5,
      priority: Number.isFinite(form.priority) ? Math.trunc(form.priority) : 1,
      groupIds: [...sanitizedGroupIds]
    }
    step.value = 2
    return
  }

  // Grok is strictly Device Code OAuth and skips hosted-owner prompt / <platform>-default.
  if (form.platform === 'grok') {
    if (!grokPlatformEnabled.value) return
    if (form.group_ids.length > 0 && effectiveGroupsLoadState.value !== 'loaded') {
      appStore.showError(t('admin.accounts.grok.groupsLoadRequired'))
      return
    }
    const allowedIds = new Set(createGroupOptions.value.map(g => g.id))
    const sanitizedGroupIds = form.group_ids.filter(id => allowedIds.has(id))
    form.group_ids = sanitizedGroupIds
    const seq = ++bindingSeq
    step2Binding = {
      kind: 'grok',
      seq,
      platform: 'grok',
      type: 'oauth',
      name: form.name.trim(),
      notes: form.notes,
      proxyId: form.proxy_id,
      concurrency: Number.isFinite(form.concurrency) && form.concurrency > 0 ? Math.trunc(form.concurrency) : 5,
      priority: Number.isFinite(form.priority) ? Math.trunc(form.priority) : 1,
      rateMultiplier: Number.isFinite(form.rate_multiplier) && form.rate_multiplier >= 0 ? form.rate_multiplier : 1,
      groupIds: [...sanitizedGroupIds],
      carpoolUsersOnly: Boolean(carpoolUsersOnly.value),
      carpoolUserIds: [...carpoolUserIDs.value],
      carpoolApiKeyIds: carpoolAPIKeys.value.map(k => k.id)
    }
    step.value = 2
    return
  }

  // For OAuth-based type, handle OAuth flow (goes to step 2)
  if (isOAuthFlow.value) {
    if (!form.name.trim()) {
      appStore.showError(t('admin.accounts.pleaseEnterAccountName'))
      return
    }
    if (
      form.platform === 'anthropic' &&
      claudeOAuthFiveHourNewSessionGuardEnabled.value &&
      !isValidFiveHourNewSessionGuardThreshold(claudeOAuthFiveHourNewSessionGuardThresholdPercent.value)
    ) {
      appStore.showError(t('admin.accounts.quotaControl.fiveHourNewSessionGuard.invalidThreshold'))
      return
    }
    if (
      (form.platform === 'anthropic' || form.platform === 'openai') &&
      clientOSRoutingMode.value !== 'off' &&
      clientOSRoutingTargets.value.length === 0
    ) {
      appStore.showError(t('admin.accounts.clientOSRouting.targetsRequired'))
      return
    }
    const binding = await confirmCreateBinding()
    if (!binding) return
    if (!bindingUsable(binding)) return
    step2Binding = binding
    step.value = 2
    return
  }

  // For Bedrock type, create directly
  if (form.platform === 'anthropic' && accountCategory.value === 'bedrock') {
    if (!form.name.trim()) {
      appStore.showError(t('admin.accounts.pleaseEnterAccountName'))
      return
    }

    const credentials: Record<string, unknown> = {
      auth_mode: bedrockAuthMode.value,
      aws_region: bedrockRegion.value.trim() || 'us-east-1',
    }

    if (bedrockAuthMode.value === 'sigv4') {
      if (!bedrockAccessKeyId.value.trim()) {
        appStore.showError(t('admin.accounts.bedrockAccessKeyIdRequired'))
        return
      }
      if (!bedrockSecretAccessKey.value.trim()) {
        appStore.showError(t('admin.accounts.bedrockSecretAccessKeyRequired'))
        return
      }
      credentials.aws_access_key_id = bedrockAccessKeyId.value.trim()
      credentials.aws_secret_access_key = bedrockSecretAccessKey.value.trim()
      if (bedrockSessionToken.value.trim()) {
        credentials.aws_session_token = bedrockSessionToken.value.trim()
      }
    } else {
      if (!bedrockApiKeyValue.value.trim()) {
        appStore.showError(t('admin.accounts.bedrockApiKeyRequired'))
        return
      }
      credentials.api_key = bedrockApiKeyValue.value.trim()
    }

    if (bedrockForceGlobal.value) {
      credentials.aws_force_global = 'true'
    }

    // Model mapping
    const modelMapping = buildModelMappingObject(
      modelRestrictionMode.value, allowedModels.value, modelMappings.value
    )
    if (modelMapping) {
      credentials.model_mapping = modelMapping
    }

    // Pool mode
    if (poolModeEnabled.value) {
      credentials.pool_mode = true
      credentials.pool_mode_retry_count = normalizePoolModeRetryCount(poolModeRetryCount.value)
    }

    applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')

    const binding = await confirmCreateBinding()
    if (!binding) return
    await createAccountAndFinish('anthropic', 'bedrock' as AccountType, credentials, undefined, binding, () => bindingUsable(binding))
    return
  }

  // For apikey type, create directly
  if (!apiKeyValue.value.trim()) {
    appStore.showError(t('admin.accounts.pleaseEnterApiKey'))
    return
  }

  // Determine default base URL based on platform
  const defaultBaseUrl =
    form.platform === 'openai'
      ? 'https://api.openai.com'
      : 'https://api.anthropic.com'

  const configuredBaseUrl = apiKeyBaseUrl.value.trim()
  if (
    isOpenAINativeRelay.value &&
    (!configuredBaseUrl || /^https?:\/\/api\.openai\.com(?:\/|$)/i.test(configuredBaseUrl))
  ) {
    appStore.showError(t('admin.accounts.openai.nativeRelayBaseUrlRequired'))
    return
  }

  // Build credentials with optional model mapping
  const credentials: Record<string, unknown> = {
    base_url: configuredBaseUrl || defaultBaseUrl,
    api_key: apiKeyValue.value.trim()
  }

  // Add model mapping if configured（OpenAI 开启自动透传时不应用）
  if (!isOpenAIModelRestrictionDisabled.value) {
    const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
    if (modelMapping) {
      credentials.model_mapping = modelMapping
    }
  }

  // Add pool mode if enabled
  if (!isOpenAINativeRelay.value && poolModeEnabled.value) {
    credentials.pool_mode = true
    credentials.pool_mode_retry_count = normalizePoolModeRetryCount(poolModeRetryCount.value)
  }

  // Add custom error codes if enabled
  if (!isOpenAINativeRelay.value && customErrorCodesEnabled.value) {
    credentials.custom_error_codes_enabled = true
    credentials.custom_error_codes = [...selectedErrorCodes.value]
  }

  applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')
  if (!applyTempUnschedConfig(credentials)) {
    return
  }

  form.credentials = credentials
  const extra = buildAnthropicExtra(buildOpenAIExtra())

  const binding = await confirmCreateBinding()
  if (!binding) return
  await doCreateAccount({
    ...form,
    platform: binding.platform,
    group_ids: binding.groupIds,
    extra,
    auto_pause_on_expired: autoPauseOnExpired.value
  }, binding, () => bindingUsable(binding))
}

const goBackToBasicInfo = () => {
  if ((isAntigravity.value || isGrok.value) && currentOAuthLoading.value) return
  modalGen += 1
  step.value = 1
  // The groups may change: judged again on the next submit (running batches keep theirs).
  step2Binding = null
  bindingSeq += 1
  oauth.resetState()
  openaiOAuth.resetState()
  antigravityOAuth.resetState()
  grokOAuth.resetState()
  oauthFlowRef.value?.reset()
}

const handleGenerateUrl = async () => {
  if (form.platform === 'openai') {
    await openaiOAuth.generateAuthUrl(form.proxy_id)
  } else if (form.platform === 'anthropic') {
    await oauth.generateAuthUrl(addMethod.value, form.proxy_id)
  } else if (form.platform === 'antigravity' && antigravityPlatformEnabled.value) {
    await antigravityOAuth.generateAuthUrl(form.proxy_id)
  } else if (form.platform === 'grok' && grokPlatformEnabled.value) {
    const proxyId = step2Binding?.kind === 'grok' ? step2Binding.proxyId : form.proxy_id
    await grokOAuth.startDeviceCode(proxyId)
  }
}

const handleValidateRefreshToken = (rt: string) => {
  if (form.platform === 'openai') {
    handleOpenAIValidateRT(rt)
  }
}

const formatDateTimeLocal = formatDateTimeLocalInput
const parseDateTimeLocal = parseDateTimeLocalInput

// Create account and handle success/failure
const createAccountAndFinish = async (
  platform: AccountPlatform,
  type: AccountType,
  credentials: Record<string, unknown>,
  extra: Record<string, unknown> | undefined,
  binding: StandardCreateBinding,
  stillValid?: () => boolean
) => {
  if (!applyTempUnschedConfig(credentials)) {
    return
  }
  // Inject quota limits for apikey/bedrock accounts
  let finalExtra = extra
  if (type === 'apikey' || type === 'bedrock') {
    const quotaExtra: Record<string, unknown> = { ...(extra || {}) }
    if (editQuotaLimit.value != null && editQuotaLimit.value > 0) {
      quotaExtra.quota_limit = editQuotaLimit.value
    }
    if (editQuotaDailyLimit.value != null && editQuotaDailyLimit.value > 0) {
      quotaExtra.quota_daily_limit = editQuotaDailyLimit.value
    }
    if (editQuotaWeeklyLimit.value != null && editQuotaWeeklyLimit.value > 0) {
      quotaExtra.quota_weekly_limit = editQuotaWeeklyLimit.value
    }
    // Quota reset mode config
    if (editDailyResetMode.value === 'fixed') {
      quotaExtra.quota_daily_reset_mode = 'fixed'
      quotaExtra.quota_daily_reset_hour = editDailyResetHour.value ?? 0
    }
    if (editWeeklyResetMode.value === 'fixed') {
      quotaExtra.quota_weekly_reset_mode = 'fixed'
      quotaExtra.quota_weekly_reset_day = editWeeklyResetDay.value ?? 1
      quotaExtra.quota_weekly_reset_hour = editWeeklyResetHour.value ?? 0
    }
    if (editDailyResetMode.value === 'fixed' || editWeeklyResetMode.value === 'fixed') {
      quotaExtra.quota_reset_timezone = editResetTimezone.value || 'UTC'
    }
    if (Object.keys(quotaExtra).length > 0) {
      finalExtra = quotaExtra
    }
  }
  await doCreateAccount({
    name: form.name,
    notes: form.notes,
    platform,
    type,
    credentials,
    extra: finalExtra,
    proxy_id: form.proxy_id,
    concurrency: form.concurrency,
    load_factor: form.load_factor ?? undefined,
    priority: form.priority,
    rate_multiplier: form.rate_multiplier,
    group_ids: binding.groupIds,
    expires_at: form.expires_at,
    auto_pause_on_expired: autoPauseOnExpired.value
  }, binding, stillValid)
}

// OpenAI OAuth 授权码兑换
const handleOpenAIExchange = async (authCode: string) => {
  // The binding confirmed in step 1, taken when the admin starts this action.
  const binding = requireStandardBinding()
  if (!binding) return
  const owner = binding.owner
  const oauthClient = openaiOAuth
  if (!authCode.trim() || !oauthClient.sessionId.value) return

  oauthClient.loading.value = true
  oauthClient.error.value = ''

  try {
    const stateToUse = (oauthFlowRef.value?.oauthState || oauthClient.oauthState.value || '').trim()
    if (!stateToUse) {
      oauthClient.error.value = t('admin.accounts.oauth.authFailed')
      appStore.showError(oauthClient.error.value)
      return
    }

    const tokenInfo = await oauthClient.exchangeAuthCode(
      authCode.trim(),
      oauthClient.sessionId.value,
      stateToUse,
      form.proxy_id
    )
    if (!tokenInfo) return

    const credentials = oauthClient.buildCredentials(tokenInfo)
    const oauthExtra = oauthClient.buildExtraInfo(tokenInfo) as Record<string, unknown> | undefined
    const extra = buildOpenAIExtra(oauthExtra)
    // Add model mapping for OpenAI OAuth accounts（透传模式下不应用）
    if (!isOpenAIModelRestrictionDisabled.value) {
      const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
      if (modelMapping) {
        credentials.model_mapping = modelMapping
      }
    }

    // 应用临时不可调度配置
    if (!applyTempUnschedConfig(credentials)) {
      return
    }

    await createAccountRecorded({
          carpool_user_ids: carpoolUserIDs.value, carpool_api_key_ids: carpoolAPIKeys.value.map(k => k.id),
      name: form.name,
      notes: form.notes,
      platform: 'openai',
      type: 'oauth',
      credentials,
      extra,
      proxy_id: form.proxy_id,
      concurrency: form.concurrency,
      load_factor: form.load_factor ?? undefined,
      priority: form.priority,
      rate_multiplier: form.rate_multiplier,
      group_ids: binding.groupIds,
      expires_at: form.expires_at,
      auto_pause_on_expired: autoPauseOnExpired.value
    }, owner)
    appStore.showSuccess(t('admin.accounts.accountCreated'))

    notifyCreated(owner)
    handleClose()
  } catch (error: any) {
    oauthClient.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
    appStore.showError(oauthClient.error.value)
  } finally {
    oauthClient.loading.value = false
  }
}

// OpenAI 手动 RT 批量验证和创建
const handleOpenAIValidateRT = async (refreshTokenInput: string) => {
  // The binding confirmed in step 1, taken when the admin starts this action.
  const binding = requireStandardBinding()
  if (!binding) return
  const owner = binding.owner
  const oauthClient = openaiOAuth
  if (!refreshTokenInput.trim()) return

  // Parse multiple refresh tokens (one per line)
  const refreshTokens = refreshTokenInput
    .split('\n')
    .map((rt) => rt.trim())
    .filter((rt) => rt)

  if (refreshTokens.length === 0) {
    oauthClient.error.value = t('admin.accounts.oauth.openai.pleaseEnterRefreshToken')
    return
  }

  oauthClient.loading.value = true
  oauthClient.error.value = ''

  let successCount = 0
  let failedCount = 0
  const errors: string[] = []

  try {
    for (let i = 0; i < refreshTokens.length; i++) {
      try {
        const tokenInfo = await oauthClient.validateRefreshToken(
          refreshTokens[i],
          form.proxy_id
        )
        if (!tokenInfo) {
          failedCount++
          errors.push(`#${i + 1}: ${oauthClient.error.value || 'Validation failed'}`)
          oauthClient.error.value = ''
          continue
        }

        const credentials = oauthClient.buildCredentials(tokenInfo)
        const oauthExtra = oauthClient.buildExtraInfo(tokenInfo) as Record<string, unknown> | undefined
        const extra = buildOpenAIExtra(oauthExtra)

        // Add model mapping for OpenAI OAuth accounts（透传模式下不应用）
        if (!isOpenAIModelRestrictionDisabled.value) {
          const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
          if (modelMapping) {
            credentials.model_mapping = modelMapping
          }
        }

        // Generate account name with index for batch
        const accountName = refreshTokens.length > 1 ? `${form.name} #${i + 1}` : form.name

        await createAccountRecorded({
          carpool_user_ids: carpoolUserIDs.value, carpool_api_key_ids: carpoolAPIKeys.value.map(k => k.id),
          name: accountName,
          notes: form.notes,
          platform: 'openai',
          type: 'oauth',
          credentials,
          extra,
          proxy_id: form.proxy_id,
          concurrency: form.concurrency,
          load_factor: form.load_factor ?? undefined,
          priority: form.priority,
          rate_multiplier: form.rate_multiplier,
          group_ids: binding.groupIds,
          expires_at: form.expires_at,
          auto_pause_on_expired: autoPauseOnExpired.value
        }, owner)

        successCount++
      } catch (error: any) {
        failedCount++
        const errMsg = error.response?.data?.detail || error.message || 'Unknown error'
        errors.push(`#${i + 1}: ${errMsg}`)
      }
    }

    // Show results
    if (successCount > 0 && failedCount === 0) {
      appStore.showSuccess(
        refreshTokens.length > 1
          ? t('admin.accounts.oauth.batchSuccess', { count: successCount })
          : t('admin.accounts.accountCreated')
      )
      notifyCreated(owner)
      handleClose()
    } else if (successCount > 0 && failedCount > 0) {
      appStore.showWarning(
        t('admin.accounts.oauth.batchPartialSuccess', { success: successCount, failed: failedCount })
      )
      oauthClient.error.value = errors.join('\n')
      notifyCreated(owner)
    } else {
      oauthClient.error.value = errors.join('\n')
      appStore.showError(t('admin.accounts.oauth.batchFailed'))
    }
  } finally {
    oauthClient.loading.value = false
  }
}

interface ClaudeCredentialsJsonPayload {
  claudeAiOauth?: {
    accessToken?: string
    refreshToken?: string
    expiresAt?: number
    scopes?: string[]
    subscriptionType?: string
    rateLimitTier?: string
  }
}

const parseClaudeCredentialsJson = (raw: string) => {
  let parsed: ClaudeCredentialsJsonPayload
  try {
    parsed = JSON.parse(raw) as ClaudeCredentialsJsonPayload
  } catch {
    throw new Error('Invalid .credentials.json: JSON parse failed')
  }

  const oauthPayload = parsed?.claudeAiOauth
  if (!oauthPayload || typeof oauthPayload !== 'object') {
    throw new Error('Invalid .credentials.json: missing claudeAiOauth')
  }

  const accessToken = typeof oauthPayload.accessToken === 'string' ? oauthPayload.accessToken.trim() : ''
  const refreshToken = typeof oauthPayload.refreshToken === 'string' ? oauthPayload.refreshToken.trim() : ''
  const expiresAtRaw = Number(oauthPayload.expiresAt)
  const expiresAt = expiresAtRaw > 1_000_000_000_000 ? Math.floor(expiresAtRaw / 1000) : Math.floor(expiresAtRaw)

  if (!accessToken) {
    throw new Error('Invalid .credentials.json: missing claudeAiOauth.accessToken')
  }
  if (!refreshToken) {
    throw new Error('Invalid .credentials.json: missing claudeAiOauth.refreshToken')
  }
  if (!Number.isFinite(expiresAt) || expiresAt <= 0) {
    throw new Error('Invalid .credentials.json: invalid claudeAiOauth.expiresAt')
  }

  const credentials: Record<string, unknown> = {
    access_token: accessToken,
    refresh_token: refreshToken,
    token_type: 'Bearer',
    expires_at: expiresAt
  }
  const expiresIn = expiresAt - Math.floor(Date.now() / 1000)
  if (expiresIn > 0) {
    credentials.expires_in = expiresIn
  }

  const scopes = Array.isArray(oauthPayload.scopes)
    ? oauthPayload.scopes.filter((item): item is string => typeof item === 'string').map((item) => item.trim()).filter(Boolean)
    : []
  if (scopes.length > 0) {
    credentials.scope = scopes.join(' ')
  }

  const baseExtra: Record<string, unknown> = {}
  if (typeof oauthPayload.subscriptionType === 'string' && oauthPayload.subscriptionType.trim()) {
    baseExtra.subscription_type = oauthPayload.subscriptionType.trim()
  }
  if (typeof oauthPayload.rateLimitTier === 'string' && oauthPayload.rateLimitTier.trim()) {
    baseExtra.rate_limit_tier = oauthPayload.rateLimitTier.trim()
  }

  return { credentials, baseExtra }
}

const buildAnthropicOAuthExtra = (baseExtra: Record<string, unknown>) => {
  const extra: Record<string, unknown> = { ...baseExtra }

  if (windowCostEnabled.value && windowCostLimit.value != null && windowCostLimit.value > 0) {
    extra.window_cost_limit = windowCostLimit.value
    extra.window_cost_sticky_reserve = windowCostStickyReserve.value ?? 10
  }

  if (sessionLimitEnabled.value && maxSessions.value != null && maxSessions.value > 0) {
    extra.max_sessions = maxSessions.value
    extra.session_idle_timeout_minutes = sessionIdleTimeout.value ?? 5
  }

  if (rpmLimitEnabled.value) {
    const DEFAULT_BASE_RPM = 15
    extra.base_rpm = (baseRpm.value != null && baseRpm.value > 0)
      ? baseRpm.value
      : DEFAULT_BASE_RPM
    extra.rpm_strategy = rpmStrategy.value
    if (rpmStickyBuffer.value != null && rpmStickyBuffer.value > 0) {
      extra.rpm_sticky_buffer = rpmStickyBuffer.value
    }
  }

  if (userMsgQueueMode.value) {
    extra.user_msg_queue_mode = userMsgQueueMode.value
  }

  extra.enable_tls_fingerprint = tlsFingerprintEnabled.value

  if (sessionIdMaskingEnabled.value) {
    extra.session_id_masking_enabled = true
  }

  if (cacheTTLOverrideEnabled.value) {
    extra.cache_ttl_override_enabled = true
    extra.cache_ttl_override_target = cacheTTLOverrideTarget.value
  }

  extra.claude_oauth_mode = claudeOAuthMode.value
  if (claudeOAuthFiveHourRateLimitThresholdPercent.value != null && claudeOAuthFiveHourRateLimitThresholdPercent.value > 0) {
    extra.claude_oauth_5h_rate_limit_threshold_percent = Math.min(100, Math.max(0, claudeOAuthFiveHourRateLimitThresholdPercent.value))
  }
  extra.claude_oauth_5h_new_session_guard_enabled = Boolean(claudeOAuthFiveHourNewSessionGuardEnabled.value)
  if (isValidFiveHourNewSessionGuardThreshold(claudeOAuthFiveHourNewSessionGuardThresholdPercent.value)) {
    extra.claude_oauth_5h_new_session_guard_threshold_percent = claudeOAuthFiveHourNewSessionGuardThresholdPercent.value
  }
  if (clientOSRoutingMode.value !== 'off' && clientOSRoutingTargets.value.length > 0) {
    extra.client_os_routing_mode = clientOSRoutingMode.value
    extra.client_os_routing_targets = [...clientOSRoutingTargets.value]
  } else {
    delete extra.client_os_routing_mode
    delete extra.client_os_routing_targets
  }
  extra.claude_oauth_carpool_users_only = Boolean(carpoolUsersOnly.value)
  delete extra.claude_oauth_carpool_trusted_only
  if (claudeOAuthMode.value === 'carpool' && claudeOAuthCarpoolTrustedOnly.value) {
    extra.claude_oauth_carpool_trusted_only = true
  }
  delete extra.claude_oauth_carpool_unlimited_devices
  delete extra.claude_oauth_carpool_auto_expand_enabled
  delete extra.claude_oauth_carpool_auto_maintenance_target
  delete extra.claude_oauth_carpool_maintenance_free_slots
  delete extra.claude_oauth_single_device_admission_enabled
  delete extra.claude_oauth_single_device_admission_auto_expand_enabled
  if (claudeOAuthMode.value === 'shared') {
    extra.claude_oauth_shared_bucket_count = Math.min(32, Math.max(1, claudeOAuthSharedBucketCount.value || 5))
  } else if (claudeOAuthMode.value === 'carpool') {
    extra.claude_oauth_carpool_device_limit = Math.min(32, Math.max(1, claudeOAuthCarpoolDeviceLimit.value || 5))
    extra.claude_oauth_carpool_maintenance_interval_hours = Math.min(720, Math.max(1, Math.trunc(carpoolMaintenanceIntervalHours.value || 24)))
    extra.claude_oauth_carpool_maintenance_admissions_per_cycle = Math.min(claudeOAuthCarpoolDeviceLimit.value, Math.max(0, Math.trunc(carpoolAdmissionsPerCycle.value || 0)))
    extra.claude_oauth_carpool_maintenance_evict_idle_hours = normalizeCarpoolEvictIdleHours(carpoolEvictIdleHours.value)
    delete extra.claude_oauth_carpool_auto_maintenance_target
    delete extra.claude_oauth_carpool_maintenance_free_slots
    if (claudeOAuthCarpoolUnlimitedDevices.value) {
      extra.claude_oauth_carpool_unlimited_devices = true
    } else if (claudeOAuthCarpoolAutoExpand.value) {
      extra.claude_oauth_carpool_auto_expand_enabled = true
    }
  } else if (claudeOAuthMode.value === 'single_device') {
    extra.claude_oauth_single_device_admission_enabled = claudeOAuthSingleDeviceAdmissionEnabled.value
    if (claudeOAuthSingleDeviceAdmissionEnabled.value) {
      extra.claude_oauth_single_device_admission_limit = Math.min(32, Math.max(1, claudeOAuthSingleDeviceAdmissionLimit.value || 5))
      extra.claude_oauth_single_device_admission_target = Math.min(32, Math.max(1, claudeOAuthSingleDeviceAdmissionTarget.value || 16))
      extra.claude_oauth_single_device_admission_auto_expand_enabled = claudeOAuthSingleDeviceAdmissionAutoExpand.value
    }
    extra.claude_oauth_disable_token_refresh = claudeOAuthDisableTokenRefresh.value
    if (claudeOAuthDisableTokenRefresh.value) {
      extra.claude_oauth_token_disable_before_expiry_minutes = claudeOAuthTokenDisableBeforeExpiryMinutes.value ?? 3
    }
    const fixedAccountUUID = claudeOAuthFixedAccountUUID.value.trim()
    if (addMethod.value === 'setup-token') {
      delete extra.account_uuid
    } else {
      if (!fixedAccountUUID) {
        throw new Error('single_device requires Fixed Account UUID')
      }
      extra.account_uuid = fixedAccountUUID
    }
    if (!claudeOAuthFixedDeviceID.value.trim()) {
      throw new Error('single_device requires Fixed Device ID')
    }
    extra.claude_oauth_fixed_device_id = claudeOAuthFixedDeviceID.value.trim()
    extra.claude_oauth_fixed_headers_enabled = claudeOAuthFixedHeadersEnabled.value
    if (claudeOAuthFixedHeadersText.value.trim()) {
      if (claudeOAuthFixedHeadersEnabled.value) {
        extra.claude_oauth_fixed_headers_text = claudeOAuthFixedHeadersText.value.trim()
      } else {
        extra.claude_oauth_fixed_headers_saved_text = claudeOAuthFixedHeadersText.value.trim()
      }
    }
  }

  return buildAccountBlockedModelsExtra(extra) || {}
}


// Anthropic OAuth 授权码兑换
const handleAnthropicExchange = async (authCode: string) => {
  // The binding confirmed in step 1, taken when the admin starts this action.
  const binding = requireStandardBinding()
  if (!binding) return
  if (!authCode.trim() || !oauth.sessionId.value) return

  oauth.loading.value = true
  oauth.error.value = ''

  try {
    const proxyConfig = form.proxy_id ? { proxy_id: form.proxy_id } : {}
    const endpoint =
      binding.type === 'oauth'
        ? '/admin/accounts/exchange-code'
        : '/admin/accounts/exchange-setup-token-code'

    let tokenInfo: Record<string, unknown>
    try {
      tokenInfo = await adminAPI.accounts.exchangeCode(endpoint, {
        session_id: oauth.sessionId.value,
        code: authCode.trim(),
        ...proxyConfig
      })
    } catch (error: any) {
      oauth.error.value =
        error.response?.data?.detail || t('admin.accounts.oauth.failedToExchangeCode')
      appStore.showError(oauth.error.value)
      return
    }

    const baseExtra = oauth.buildExtraInfo(tokenInfo) || {}
    const extra = buildAnthropicOAuthExtra(baseExtra)

    const credentials: Record<string, unknown> = { ...tokenInfo }
    applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')
    try {
      await createAccountAndFinish(binding.platform, binding.type, credentials, extra, binding)
    } catch (error: any) {
      const detail = error.response?.data?.detail || error.message
      oauth.error.value = detail
        ? `${t('admin.accounts.failedToCreate')}: ${detail}`
        : t('admin.accounts.failedToCreate')
      appStore.showError(oauth.error.value)
      return
    }
  } catch (error: any) {
    oauth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
    appStore.showError(oauth.error.value)
  } finally {
    oauth.loading.value = false
  }
}

// Antigravity OAuth 回调兑换创建
const handleAntigravityExchange = async () => {
  if (!antigravityPlatformEnabled.value) return
  const binding = step2Binding
  if (!binding || binding.kind !== 'antigravity') {
    appStore.showInfo(t('admin.accounts.hostedOwner.groupsChanged'))
    return
  }
  const sessionId = antigravityOAuth.sessionId.value
  const exchangeParams = resolveAntigravityExchangeParams(
    oauthFlowRef.value?.antigravityCallback,
    antigravityOAuth.oauthState.value
  )
  if (!sessionId || !exchangeParams) return

  const capturedGen = modalGen
  const capturedBindingSeq = binding.seq
  const result = await antigravityOAuth.createAccount({
    session_id: sessionId,
    code: exchangeParams.code,
    state: exchangeParams.state,
    proxy_id: binding.proxyId,
    name: binding.name || undefined,
    notes: binding.notes || undefined,
    concurrency: binding.concurrency,
    priority: binding.priority,
    group_ids: binding.groupIds.length > 0 ? binding.groupIds : undefined
  })
  if (!result) return

  const isStillOpen = () =>
    capturedGen === modalGen && capturedBindingSeq === bindingSeq && props.show
  if (result.status === 'ok') {
    appStore.showSuccess(t('admin.accounts.accountCreated'))
    const warnings = localizeAntigravityWarnings(result.data.warnings)
    if (warnings.length > 0) {
      appStore.showWarning(warnings.join(' '))
    }
    emit('created')
    if (isStillOpen()) {
      handleClose()
    }
    return
  }

  if (!result.definiteRejection) {
    emit('created')
  }
  if (isStillOpen()) {
    appStore.showError(result.message)
  }
}

// Grok Device Code OAuth 兑换创建
const handleGrokExchange = async () => {
  if (!grokPlatformEnabled.value) return
  const binding = step2Binding
  if (!binding || binding.kind !== 'grok') {
    appStore.showInfo(t('admin.accounts.hostedOwner.groupsChanged'))
    return
  }
  const sessionId = grokOAuth.sessionId.value
  if (!sessionId) return

  const capturedGen = modalGen
  const capturedBindingSeq = binding.seq
  const payload = {
    session_id: sessionId,
    proxy_id: binding.proxyId,
    name: binding.name || undefined,
    notes: binding.notes || undefined,
    concurrency: binding.concurrency,
    priority: binding.priority,
    rate_multiplier: binding.rateMultiplier,
    group_ids: binding.groupIds.length > 0 ? binding.groupIds : undefined,
    ...(binding.carpoolUsersOnly || binding.carpoolUserIds.length > 0 || binding.carpoolApiKeyIds.length > 0
      ? {
          carpool_users_only: binding.carpoolUsersOnly,
          carpool_user_ids: binding.carpoolUserIds,
          carpool_api_key_ids: binding.carpoolApiKeyIds
        }
      : {})
  }
  const result = await grokOAuth.createAccount(payload)
  if (!result) return

  const isStillOpen = () =>
    capturedGen === modalGen && capturedBindingSeq === bindingSeq && props.show
  if (result.status === 'ok') {
    appStore.showSuccess(t('admin.accounts.accountCreated'))
    emit('created')
    if (isStillOpen()) {
      handleClose()
    }
    return
  }
  if (result.status === 'pending') {
    if (isStillOpen()) {
      appStore.showInfo(result.message)
    }
    return
  }
  if (!result.definiteRejection) {
    emit('created')
  }
  if (isStillOpen()) {
    appStore.showError(result.message)
  }
}

// 主入口：根据平台路由到对应处理函数
const handleExchangeCode = async () => {
  const authCode = oauthFlowRef.value?.authCode || ''

  switch (form.platform) {
    case 'openai':
      return handleOpenAIExchange(authCode)
    case 'anthropic':
      return handleAnthropicExchange(authCode)
    case 'antigravity':
      return handleAntigravityExchange()
    case 'grok':
      return handleGrokExchange()
  }
}

const handleCookieAuth = async (sessionKey: string) => {
  if (form.platform !== 'anthropic') return
  // The binding confirmed in step 1, taken when the admin starts this action.
  const binding = requireStandardBinding()
  if (!binding) return
  const owner = binding.owner
  oauth.loading.value = true
  oauth.error.value = ''

  try {
    const proxyConfig = form.proxy_id ? { proxy_id: form.proxy_id } : {}
    const keys = oauth.parseSessionKeys(sessionKey)

    if (keys.length === 0) {
      oauth.error.value = t('admin.accounts.oauth.pleaseEnterSessionKey')
      return
    }

    const tempUnschedPayload = tempUnschedEnabled.value
      ? buildTempUnschedRules(tempUnschedRules.value)
      : []
    if (tempUnschedEnabled.value && tempUnschedPayload.length === 0) {
      appStore.showError(t('admin.accounts.tempUnschedulable.rulesInvalid'))
      return
    }

    const endpoint =
      binding.type === 'oauth'
        ? '/admin/accounts/cookie-auth'
        : '/admin/accounts/setup-token-cookie-auth'

    let successCount = 0
    let failedCount = 0
    const errors: string[] = []

    for (let i = 0; i < keys.length; i++) {
      try {
        const tokenInfo = await adminAPI.accounts.exchangeCode(endpoint, {
          session_id: '',
          code: keys[i],
          ...proxyConfig
        })

        const baseExtra = oauth.buildExtraInfo(tokenInfo) || {}
        const extra = buildAnthropicOAuthExtra(baseExtra)

        const accountName = keys.length > 1 ? `${form.name} #${i + 1}` : form.name

        const credentials: Record<string, unknown> = { ...tokenInfo }
        applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')
        if (tempUnschedEnabled.value) {
          credentials.temp_unschedulable_enabled = true
          credentials.temp_unschedulable_rules = tempUnschedPayload
        }

        await createAccountRecorded({
          carpool_user_ids: carpoolUserIDs.value, carpool_api_key_ids: carpoolAPIKeys.value.map(k => k.id),
          name: accountName,
          notes: form.notes,
          // The confirmed snapshot, never the form as it is after the exchange.
          platform: binding.platform,
          type: binding.type, // 'oauth' or 'setup-token'
          credentials,
          extra,
          proxy_id: form.proxy_id,
          concurrency: form.concurrency,
          load_factor: form.load_factor ?? undefined,
          priority: form.priority,
          rate_multiplier: form.rate_multiplier,
          group_ids: binding.groupIds,
          expires_at: form.expires_at,
          auto_pause_on_expired: autoPauseOnExpired.value
        }, owner)

        successCount++
      } catch (error: any) {
        failedCount++
        errors.push(
          t('admin.accounts.oauth.keyAuthFailed', {
            index: i + 1,
            error: error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
          })
        )
      }
    }

    if (successCount > 0) {
      appStore.showSuccess(t('admin.accounts.oauth.successCreated', { count: successCount }))
      if (failedCount === 0) {
        notifyCreated(owner)
        handleClose()
      } else {
        notifyCreated(owner)
      }
    }

    if (failedCount > 0) {
      oauth.error.value = errors.join('\n')
    }
  } catch (error: any) {
    oauth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.cookieAuthFailed')
  } finally {
    oauth.loading.value = false
  }
}

const handleImportClaudeSetupToken = async (raw: string) => {
  if (form.platform !== 'anthropic') return
  // The binding confirmed in step 1, taken when the admin starts this action.
  const binding = requireStandardBinding()
  if (!binding) return
  oauth.loading.value = true
  oauth.error.value = ''

  try {
    const credentials = buildClaudeSetupTokenCredentials(raw)
    applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')
    const extra = buildAnthropicOAuthExtra({})
    await createAccountAndFinish('anthropic', 'setup-token', credentials, extra, binding)
  } catch (error: any) {
    oauth.error.value =
      error?.message === 'Setup Token is required'
        ? t('admin.accounts.oauth.setupTokenDirectRequired')
        : error?.message || error?.response?.data?.detail || t('admin.accounts.failedToCreate')
    appStore.showError(oauth.error.value)
  } finally {
    oauth.loading.value = false
  }
}

const handleImportClaudeCredentialsJson = async (raw: string) => {
  if (form.platform !== 'anthropic') return
  // The binding confirmed in step 1, taken when the admin starts this action.
  const binding = requireStandardBinding()
  if (!binding) return
  oauth.loading.value = true
  oauth.error.value = ''

  try {
    const parsed = parseClaudeCredentialsJson(raw)
    const extra = buildAnthropicOAuthExtra(parsed.baseExtra)
    const credentials = { ...parsed.credentials }
    applyInterceptWarmup(credentials, interceptWarmupRequests.value, 'create')
    await createAccountAndFinish('anthropic', 'oauth', credentials, extra, binding)
  } catch (error: any) {
    oauth.error.value = error?.message || error?.response?.data?.detail || t('admin.accounts.failedToCreate')
    appStore.showError(oauth.error.value)
  } finally {
    oauth.loading.value = false
  }
}
</script>

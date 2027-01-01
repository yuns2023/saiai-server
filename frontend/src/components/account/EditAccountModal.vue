<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.editAccount')"
    width="normal"
    @close="handleClose"
  >
    <form
      v-if="account"
      id="edit-account-form"
      @submit.prevent="handleSubmit"
      class="space-y-5"
    >
      <div>
        <label class="input-label">{{ t('common.name') }}</label>
        <input v-model="form.name" type="text" required class="input" data-tour="edit-account-form-name" />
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

      <!-- API Key fields (only for apikey type) -->
      <div v-if="account.type === 'apikey'" class="space-y-4">
        <div>
          <label class="input-label">{{ t('admin.accounts.baseUrl') }}</label>
          <input
            v-model="editBaseUrl"
            type="text"
            class="input"
            :placeholder="
              account.platform === 'openai'
                ? 'https://api.openai.com'
                : 'https://api.anthropic.com'
            "
          />
          <p class="input-hint">{{ baseUrlHint }}</p>
        </div>
        <div>
          <label class="input-label">{{ t('admin.accounts.apiKey') }}</label>
          <input
            v-model="editApiKey"
            type="password"
            class="input font-mono"
            :placeholder="
              account.platform === 'openai'
                ? 'sk-proj-...'
                : 'sk-ant-...'
            "
          />
          <p class="input-hint">{{ t('admin.accounts.leaveEmptyToKeep') }}</p>
        </div>

        <div v-if="account.platform === 'openai'">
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
          v-if="account.platform !== 'openai'"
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
              <ModelWhitelistSelector v-model="allowedModels" :platform="account?.platform || 'anthropic'" />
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

      <!-- 透传哲学：OpenAI 账号不再支持账号级模型白名单/映射；上游不识别就直接拒绝。-->

      <!-- Upstream fields (only for upstream type) -->
      <div v-if="account.type === 'upstream'" class="space-y-4">
        <div>
          <label class="input-label">{{ t('admin.accounts.upstream.baseUrl') }}</label>
          <input
            v-model="editBaseUrl"
            type="text"
            class="input"
            placeholder="https://api.example.com"
          />
          <p class="input-hint">{{ t('admin.accounts.upstream.baseUrlHint') }}</p>
        </div>
        <div>
          <label class="input-label">{{ t('admin.accounts.upstream.apiKey') }}</label>
          <input
            v-model="editApiKey"
            type="password"
            class="input font-mono"
            placeholder="sk-..."
          />
          <p class="input-hint">{{ t('admin.accounts.leaveEmptyToKeep') }}</p>
        </div>
      </div>

      <!-- Bedrock fields (for bedrock type, both SigV4 and API Key modes) -->
      <div v-if="account.type === 'bedrock'" class="space-y-4">
        <!-- SigV4 fields -->
        <template v-if="!isBedrockAPIKeyMode">
          <div>
            <label class="input-label">{{ t('admin.accounts.bedrockAccessKeyId') }}</label>
            <input
              v-model="editBedrockAccessKeyId"
              type="text"
              class="input font-mono"
              placeholder="AKIA..."
            />
          </div>
          <div>
            <label class="input-label">{{ t('admin.accounts.bedrockSecretAccessKey') }}</label>
            <input
              v-model="editBedrockSecretAccessKey"
              type="password"
              class="input font-mono"
              :placeholder="t('admin.accounts.bedrockSecretKeyLeaveEmpty')"
            />
            <p class="input-hint">{{ t('admin.accounts.bedrockSecretKeyLeaveEmpty') }}</p>
          </div>
          <div>
            <label class="input-label">{{ t('admin.accounts.bedrockSessionToken') }}</label>
            <input
              v-model="editBedrockSessionToken"
              type="password"
              class="input font-mono"
              :placeholder="t('admin.accounts.bedrockSecretKeyLeaveEmpty')"
            />
            <p class="input-hint">{{ t('admin.accounts.bedrockSessionTokenHint') }}</p>
          </div>
        </template>

        <!-- API Key field -->
        <div v-if="isBedrockAPIKeyMode">
          <label class="input-label">{{ t('admin.accounts.bedrockApiKeyInput') }}</label>
          <input
            v-model="editBedrockApiKeyValue"
            type="password"
            class="input font-mono"
            :placeholder="t('admin.accounts.bedrockApiKeyLeaveEmpty')"
          />
          <p class="input-hint">{{ t('admin.accounts.bedrockApiKeyLeaveEmpty') }}</p>
        </div>

        <!-- Shared: Region -->
        <div>
          <label class="input-label">{{ t('admin.accounts.bedrockRegion') }}</label>
          <input
            v-model="editBedrockRegion"
            type="text"
            class="input"
            placeholder="us-east-1"
          />
          <p class="input-hint">{{ t('admin.accounts.bedrockRegionHint') }}</p>
        </div>

        <!-- Shared: Force Global -->
        <div>
          <label class="flex items-center gap-2 cursor-pointer">
            <input
              v-model="editBedrockForceGlobal"
              type="checkbox"
              class="rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500 dark:border-dark-500"
            />
            <span class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.accounts.bedrockForceGlobal') }}</span>
          </label>
          <p class="input-hint mt-1">{{ t('admin.accounts.bedrockForceGlobalHint') }}</p>
        </div>

        <!-- Model Restriction for Bedrock -->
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
            <div v-for="(mapping, index) in modelMappings" :key="getModelMappingKey(mapping)" class="flex items-center gap-2">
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
                @click="modelMappings.push({ from: preset.from, to: preset.to })"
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
        v-if="account?.platform === 'anthropic'"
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

      <div>
        <label class="input-label">{{ t('admin.accounts.proxy') }}</label>
        <ProxySelector v-model="form.proxy_id" :proxies="proxies" />
      </div>

      <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
        <div>
          <label class="input-label">{{ t('admin.accounts.concurrency') }}</label>
          <input v-model.number="form.concurrency" type="number" min="1" class="input"
            @input="form.concurrency = Math.max(1, form.concurrency || 1)" />
        </div>
        <div>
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
        <div>
          <label class="input-label">{{ t('admin.accounts.billingRateMultiplier') }}</label>
          <input v-model.number="form.rate_multiplier" type="number" min="0" step="0.001" class="input" />
          <p class="input-hint">{{ t('admin.accounts.billingRateMultiplierHint') }}</p>
        </div>
      </div>
      <div class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <label class="input-label">{{ t('admin.accounts.expiresAt') }}</label>
        <input v-model="expiresAtInput" type="datetime-local" class="input" />
        <p class="input-hint">{{ t('admin.accounts.expiresAtHint') }}</p>
      </div>

      <!-- OpenAI WS Mode 三态（off/ctx_pool/passthrough） -->
      <div
        v-if="account?.platform === 'openai' && (account?.type === 'oauth' || (account?.type === 'apikey' && !isOpenAINativeRelay))"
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
        v-if="account?.platform === 'anthropic' && account?.type === 'apikey'"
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
        v-if="account?.platform === 'anthropic' && account?.type === 'apikey'"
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

      <!-- API Key / Bedrock 账号配额限制 -->
      <div v-if="account?.type === 'apikey' || account?.type === 'bedrock'" class="border-t border-gray-200 pt-4 dark:border-dark-600 space-y-4">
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

      <!-- OpenAI OAuth Codex 官方客户端限制开关 -->
      <div
        v-if="account?.platform === 'openai' && account?.type === 'oauth'"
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

      <!-- OpenAI OAuth Codex TLS 指纹（仅显式开启） -->
      <div
        v-if="account?.platform === 'openai' && account?.type === 'oauth'"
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
        v-if="account?.platform === 'openai' && account?.type === 'oauth'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <label class="input-label" for="edit-codex-installation-id-mode">
          {{ t('admin.accounts.openai.codexInstallationIDMode') }}
        </label>
        <select
          id="edit-codex-installation-id-mode"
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
        v-if="account?.platform === 'openai' && account?.type === 'oauth'"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <label for="edit-codex-ua-mode" class="input-label mb-1">
          {{ t('admin.accounts.openai.codexUAPolicy') }}
        </label>
        <p class="mb-2 text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.openai.codexUAPolicyDesc') }}
        </p>
        <select
          id="edit-codex-ua-mode"
          v-model="codexUAMode"
          data-testid="codex-ua-mode-select"
          class="input"
        >
          <option value="off">{{ t('admin.accounts.openai.codexUAModeOff') }}</option>
          <option value="normalize">{{ t('admin.accounts.openai.codexUAModeNormalize') }}</option>
          <option value="fixed">{{ t('admin.accounts.openai.codexUAModeFixed') }}</option>
        </select>
        <div v-if="codexUAMode === 'fixed'" class="mt-3">
          <label for="edit-codex-ua-fixed-preset" class="input-label mb-1">
            {{ t('admin.accounts.openai.codexUAFixedPreset') }}
          </label>
          <select
            id="edit-codex-ua-fixed-preset"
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
        v-if="
          (account?.platform === 'anthropic' && (account?.type === 'oauth' || account?.type === 'setup-token')) ||
          (account?.platform === 'openai' && account?.type === 'oauth')
        "
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <ClientOSRoutingField
          v-model:mode="clientOSRoutingMode"
          v-model:targets="clientOSRoutingTargets"
          id-prefix="edit-client-os-routing"
        />
      </div>

      <!-- OpenAI OAuth Session Limit -->
      <div
        v-if="account?.platform === 'openai' && account?.type === 'oauth'"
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

      <div>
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

      <!-- Quota Control Section (Anthropic OAuth/SetupToken only) -->
      <div
        v-if="account?.platform === 'anthropic' && (account?.type === 'oauth' || account?.type === 'setup-token')"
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
              <label
                v-if="claudeOAuthMode === 'carpool'"
                class="flex items-start gap-3 rounded-lg border border-gray-200 px-3 py-2 dark:border-dark-600"
                :class="{ 'opacity-60': claudeOAuthCarpoolUnlimitedDevices }"
              >
                <input
                  v-model="claudeOAuthCarpoolGroupDeviceIDs"
                  data-testid="carpool-group-device-ids"
                  type="checkbox"
                  :disabled="claudeOAuthCarpoolUnlimitedDevices"
                  class="mt-0.5 h-4 w-4 rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500"
                />
                <span>
                  <span class="block text-sm font-medium text-gray-900 dark:text-white">{{ t('admin.accounts.carpoolGroupDeviceIds') }}</span>
                  <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.carpoolGroupDeviceIdsHint') }}</span>
                  <span v-if="claudeOAuthCarpoolUnlimitedDevices" data-testid="carpool-group-device-ids-needs-limit" class="mt-1 block text-xs text-amber-600 dark:text-amber-400">{{ t('admin.accounts.carpoolGroupDeviceIdsNeedsLimit') }}</span>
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
                  <p class="input-hint" data-testid="carpool-next-maintenance">下次调整：{{ carpoolNextMaintenanceLabel }}</p>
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
                    Fixed Account UUID{{ props.account?.type === 'setup-token' ? ' (not used for setup-token)' : '' }}
                  </label>
                  <input
                    v-model="claudeOAuthFixedAccountUUID"
                    data-testid="claude-oauth-fixed-account-uuid"
                    type="text"
                    class="input"
                    :disabled="props.account?.type === 'setup-token'"
                    :placeholder="props.account?.type === 'setup-token' ? 'Forwarded as empty' : 'e.g. 00000000-0000-4000-8000-000000000001'"
                  />
                  <p v-if="props.account?.type === 'setup-token'" class="input-hint">Setup-token requests always forward an empty account UUID.</p>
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

        <div v-if="claudeOAuthMode === 'carpool' && claudeOAuthCarpoolUnlimitedDevices" data-testid="carpool-unlimited-summary" class="rounded-lg border border-gray-200 p-4 text-sm text-gray-600 dark:border-dark-600 dark:text-gray-300">
          The local carpool device limit and device registry are disabled. Existing bounded-mode records remain unchanged and will be available if the limit is enabled again.
        </div>

        <div v-else-if="claudeOAuthMode === 'carpool'" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between gap-3">
            <div>
              <label class="input-label mb-0">Recorded Devices</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                删除设备会释放容量，但不会返还本轮已使用的新设备名额。
              </p>
            </div>
            <button type="button" class="btn btn-secondary btn-sm" @click="loadClaudeCarpoolDevices" :disabled="carpoolDevicesLoading">
              {{ carpoolDevicesLoading ? 'Loading...' : 'Refresh' }}
            </button>
          </div>
          <div v-if="carpoolDevicesLoading" class="text-sm text-gray-500 dark:text-gray-400">Loading carpool devices...</div>
          <div v-else class="space-y-4">
            <div class="grid grid-cols-1 gap-3 md:grid-cols-3">
              <div class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
                <div class="text-xs text-gray-500 dark:text-gray-400">Limit</div>
                <div class="mt-1 font-medium text-gray-900 dark:text-white">{{ carpoolDevicesOverview?.recorded_limit ?? claudeOAuthCarpoolDeviceLimit }}</div>
              </div>
              <div class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
                <div class="text-xs text-gray-500 dark:text-gray-400">Recorded</div>
                <div class="mt-1 font-medium text-gray-900 dark:text-white">{{ carpoolDevicesOverview?.recorded_count ?? 0 }}</div>
              </div>
              <div class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
                <div class="text-xs text-gray-500 dark:text-gray-400">Overflow</div>
                <div class="mt-1 font-medium text-gray-900 dark:text-white">{{ carpoolDevicesOverview?.overflow_count ?? 0 }}</div>
              </div>
            </div>

            <div v-if="carpoolDevicesOverview?.maintenance_enabled" class="grid grid-cols-1 gap-3 md:grid-cols-2" data-testid="carpool-cycle-overview">
              <div class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
                <div class="text-xs text-gray-500 dark:text-gray-400">本轮剩余可准入名额</div>
                <div class="mt-1 font-medium" data-testid="carpool-admissions-remaining">{{ carpoolDevicesOverview.admissions_remaining === -1 ? '不限（仍受设备总上限约束）' : (carpoolDevicesOverview.admissions_remaining ?? 0) }}</div>
              </div>
              <div class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
                <div class="text-xs text-gray-500 dark:text-gray-400">下次调整时间（本地时间）</div>
                <div class="mt-1 font-medium" data-testid="carpool-cycle-next-at">{{ carpoolDevicesOverview.next_maintenance_at ? new Date(carpoolDevicesOverview.next_maintenance_at).toLocaleString() : '等待初始化计时' }}</div>
              </div>
            </div>

            <div>
              <div class="mb-2 text-sm font-medium text-gray-900 dark:text-white">Recorded Devices</div>
              <div v-if="!carpoolDevicesOverview || carpoolDevicesOverview.recorded_items.length === 0" class="text-sm text-gray-500 dark:text-gray-400">
                No recorded devices yet.
              </div>
              <div v-else class="space-y-3">
                <div
                  v-for="device in carpoolDevicesOverview.recorded_items"
                  :key="device.device_key"
                  class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700"
                >
                  <div class="flex items-start justify-between gap-3">
                    <div class="min-w-0 space-y-1">
                      <div class="font-medium text-gray-900 dark:text-white">Device {{ shortClaudeOAuthValue(device.device_key) }}</div>
                      <div class="text-xs text-gray-500 dark:text-gray-400">Original device: {{ shortClaudeOAuthValue(device.original_device_id) }}</div>
                      <div class="text-xs text-gray-500 dark:text-gray-400">Public device: {{ shortClaudeOAuthValue(device.public_device_id) }}</div>
                      <div class="text-xs text-gray-500 dark:text-gray-400" data-testid="carpool-device-platform-group">
                        {{ t('admin.accounts.carpoolDevicePlatformGroup') }}:
                        <template v-if="device.group_key">{{ device.group_key }} ({{ carpoolDevicePlatformSourceLabel(device.platform_source) }})</template>
                        <template v-else>{{ t('admin.accounts.carpoolDevicePlatformUndecided') }}</template>
                      </div>
                      <div v-if="device.derived_upstream_device_id" class="text-xs text-gray-500 dark:text-gray-400" data-testid="carpool-device-derived-upstream" :title="device.derived_upstream_device_id">
                        {{ t('admin.accounts.carpoolDeviceDerivedUpstreamId') }}: {{ shortClaudeOAuthValue(device.derived_upstream_device_id) }}
                        ({{ device.derived_grouped ? t('admin.accounts.carpoolDeviceDerivedGrouped') : t('admin.accounts.carpoolDeviceDerivedPerDevice') }})
                      </div>
                      <ClaudeDeviceOwnerInfo :owner="device.last_owner" />
                      <div class="text-xs text-gray-500 dark:text-gray-400">UA: {{ device.last_user_agent || '—' }}</div>
                      <div class="text-xs text-gray-500 dark:text-gray-400">OS / Arch: {{ (device.last_os || '—') + ' / ' + (device.last_arch || '—') }}</div>
                      <div class="text-xs text-gray-500 dark:text-gray-400">Runtime: {{ device.last_runtime ? (device.last_runtime + ' ' + (device.last_runtime_version || '')).trim() : '—' }}</div>
                      <div class="text-xs text-gray-500 dark:text-gray-400">SDK: {{ device.last_sdk_version || '—' }}</div>
                      <div class="text-xs text-gray-500 dark:text-gray-400">Created: {{ formatClaudeOAuthTimestamp(device.created_at) }}</div>
                      <div class="text-xs text-gray-500 dark:text-gray-400">Last seen: {{ formatClaudeOAuthTimestamp(device.last_seen_at) }}</div>
                    </div>
                    <button
                      type="button"
                      class="btn btn-danger btn-sm"
                      :disabled="deletingCarpoolDeviceKey === device.device_key"
                      @click="handleDeleteCarpoolDevice(device.device_key)"
                    >
                      {{ deletingCarpoolDeviceKey === device.device_key ? 'Deleting...' : 'Delete' }}
                    </button>
                  </div>
                </div>
              </div>
            </div>

            <div>
              <div class="mb-2 text-sm font-medium text-gray-900 dark:text-white">Overflow Devices</div>
              <div v-if="!carpoolDevicesOverview || carpoolDevicesOverview.overflow_items.length === 0" class="text-sm text-gray-500 dark:text-gray-400">
                No overflow devices.
              </div>
              <div v-else class="space-y-3">
                <div
                  v-for="device in carpoolDevicesOverview.overflow_items"
                  :key="device.device_key"
                  class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700"
                >
                  <div class="min-w-0 space-y-1">
                    <div class="font-medium text-gray-900 dark:text-white">Device {{ shortClaudeOAuthValue(device.device_key) }}</div>
                    <div class="text-xs text-gray-500 dark:text-gray-400">Original device: {{ shortClaudeOAuthValue(device.original_device_id) }}</div>
                    <div class="text-xs text-gray-500 dark:text-gray-400">Reject count: {{ device.reject_count }}</div>
                    <div class="text-xs text-gray-500 dark:text-gray-400">First rejected: {{ formatClaudeOAuthTimestamp(device.first_rejected_at) }}</div>
                    <div class="text-xs text-gray-500 dark:text-gray-400">Last rejected: {{ formatClaudeOAuthTimestamp(device.last_rejected_at) }}</div>
                    <ClaudeDeviceOwnerInfo :owner="device.last_owner" />
                    <div class="text-xs text-gray-500 dark:text-gray-400">UA: {{ device.last_user_agent || '—' }}</div>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>

        <div v-if="claudeOAuthMode === 'shared'" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between gap-3">
            <div>
              <label class="input-label mb-0">Shared Buckets</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                Current shared buckets for this account. Deleting a bucket clears its learned profile and it will be relearned on the next hit.
              </p>
            </div>
            <button type="button" class="btn btn-secondary btn-sm" @click="loadClaudeSharedBuckets" :disabled="sharedBucketsLoading">
              {{ sharedBucketsLoading ? 'Loading...' : 'Refresh' }}
            </button>
          </div>
          <div v-if="sharedBucketsLoading" class="text-sm text-gray-500 dark:text-gray-400">Loading shared buckets...</div>
          <div v-else-if="sharedBuckets.length === 0" class="text-sm text-gray-500 dark:text-gray-400">No shared buckets yet.</div>
          <div v-else class="space-y-3">
            <div
              v-for="bucket in sharedBuckets"
              :key="bucket.bucket"
              class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700"
            >
              <div class="flex items-start justify-between gap-3">
                <div class="min-w-0 space-y-1">
                  <div class="font-medium text-gray-900 dark:text-white">Bucket {{ bucket.bucket + 1 }}</div>
                  <div class="text-xs text-gray-500 dark:text-gray-400">Public device: {{ shortClaudeOAuthValue(bucket.public_device_id) }}</div>
                  <div class="text-xs text-gray-500 dark:text-gray-400">UA: {{ bucket.user_agent || bucket.last_user_agent || '—' }}</div>
                  <div class="text-xs text-gray-500 dark:text-gray-400">Last seen: {{ formatClaudeOAuthTimestamp(bucket.last_seen_at) }}</div>
                </div>
                <button
                  type="button"
                  class="btn btn-danger btn-sm"
                  :disabled="deletingSharedBucket === bucket.bucket"
                  @click="handleDeleteSharedBucket(bucket.bucket)"
                >
                  {{ deletingSharedBucket === bucket.bucket ? 'Deleting...' : 'Delete' }}
                </button>
              </div>
            </div>
          </div>
        </div>

        <div v-if="claudeOAuthMode === 'single_device' && claudeOAuthSingleDeviceAdmissionEnabled" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between">
            <div>
              <label class="input-label mb-0">Incoming Devices</label>
              <p class="input-hint">Original client device IDs. UA slots below are separate.</p>
            </div>
            <button type="button" class="btn btn-secondary btn-sm" @click="loadSingleDeviceAdmissions" :disabled="singleDeviceAdmissionsLoading">Refresh</button>
          </div>
          <p class="text-sm text-gray-500 dark:text-gray-400">{{ singleDeviceAdmissions?.recorded_count ?? 0 }} / {{ singleDeviceAdmissions?.recorded_limit ?? claudeOAuthSingleDeviceAdmissionLimit }} admitted; {{ singleDeviceAdmissions?.overflow_count ?? 0 }} rejected</p>
          <div v-for="device in singleDeviceAdmissions?.recorded_items || []" :key="device.device_key" class="mt-2 flex items-center justify-between rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
            <div class="min-w-0">
              <div class="truncate">{{ shortClaudeOAuthValue(device.original_device_id) }}</div>
              <div class="text-xs text-gray-500">Last seen: {{ formatClaudeOAuthTimestamp(device.last_seen_at) }}</div>
            </div>
            <button type="button" class="btn btn-danger btn-sm" @click="handleDeleteSingleDeviceAdmission(device.device_key)">Delete</button>
          </div>
        </div>
        <div v-if="claudeOAuthMode === 'single_device'" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between gap-3">
            <div>
              <label class="input-label mb-0">Single Device Slots</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                Dynamic UA slots learned for this single_device account. Identity stays fixed; slots only reflect UA template variants.
              </p>
            </div>
            <button type="button" class="btn btn-secondary btn-sm" @click="loadClaudeSingleDeviceSlots" :disabled="singleDeviceSlotsLoading">
              {{ singleDeviceSlotsLoading ? 'Loading...' : 'Refresh' }}
            </button>
          </div>
          <div class="mb-4 grid grid-cols-1 gap-3 md:grid-cols-2">
            <div class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
              <div class="text-xs text-gray-500 dark:text-gray-400">Fixed account UUID</div>
              <div class="mt-1 font-medium text-gray-900 dark:text-white break-all">{{ claudeOAuthFixedAccountUUID || '—' }}</div>
            </div>
            <div class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
              <div class="text-xs text-gray-500 dark:text-gray-400">Fixed device ID</div>
              <div class="mt-1 font-medium text-gray-900 dark:text-white break-all">{{ claudeOAuthFixedDeviceID || '—' }}</div>
            </div>
          </div>
          <div v-if="singleDeviceSlotsLoading" class="text-sm text-gray-500 dark:text-gray-400">Loading single_device slots...</div>
          <div v-else-if="singleDeviceSlots.length === 0" class="text-sm text-gray-500 dark:text-gray-400">No single_device slots yet.</div>
          <div v-else class="space-y-3">
            <div
              v-for="slot in singleDeviceSlots"
              :key="slot.slot"
              class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700"
            >
              <div class="space-y-1">
                <div class="font-medium text-gray-900 dark:text-white">Slot {{ slot.slot + 1 }} · {{ slot.slot_key }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">UA: {{ slot.user_agent || slot.last_user_agent || '—' }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Accept: {{ slot.accept || '—' }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Content-Type: {{ slot.content_type || '—' }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Accept-Encoding: {{ slot.accept_encoding || '—' }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Runtime: {{ slot.stainless_runtime || '—' }} / {{ slot.stainless_runtime_version || '—' }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Package: {{ slot.stainless_package_version || '—' }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Last seen: {{ formatClaudeOAuthTimestamp(slot.last_seen_at) }}</div>
              </div>
            </div>
          </div>
        </div>

        <div v-if="claudeOAuthMode === 'pinned'" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between gap-3">
            <div>
              <label class="input-label mb-0">Pinned Binding</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                This pinned account acts as one stable device slot. It can be persistently bound to a real device and reused when its load is lower than other bound accounts.
              </p>
            </div>
            <button type="button" class="btn btn-secondary btn-sm" @click="loadClaudePinnedBinding" :disabled="pinnedBindingLoading">
              {{ pinnedBindingLoading ? 'Loading...' : 'Refresh' }}
            </button>
          </div>
          <div v-if="pinnedBindingLoading" class="text-sm text-gray-500 dark:text-gray-400">Loading pinned binding...</div>
          <div v-else-if="!pinnedBinding" class="text-sm text-gray-500 dark:text-gray-400">No pinned binding yet.</div>
          <div v-else class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
            <div class="flex items-start justify-between gap-3">
              <div class="min-w-0 space-y-1">
                <div class="font-medium text-gray-900 dark:text-white">{{ pinnedBinding.account_name || `Account ${pinnedBinding.account_id}` }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Account UUID: {{ pinnedBinding.account_uuid || '—' }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Slot key: {{ pinnedBinding.slot_key }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Device key: {{ shortClaudeOAuthValue(pinnedBinding.device_key) }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Original device: {{ shortClaudeOAuthValue(pinnedBinding.original_device_id) }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">First bound: {{ formatClaudeOAuthTimestamp(pinnedBinding.first_bound_at) }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Last used: {{ formatClaudeOAuthTimestamp(pinnedBinding.last_used_at) }}</div>
              </div>
              <button
                type="button"
                class="btn btn-danger btn-sm"
                :disabled="deletingPinnedBinding"
                @click="handleDeletePinnedBinding"
              >
                {{ deletingPinnedBinding ? 'Deleting...' : 'Delete' }}
              </button>
            </div>
          </div>
        </div>

        <div v-if="claudeOAuthMode === 'pinned'" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <div class="mb-3 flex items-center justify-between gap-3">
            <div>
              <label class="input-label mb-0">Pinned Binding</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                Current pinned device binding for this account slot.
              </p>
            </div>
            <button type="button" class="btn btn-secondary btn-sm" @click="loadClaudePinnedBinding" :disabled="pinnedBindingLoading">
              {{ pinnedBindingLoading ? 'Loading...' : 'Refresh' }}
            </button>
          </div>
          <div v-if="pinnedBindingLoading" class="text-sm text-gray-500 dark:text-gray-400">Loading pinned binding...</div>
          <div v-else-if="!pinnedBinding" class="text-sm text-gray-500 dark:text-gray-400">No pinned binding yet.</div>
          <div v-else class="rounded-lg bg-gray-50 p-3 text-sm dark:bg-dark-700">
            <div class="flex items-start justify-between gap-3">
              <div class="min-w-0 space-y-1">
                <div class="font-medium text-gray-900 dark:text-white">{{ pinnedBinding.account_name || `Account ${pinnedBinding.account_id}` }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Slot key: {{ pinnedBinding.slot_key }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Account UUID: {{ pinnedBinding.account_uuid || '—' }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Device key: {{ shortClaudeOAuthValue(pinnedBinding.device_key) }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Original device: {{ shortClaudeOAuthValue(pinnedBinding.original_device_id) }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">First bound: {{ formatClaudeOAuthTimestamp(pinnedBinding.first_bound_at) }}</div>
                <div class="text-xs text-gray-500 dark:text-gray-400">Last used: {{ formatClaudeOAuthTimestamp(pinnedBinding.last_used_at) }}</div>
              </div>
              <button
                type="button"
                class="btn btn-danger btn-sm"
                :disabled="deletingPinnedBinding"
                @click="handleDeletePinnedBinding"
              >
                {{ deletingPinnedBinding ? 'Deleting...' : 'Delete' }}
              </button>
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

      <div
        v-if="account.platform !== 'openai' && !isAntigravity && !isGrok"
        class="border-t border-gray-200 pt-4 dark:border-dark-600"
      >
        <label class="input-label" for="edit-account-blocked-model-patterns">
          {{ t('admin.accounts.accountBlockedModels') }}
        </label>
        <textarea
          id="edit-account-blocked-model-patterns"
          v-model="blockedModelPatternsText"
          rows="3"
          class="input font-mono text-sm"
          data-testid="account-blocked-model-patterns"
          :placeholder="t('admin.accounts.accountBlockedModelsPlaceholder')"
        />
        <p class="input-hint">{{ t('admin.accounts.accountBlockedModelsHint') }}</p>
      </div>

      <!-- Account-level allowlists (specified users or API keys, every platform / account type) -->
      <AccountAllowListSection
        v-model:enabled="carpoolUsersOnly"
        v-model:user-ids="carpoolUserIDs"
        v-model:api-keys="carpoolAPIKeys"
      />

      <!-- Admin account deny lists (every platform / account type) -->
      <AccountDenyListSection
        v-model:user-ids="denyLists.userIDs.value"
        v-model:api-keys="denyLists.apiKeys.value"
        :state="denyLists.state.value"
      />

      <div class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <div>
          <label class="input-label">{{ t('common.status') }}</label>
          <Select v-model="form.status" :options="statusOptions" />
        </div>

      </div>

      <!-- Group Selection - 仅标准模式显示 -->
      <div v-if="!authStore.isSimpleMode" class="space-y-2">
        <p
          v-if="(isAntigravity || isGrok) && groupsLoadState !== 'loaded'"
          data-testid="edit-antigravity-groups-unavailable"
          class="text-xs text-amber-700 dark:text-amber-400"
        >
          {{ isGrok ? t('admin.accounts.grok.groupsLoadRequired') : t('admin.accounts.antigravity.groupsLoadRequired') }}
        </p>
        <div
          v-if="(isAntigravity || isGrok) && groupsLoadState === 'loaded' && unavailableBoundGroupIds.length > 0"
          data-testid="edit-antigravity-unavailable-groups"
          class="rounded-lg border border-amber-200 bg-amber-50 p-2.5 text-xs text-amber-800 dark:border-amber-700/50 dark:bg-amber-900/20 dark:text-amber-200"
        >
          <p class="mb-1.5">{{ isGrok ? t('admin.accounts.grok.unavailableGroupsHint') : t('admin.accounts.antigravity.unavailableGroupsHint') }}</p>
          <div class="flex flex-wrap gap-1.5">
            <span
              v-for="gid in unavailableBoundGroupIds"
              :key="gid"
              :data-testid="`unavailable-group-chip-${gid}`"
              class="inline-flex items-center gap-1 rounded-full bg-amber-100 px-2 py-0.5 font-mono text-[11px] text-amber-800 dark:bg-amber-800/40 dark:text-amber-200"
            >
              #{{ gid }}
              <button
                type="button"
                :aria-label="t('common.remove')"
                :data-testid="`remove-unavailable-group-${gid}`"
                class="hover:text-red-600 dark:hover:text-red-300"
                @click="removeUnavailableGroupId(gid)"
              >
                ×
              </button>
            </span>
          </div>
        </div>
        <div :class="(isAntigravity || isGrok) && groupsLoadState !== 'loaded' && 'pointer-events-none opacity-50'">
          <GroupSelector
            v-model="form.group_ids"
            :groups="editGroupOptions"
            :platform="account?.platform"
            data-tour="account-form-groups"
          />
        </div>
      </div>

    </form>

    <template #footer>
      <div v-if="account" class="flex justify-end gap-3">
        <button @click="handleClose" type="button" class="btn btn-secondary">
          {{ t('common.cancel') }}
        </button>
        <button
          type="submit"
          form="edit-account-form"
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
          {{ submitting ? t('admin.accounts.updating') : t('common.update') }}
        </button>
      </div>
    </template>
  </BaseDialog>

  <HostedOwnerPromptDialog :question="hostedOwnerQuestion" @choose="chooseHostedOwner" />
</template>

<script setup lang="ts">
import { ref, reactive, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { adminAPI } from '@/api/admin'
import ClaudeDeviceOwnerInfo from './ClaudeDeviceOwnerInfo.vue'
import type { ClaudeCarpoolDeviceOverview, ClaudePinnedBinding, ClaudeSharedBucket, ClaudeSingleDeviceSlot } from '@/api/admin/accounts'
import type { Account, CarpoolAPIKeyRef, Proxy, AdminGroup } from '@/types'
import HostedOwnerPromptDialog from '@/components/admin/account/HostedOwnerPromptDialog.vue'
import { useHostedOwnerPrompt, type HostedOwnerOffer } from '@/composables/useHostedOwnerPrompt'
import type { HostedOwnerAssignRequest } from '@/utils/hostedOwnerPrompt'
import AccountAllowListSection from './AccountAllowListSection.vue'
import AccountDenyListSection from './AccountDenyListSection.vue'
import { useAccountDenyLists } from '@/composables/useAccountDenyLists'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import ModelWhitelistSelector from '@/components/account/ModelWhitelistSelector.vue'
import ClientOSRoutingField, {
  type ClientOSRoutingMode,
  type ClientOSFamily
} from '@/components/account/ClientOSRoutingField.vue'
import QuotaLimitCard from '@/components/account/QuotaLimitCard.vue'
import { applyInterceptWarmup } from '@/components/account/credentialsBuilder'
import { formatDateTimeLocalInput, parseDateTimeLocalInput } from '@/utils/format'
import { createStableObjectKeyResolver } from '@/utils/stableObjectKey'
import { normalizeCarpoolEvictIdleHours } from '@/utils/carpoolEvictIdle'
import {
  formatAccountBlockedModelPatterns,
  parseAccountBlockedModelPatterns
} from '@/utils/accountBlockedModels'
import {
  isAntigravityAccountBindableGroup,
  isAntigravityAccountManageable,
  isGrokAccountBindableGroup,
  isGrokAccountManageable
} from '@/utils/platforms'
import { forceAntigravityPlatformDisabled } from '@/composables/useAntigravitySwitch'
import { forceGrokPlatformDisabled } from '@/composables/useGrokSwitch'
import { extractErrorReason } from '@/api/admin/antigravity'
import {
  // OPENAI_WS_MODE_CTX_POOL,
  OPENAI_WS_MODE_OFF,
  OPENAI_WS_MODE_PASSTHROUGH,
  isOpenAIWSModeEnabled,
  resolveOpenAIWSModeConcurrencyHintKey,
  type OpenAIWSMode,
  resolveOpenAIWSModeFromExtra
} from '@/utils/openaiWsMode'
import {
  OPENAI_UPSTREAM_PROTOCOL_CODEX_NATIVE_RELAY_V1,
  OPENAI_UPSTREAM_PROTOCOL_PLATFORM_COMPAT,
  resolveOpenAIUpstreamProtocol,
  type OpenAIUpstreamProtocol
} from '@/utils/openaiUpstreamProtocol'
import {
  getPresetMappingsByPlatform,
  commonErrorCodes,
  buildModelMappingObject
} from '@/composables/useModelWhitelist'

interface Props {
  show: boolean
  account: Account | null
  proxies: Proxy[]
  groups: AdminGroup[]
  groupsLoadState?: 'loading' | 'loaded' | 'failed'
}

const props = withDefaults(defineProps<Props>(), { groupsLoadState: 'loaded' })
const isAntigravity = computed(() => props.account?.platform === 'antigravity')
const isGrok = computed(() => props.account?.platform === 'grok')
const editGroupOptions = computed(() => {
  if (isAntigravity.value) return props.groups.filter(isAntigravityAccountBindableGroup)
  if (isGrok.value) return props.groups.filter(isGrokAccountBindableGroup)
  return props.groups
})
const originalGroupIds = ref<number[]>([])
const unavailableBoundGroupIds = computed(() => {
  if ((!isAntigravity.value && !isGrok.value) || props.groupsLoadState !== 'loaded') return []
  const available = new Set(editGroupOptions.value.map(g => g.id))
  return form.group_ids.filter(id => !available.has(id))
})
const removeUnavailableGroupId = (id: number) => {
  if (props.groupsLoadState !== 'loaded') return
  form.group_ids = form.group_ids.filter(gid => gid !== id)
}
const sameGroupIdSet = (a: readonly number[], b: readonly number[]) => {
  const left = new Set(a)
  const right = new Set(b)
  return left.size === right.size && [...left].every(id => right.has(id))
}
const emit = defineEmits<{
  close: []
  updated: [account: Account]
  /** A save failed after possibly committing part of it: the list should be re-read. */
  'save-failed': [accountID: number]
  /** The saved account, bound to the hosted group the admin chose to make the owner's (set after the save). */
  'owner-assign': [request: HostedOwnerAssignRequest]
}>()

// Hosted group owner (托管组号主): asked before saving when the admin bindings change;
// the choice travels with that one submission and is applied by the parent after its save.
const { question: hostedOwnerQuestion, choose: chooseHostedOwner, resolvePlan: resolveHostedOwnerPlan } = useHostedOwnerPrompt()

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()

// Platform-specific hint for Base URL
const baseUrlHint = computed(() => {
  if (!props.account) return t('admin.accounts.baseUrlHint')
  if (props.account.platform === 'openai') return t('admin.accounts.openai.baseUrlHint')
  return t('admin.accounts.baseUrlHint')
})

const bedrockPresets = computed(() => getPresetMappingsByPlatform('bedrock'))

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
const submitting = ref(false)
const editBaseUrl = ref('https://api.anthropic.com')
const editApiKey = ref('')
// Bedrock credentials
const editBedrockAccessKeyId = ref('')
const editBedrockSecretAccessKey = ref('')
const editBedrockSessionToken = ref('')
const editBedrockRegion = ref('')
const editBedrockForceGlobal = ref(false)
const editBedrockApiKeyValue = ref('')
const isBedrockAPIKeyMode = computed(() =>
  props.account?.type === 'bedrock' &&
  (props.account?.credentials as Record<string, unknown>)?.auth_mode === 'apikey'
)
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
const autoPauseOnExpired = ref(false)
const tempUnschedEnabled = ref(false)
const tempUnschedRules = ref<TempUnschedRuleForm[]>([])
const getModelMappingKey = createStableObjectKeyResolver<ModelMapping>('edit-model-mapping')
const getTempUnschedRuleKey = createStableObjectKeyResolver<TempUnschedRuleForm>('edit-temp-unsched-rule')

// Quota control state (Anthropic OAuth/SetupToken only)
const windowCostEnabled = ref(false)
const windowCostLimit = ref<number | null>(null)
const windowCostStickyReserve = ref<number | null>(null)
const sessionLimitEnabled = ref(false)
const maxSessions = ref<number | null>(null)
const sessionIdleTimeout = ref<number | null>(null)
const toggleSessionLimit = () => {
  sessionLimitEnabled.value = !sessionLimitEnabled.value
  if (sessionLimitEnabled.value && props.account?.platform === 'openai' && props.account?.type === 'oauth') {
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
const tlsFingerprintEnabled = ref(false)
const sessionIdMaskingEnabled = ref(false)
const cacheTTLOverrideEnabled = ref(false)
const cacheTTLOverrideTarget = ref<string>('5m')
const claudeOAuthMode = ref<'carpool' | 'shared' | 'pinned' | 'single_device'>('carpool')
const claudeOAuthCarpoolDeviceLimit = ref<number>(5)
const claudeOAuthCarpoolTrustedOnly = ref(false)
const carpoolUsersOnly = ref(false)
const carpoolUserIDs = ref<number[]>([])
const carpoolAPIKeys = ref<CarpoolAPIKeyRef[]>([])
// Admin account deny lists: read from the server per opened account; only a
// loaded state is ever submitted.
const denyLists = useAccountDenyLists()
const claudeOAuthCarpoolUnlimitedDevices = ref(false)
const claudeOAuthCarpoolAutoExpand = ref(false)
const claudeOAuthCarpoolGroupDeviceIDs = ref(false)
// Grouping lives in the bounded device registry: never with unlimited devices.
watch(claudeOAuthCarpoolUnlimitedDevices, (unlimited) => {
  if (unlimited) claudeOAuthCarpoolGroupDeviceIDs.value = false
})
const carpoolDevicePlatformSourceLabel = (source?: string) => {
  switch (source) {
    case 'self': return t('admin.accounts.carpoolDevicePlatformSourceSelf')
    case 'borrowed': return t('admin.accounts.carpoolDevicePlatformSourceBorrowed')
    case 'none': return t('admin.accounts.carpoolDevicePlatformSourceNone')
    default: return source || ''
  }
}
const carpoolMaintenanceIntervalHours = ref<number>(24)
const carpoolAdmissionsPerCycle = ref<number>(0)
const carpoolEvictIdleHours = ref<number>(24)
const carpoolNextMaintenanceLabel = computed(() => {
  const extra = props.account?.extra || {}
  if (extra.claude_oauth_carpool_auto_expand_enabled !== true || extra.claude_oauth_carpool_unlimited_devices === true) {
    return '保存后约一分钟内进行首轮调整'
  }
  if (Number(extra.claude_oauth_carpool_maintenance_interval_hours || 24) !== carpoolMaintenanceIntervalHours.value) {
    return '保存后开始计时'
  }
  const next = carpoolDevicesOverview.value?.next_maintenance_at || extra.claude_oauth_carpool_next_maintenance_at
  return typeof next === 'string' && Number.isFinite(Date.parse(next)) ? new Date(next).toLocaleString() : '等待初始化计时'
})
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
const carpoolDevicesOverview = ref<ClaudeCarpoolDeviceOverview | null>(null)
const carpoolDevicesLoading = ref(false)
const deletingCarpoolDeviceKey = ref<string | null>(null)
const sharedBuckets = ref<ClaudeSharedBucket[]>([])
const sharedBucketsLoading = ref(false)
const deletingSharedBucket = ref<number | null>(null)
const singleDeviceSlots = ref<ClaudeSingleDeviceSlot[]>([])
const singleDeviceSlotsLoading = ref(false)
const singleDeviceAdmissions = ref<ClaudeCarpoolDeviceOverview | null>(null)
const singleDeviceAdmissionsLoading = ref(false)
const pinnedBinding = ref<ClaudePinnedBinding | null>(null)
const pinnedBindingLoading = ref(false)
const deletingPinnedBinding = ref(false)

const openaiOAuthResponsesWebSocketV2Mode = ref<OpenAIWSMode>(OPENAI_WS_MODE_PASSTHROUGH)
const openaiAPIKeyResponsesWebSocketV2Mode = ref<OpenAIWSMode>(OPENAI_WS_MODE_PASSTHROUGH)
const openaiUpstreamProtocol = ref<OpenAIUpstreamProtocol>(OPENAI_UPSTREAM_PROTOCOL_PLATFORM_COMPAT)
const isOpenAINativeRelay = computed(
  () =>
    props.account?.platform === 'openai' &&
    props.account?.type === 'apikey' &&
    openaiUpstreamProtocol.value === OPENAI_UPSTREAM_PROTOCOL_CODEX_NATIVE_RELAY_V1
)
const codexCLIOnlyEnabled = ref(false)
// OpenAI OAuth Codex TLS fingerprint: on only when explicitly enabled.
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
const editQuotaLimit = ref<number | null>(null)
const editQuotaDailyLimit = ref<number | null>(null)
const editQuotaWeeklyLimit = ref<number | null>(null)
const editDailyResetMode = ref<'rolling' | 'fixed' | null>(null)
const editDailyResetHour = ref<number | null>(null)
const editWeeklyResetMode = ref<'rolling' | 'fixed' | null>(null)
const editWeeklyResetDay = ref<number | null>(null)
const editWeeklyResetHour = ref<number | null>(null)
const editResetTimezone = ref<string | null>(null)
const openAIWSModeOptions = computed(() => [
  { value: OPENAI_WS_MODE_OFF, label: t('admin.accounts.openai.wsModeOff') },
  // TODO: ctx_pool 选项暂时隐藏，待测试完成后恢复
  // { value: OPENAI_WS_MODE_CTX_POOL, label: t('admin.accounts.openai.wsModeCtxPool') },
  { value: OPENAI_WS_MODE_PASSTHROUGH, label: t('admin.accounts.openai.wsModePassthrough') }
])
const openaiResponsesWebSocketV2Mode = computed({
  get: () => {
    if (props.account?.type === 'apikey') {
      return openaiAPIKeyResponsesWebSocketV2Mode.value
    }
    return openaiOAuthResponsesWebSocketV2Mode.value
  },
  set: (mode: OpenAIWSMode) => {
    if (props.account?.type === 'apikey') {
      openaiAPIKeyResponsesWebSocketV2Mode.value = mode
      return
    }
    openaiOAuthResponsesWebSocketV2Mode.value = mode
  }
})
const openAIWSModeConcurrencyHintKey = computed(() =>
  resolveOpenAIWSModeConcurrencyHintKey(openaiResponsesWebSocketV2Mode.value)
)
// Computed: current preset mappings based on platform
const presetMappings = computed(() => getPresetMappingsByPlatform(props.account?.platform || 'anthropic'))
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

// Computed: default base URL based on platform
const defaultBaseUrl = computed(() => {
  if (props.account?.platform === 'openai') return 'https://api.openai.com'
  return 'https://api.anthropic.com'
})

const form = reactive({
  name: '',
  notes: '',
  proxy_id: null as number | null,
  concurrency: 1,
  load_factor: null as number | null,
  priority: 1,
  rate_multiplier: 1,
  status: 'active' as 'active' | 'inactive' | 'error',
  group_ids: [] as number[],
  expires_at: null as number | null
})

const statusOptions = computed(() => {
  const options = [
    { value: 'active', label: t('common.active') },
    { value: 'inactive', label: t('common.inactive') }
  ]
  if (form.status === 'error') {
    options.push({ value: 'error', label: t('admin.accounts.status.error') })
  }
  return options
})

const expiresAtInput = computed({
  get: () => formatDateTimeLocal(form.expires_at),
  set: (value: string) => {
    form.expires_at = parseDateTimeLocal(value)
  }
})

// Watchers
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

const syncFormFromAccount = (newAccount: Account | null) => {
  if (!newAccount) {
    return
  }
  form.name = newAccount.name
  form.notes = newAccount.notes || ''
  form.proxy_id = newAccount.proxy_id
  form.concurrency = newAccount.concurrency
  form.load_factor = newAccount.load_factor ?? null
  form.priority = newAccount.priority
  form.rate_multiplier = newAccount.rate_multiplier ?? 1
  form.status = (newAccount.status === 'active' || newAccount.status === 'inactive' || newAccount.status === 'error')
    ? newAccount.status
    : 'active'
  form.group_ids = [...(newAccount.group_ids || [])]
  originalGroupIds.value = [...(newAccount.group_ids || [])]
  form.expires_at = newAccount.expires_at ?? null

  // Load intercept warmup requests setting (applies to all account types)
  const credentials = newAccount.credentials as Record<string, unknown> | undefined
  interceptWarmupRequests.value = credentials?.intercept_warmup_requests === true
  autoPauseOnExpired.value = newAccount.auto_pause_on_expired === true

  const extra = newAccount.extra as Record<string, unknown> | undefined
  blockedModelPatternsText.value = formatAccountBlockedModelPatterns(extra?.blocked_model_patterns)

  // OpenAI passthrough 开关已下线；旧账号 extra 上的 openai_passthrough/openai_oauth_passthrough 字段读到也忽略。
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
  const supportsClientOSRouting =
    (newAccount.platform === 'anthropic' && (newAccount.type === 'oauth' || newAccount.type === 'setup-token')) ||
    (newAccount.platform === 'openai' && newAccount.type === 'oauth')
  if (supportsClientOSRouting) {
    const rawOSMode = String(
      newAccount.client_os_routing_mode ?? extra?.client_os_routing_mode ?? 'off'
    )
      .trim()
      .toLowerCase()
    const rawOSTargets = Array.isArray(newAccount.client_os_routing_targets)
      ? newAccount.client_os_routing_targets
      : Array.isArray(extra?.client_os_routing_targets)
        ? (extra.client_os_routing_targets as string[])
        : []
    const targetSet = new Set(rawOSTargets.map((v) => String(v || '').trim().toLowerCase()))
    const normalizedTargets = (['windows', 'macos', 'linux'] as const).filter((os) => targetSet.has(os))
    if ((rawOSMode === 'prefer' || rawOSMode === 'strict') && normalizedTargets.length > 0) {
      clientOSRoutingMode.value = rawOSMode
      clientOSRoutingTargets.value = [...normalizedTargets]
    }
  }
  if (newAccount.platform === 'openai' && (newAccount.type === 'oauth' || newAccount.type === 'apikey')) {
    if (newAccount.type === 'apikey') {
      openaiUpstreamProtocol.value = resolveOpenAIUpstreamProtocol(extra?.openai_upstream_protocol)
    }
    openaiOAuthResponsesWebSocketV2Mode.value = resolveOpenAIWSModeFromExtra(extra, {
      modeKey: 'openai_oauth_responses_websockets_v2_mode',
      enabledKey: 'openai_oauth_responses_websockets_v2_enabled',
      fallbackEnabledKeys: ['responses_websockets_v2_enabled', 'openai_ws_enabled'],
      defaultMode: OPENAI_WS_MODE_PASSTHROUGH
    })
    openaiAPIKeyResponsesWebSocketV2Mode.value = resolveOpenAIWSModeFromExtra(extra, {
      modeKey: 'openai_apikey_responses_websockets_v2_mode',
      enabledKey: 'openai_apikey_responses_websockets_v2_enabled',
      fallbackEnabledKeys: ['responses_websockets_v2_enabled', 'openai_ws_enabled'],
      defaultMode: OPENAI_WS_MODE_PASSTHROUGH
    })
    if (newAccount.type === 'oauth') {
      codexCLIOnlyEnabled.value = extra?.codex_cli_only === true
      codexTLSFingerprintEnabled.value = newAccount.enable_tls_fingerprint === true
      const rawMode = String(newAccount.openai_codex_installation_id_mode || extra?.openai_codex_installation_id_mode || 'passthrough').trim().toLowerCase()
      codexInstallationIDMode.value = rawMode === 'platform' || rawMode === 'device' ? rawMode : 'passthrough'
      const rawUAMode = String(newAccount.openai_codex_ua_mode || extra?.openai_codex_ua_mode || '').trim().toLowerCase()
      const rawUAPreset = String(newAccount.openai_codex_ua_fixed_preset || extra?.openai_codex_ua_fixed_preset || '').trim().toLowerCase()
      if (rawUAMode === 'fixed' && (rawUAPreset === 'linux' || rawUAPreset === 'windows' || rawUAPreset === 'macos')) {
        codexUAMode.value = 'fixed'
        codexUAFixedPreset.value = rawUAPreset
      } else if (rawUAMode === 'normalize' || (!rawUAMode && extra?.openai_codex_ua_normalize_enabled === true)) {
        codexUAMode.value = 'normalize'
        codexUAFixedPreset.value = 'linux'
      } else {
        codexUAMode.value = 'off'
        codexUAFixedPreset.value = 'linux'
      }
    }
  }
  if (newAccount.platform === 'anthropic' && newAccount.type === 'apikey') {
    anthropicPassthroughEnabled.value = extra?.anthropic_passthrough === true
    marketPlatformRelayEnabled.value = extra?.market_platform_relay === true
  }

  // Load quota limit for apikey/bedrock accounts (bedrock quota is also loaded in its own branch above)
  if (newAccount.type === 'apikey' || newAccount.type === 'bedrock') {
    const quotaVal = extra?.quota_limit as number | undefined
    editQuotaLimit.value = (quotaVal && quotaVal > 0) ? quotaVal : null
    const dailyVal = extra?.quota_daily_limit as number | undefined
    editQuotaDailyLimit.value = (dailyVal && dailyVal > 0) ? dailyVal : null
    const weeklyVal = extra?.quota_weekly_limit as number | undefined
    editQuotaWeeklyLimit.value = (weeklyVal && weeklyVal > 0) ? weeklyVal : null
    // Load quota reset mode config
    editDailyResetMode.value = (extra?.quota_daily_reset_mode as 'rolling' | 'fixed') || null
    editDailyResetHour.value = (extra?.quota_daily_reset_hour as number) ?? null
    editWeeklyResetMode.value = (extra?.quota_weekly_reset_mode as 'rolling' | 'fixed') || null
    editWeeklyResetDay.value = (extra?.quota_weekly_reset_day as number) ?? null
    editWeeklyResetHour.value = (extra?.quota_weekly_reset_hour as number) ?? null
    editResetTimezone.value = (extra?.quota_reset_timezone as string) || null
  } else {
    editQuotaLimit.value = null
    editQuotaDailyLimit.value = null
    editQuotaWeeklyLimit.value = null
    editDailyResetMode.value = null
    editDailyResetHour.value = null
    editWeeklyResetMode.value = null
    editWeeklyResetDay.value = null
    editWeeklyResetHour.value = null
    editResetTimezone.value = null
  }

  // Load quota control settings (Anthropic OAuth/SetupToken only)
  loadQuotaControlSettings(newAccount)

  loadTempUnschedRules(credentials)

  // Initialize API Key fields for apikey type
  if (newAccount.type === 'apikey' && newAccount.credentials) {
    const credentials = newAccount.credentials as Record<string, unknown>
    const platformDefaultUrl =
      newAccount.platform === 'openai'
        ? 'https://api.openai.com'
        : 'https://api.anthropic.com'
    editBaseUrl.value = (credentials.base_url as string) || platformDefaultUrl

    // Load model mappings and detect mode
    const existingMappings = credentials.model_mapping as Record<string, string> | undefined
    if (existingMappings && typeof existingMappings === 'object') {
      const entries = Object.entries(existingMappings)

      // Detect if this is whitelist mode (all from === to) or mapping mode
      const isWhitelistMode = entries.length > 0 && entries.every(([from, to]) => from === to)

      if (isWhitelistMode) {
        // Whitelist mode: populate allowedModels
        modelRestrictionMode.value = 'whitelist'
        allowedModels.value = entries.map(([from]) => from)
        modelMappings.value = []
      } else {
        // Mapping mode: populate modelMappings
        modelRestrictionMode.value = 'mapping'
        modelMappings.value = entries.map(([from, to]) => ({ from, to }))
        allowedModels.value = []
      }
    } else {
      // No mappings: default to whitelist mode with empty selection (allow all)
      modelRestrictionMode.value = 'whitelist'
      modelMappings.value = []
      allowedModels.value = []
    }

    // Load pool mode
    poolModeEnabled.value = credentials.pool_mode === true
    poolModeRetryCount.value = normalizePoolModeRetryCount(
      Number(credentials.pool_mode_retry_count ?? DEFAULT_POOL_MODE_RETRY_COUNT)
    )

    // Load custom error codes
    customErrorCodesEnabled.value = credentials.custom_error_codes_enabled === true
    const existingErrorCodes = credentials.custom_error_codes as number[] | undefined
    if (existingErrorCodes && Array.isArray(existingErrorCodes)) {
      selectedErrorCodes.value = [...existingErrorCodes]
    } else {
      selectedErrorCodes.value = []
    }
  } else if (newAccount.type === 'bedrock' && newAccount.credentials) {
    const bedrockCreds = newAccount.credentials as Record<string, unknown>
    const authMode = (bedrockCreds.auth_mode as string) || 'sigv4'
    editBedrockRegion.value = (bedrockCreds.aws_region as string) || ''
    editBedrockForceGlobal.value = (bedrockCreds.aws_force_global as string) === 'true'

    if (authMode === 'apikey') {
      editBedrockApiKeyValue.value = ''
    } else {
      editBedrockAccessKeyId.value = (bedrockCreds.aws_access_key_id as string) || ''
      editBedrockSecretAccessKey.value = ''
      editBedrockSessionToken.value = ''
    }

    // Load pool mode for bedrock
    poolModeEnabled.value = bedrockCreds.pool_mode === true
    const retryCount = bedrockCreds.pool_mode_retry_count
    poolModeRetryCount.value = (typeof retryCount === 'number' && retryCount >= 0) ? retryCount : DEFAULT_POOL_MODE_RETRY_COUNT

    // Load quota limits for bedrock
    const bedrockExtra = (newAccount.extra as Record<string, unknown>) || {}
    editQuotaLimit.value = typeof bedrockExtra.quota_limit === 'number' ? bedrockExtra.quota_limit : null
    editQuotaDailyLimit.value = typeof bedrockExtra.quota_daily_limit === 'number' ? bedrockExtra.quota_daily_limit : null
    editQuotaWeeklyLimit.value = typeof bedrockExtra.quota_weekly_limit === 'number' ? bedrockExtra.quota_weekly_limit : null

    // Load model mappings for bedrock
    const existingMappings = bedrockCreds.model_mapping as Record<string, string> | undefined
    if (existingMappings && typeof existingMappings === 'object') {
      const entries = Object.entries(existingMappings)
      const isWhitelistMode = entries.length > 0 && entries.every(([from, to]) => from === to)
      if (isWhitelistMode) {
        modelRestrictionMode.value = 'whitelist'
        allowedModels.value = entries.map(([from]) => from)
        modelMappings.value = []
      } else {
        modelRestrictionMode.value = 'mapping'
        modelMappings.value = entries.map(([from, to]) => ({ from, to }))
        allowedModels.value = []
      }
    } else {
      modelRestrictionMode.value = 'whitelist'
      modelMappings.value = []
      allowedModels.value = []
    }
  } else if (newAccount.type === 'upstream' && newAccount.credentials) {
    const credentials = newAccount.credentials as Record<string, unknown>
    editBaseUrl.value = (credentials.base_url as string) || ''
  } else {
    const platformDefaultUrl =
      newAccount.platform === 'openai'
        ? 'https://api.openai.com'
        : 'https://api.anthropic.com'
    editBaseUrl.value = platformDefaultUrl

    // Load model mappings for OpenAI OAuth accounts
    if (newAccount.platform === 'openai' && newAccount.credentials) {
      const oauthCredentials = newAccount.credentials as Record<string, unknown>
      const existingMappings = oauthCredentials.model_mapping as Record<string, string> | undefined
      if (existingMappings && typeof existingMappings === 'object') {
        const entries = Object.entries(existingMappings)
        const isWhitelistMode = entries.length > 0 && entries.every(([from, to]) => from === to)
        if (isWhitelistMode) {
          modelRestrictionMode.value = 'whitelist'
          allowedModels.value = entries.map(([from]) => from)
          modelMappings.value = []
        } else {
          modelRestrictionMode.value = 'mapping'
          modelMappings.value = entries.map(([from, to]) => ({ from, to }))
          allowedModels.value = []
        }
      } else {
        modelRestrictionMode.value = 'whitelist'
        modelMappings.value = []
        allowedModels.value = []
      }
    } else {
      modelRestrictionMode.value = 'whitelist'
      modelMappings.value = []
      allowedModels.value = []
    }
    poolModeEnabled.value = false
    poolModeRetryCount.value = DEFAULT_POOL_MODE_RETRY_COUNT
    customErrorCodesEnabled.value = false
    selectedErrorCodes.value = []
  }
  editApiKey.value = ''
}

// Model mapping helpers
const addModelMapping = () => {
  modelMappings.value.push({ from: '', to: '' })
}

const removeModelMapping = (index: number) => {
  modelMappings.value.splice(index, 1)
}

const addPresetMapping = (from: string, to: string) => {
  const exists = modelMappings.value.some((m) => m.from === from)
  if (exists) {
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

function loadTempUnschedRules(credentials?: Record<string, unknown>) {
  tempUnschedEnabled.value = credentials?.temp_unschedulable_enabled === true
  const rawRules = credentials?.temp_unschedulable_rules
  if (!Array.isArray(rawRules)) {
    tempUnschedRules.value = []
    return
  }

  tempUnschedRules.value = rawRules.map((rule) => {
    const entry = rule as Record<string, unknown>
    return {
      error_code: toPositiveNumber(entry.error_code),
      keywords: formatTempUnschedKeywords(entry.keywords),
      duration_minutes: toPositiveNumber(entry.duration_minutes),
      description: typeof entry.description === 'string' ? entry.description : ''
    }
  })
}

// Load quota control settings from account (Anthropic OAuth/SetupToken only)
function loadQuotaControlSettings(account: Account) {
  // Reset all quota control state first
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
  tlsFingerprintEnabled.value = false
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
  claudeOAuthCarpoolGroupDeviceIDs.value = false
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
  singleDeviceSlots.value = []
  singleDeviceAdmissions.value = null
  pinnedBinding.value = null

  // Load account-level allowlists across every platform and account type before
  // platform-specific early returns.
  const commonAccountExtra = (account.extra as Record<string, unknown>) || {}
  carpoolUsersOnly.value = commonAccountExtra.claude_oauth_carpool_users_only === true
  carpoolUserIDs.value = [...(account.carpool_user_ids || [])]
  carpoolAPIKeys.value = [...(account.carpool_api_keys || [])]

  // Load session limit settings for OpenAI OAuth accounts as well
  if (account.platform === 'openai' && account.type === 'oauth') {
    if (account.max_sessions != null && account.max_sessions > 0) {
      sessionLimitEnabled.value = true
      maxSessions.value = account.max_sessions
      sessionIdleTimeout.value = account.session_idle_timeout_minutes ?? 15
    }
    return
  }

  // Only applies to Anthropic OAuth/SetupToken accounts
  if (account.platform !== 'anthropic' || (account.type !== 'oauth' && account.type !== 'setup-token')) {
    return
  }

  // Load from extra field (via backend DTO fields)
  if (account.window_cost_limit != null && account.window_cost_limit > 0) {
    windowCostEnabled.value = true
    windowCostLimit.value = account.window_cost_limit
    windowCostStickyReserve.value = account.window_cost_sticky_reserve ?? 10
  }

  if (account.max_sessions != null && account.max_sessions > 0) {
    sessionLimitEnabled.value = true
    maxSessions.value = account.max_sessions
    sessionIdleTimeout.value = account.session_idle_timeout_minutes ?? 5
  }

  // RPM limit
  if (account.base_rpm != null && account.base_rpm > 0) {
    rpmLimitEnabled.value = true
    baseRpm.value = account.base_rpm
    rpmStrategy.value = (account.rpm_strategy as 'tiered' | 'sticky_exempt') || 'tiered'
    rpmStickyBuffer.value = account.rpm_sticky_buffer ?? null
  }

  // UMQ mode（独立于 RPM 加载，防止编辑无 RPM 账号时丢失已有配置）
  userMsgQueueMode.value = account.user_msg_queue_mode ?? ''

  // Load TLS fingerprint setting
  if (account.enable_tls_fingerprint === true) {
    tlsFingerprintEnabled.value = true
  }

  // Load session ID masking setting
  if (account.session_id_masking_enabled === true) {
    sessionIdMaskingEnabled.value = true
  }

  // Load cache TTL override setting
  if (account.cache_ttl_override_enabled === true) {
    cacheTTLOverrideEnabled.value = true
    cacheTTLOverrideTarget.value = account.cache_ttl_override_target || '5m'
  }

  claudeOAuthMode.value = account.claude_oauth_mode === 'shared'
    ? 'shared'
    : account.claude_oauth_mode === 'pinned'
      ? 'pinned'
      : account.claude_oauth_mode === 'single_device'
        ? 'single_device'
        : 'carpool'
  const accountExtra = (account.extra as Record<string, unknown>) || {}
  claudeOAuthCarpoolDeviceLimit.value = Math.min(32, Math.max(1, account.claude_oauth_carpool_device_limit || 5))
  claudeOAuthCarpoolTrustedOnly.value = accountExtra.claude_oauth_carpool_trusted_only === true
  claudeOAuthCarpoolUnlimitedDevices.value =
    account.claude_oauth_carpool_unlimited_devices === true || accountExtra.claude_oauth_carpool_unlimited_devices === true
  claudeOAuthCarpoolAutoExpand.value =
    account.claude_oauth_carpool_auto_expand_enabled === true || accountExtra.claude_oauth_carpool_auto_expand_enabled === true
  // Absent or malformed = off (the backend reads only a JSON true).
  claudeOAuthCarpoolGroupDeviceIDs.value =
    !claudeOAuthCarpoolUnlimitedDevices.value &&
    (account.claude_oauth_carpool_group_device_ids === true || accountExtra.claude_oauth_carpool_group_device_ids === true)
  carpoolMaintenanceIntervalHours.value = Math.min(720, Math.max(1, Number(accountExtra.claude_oauth_carpool_maintenance_interval_hours) || 24))
  carpoolAdmissionsPerCycle.value = Math.min(claudeOAuthCarpoolDeviceLimit.value, Math.max(0, Number(accountExtra.claude_oauth_carpool_maintenance_admissions_per_cycle ?? accountExtra.claude_oauth_carpool_maintenance_free_slots) || 0))
  carpoolEvictIdleHours.value = normalizeCarpoolEvictIdleHours(accountExtra.claude_oauth_carpool_maintenance_evict_idle_hours)
  claudeOAuthSharedBucketCount.value = Math.min(32, Math.max(1, account.claude_oauth_shared_bucket_count || 5))
  claudeOAuthFiveHourRateLimitThresholdPercent.value =
    typeof account.claude_oauth_5h_rate_limit_threshold_percent === 'number'
      ? account.claude_oauth_5h_rate_limit_threshold_percent
      : typeof accountExtra.claude_oauth_5h_rate_limit_threshold_percent === 'number'
        ? (accountExtra.claude_oauth_5h_rate_limit_threshold_percent as number)
        : 0
  claudeOAuthFiveHourNewSessionGuardEnabled.value =
    typeof account.claude_oauth_5h_new_session_guard_enabled === 'boolean'
      ? account.claude_oauth_5h_new_session_guard_enabled
      : typeof accountExtra.claude_oauth_5h_new_session_guard_enabled === 'boolean'
        ? (accountExtra.claude_oauth_5h_new_session_guard_enabled as boolean)
        : true
  claudeOAuthFiveHourNewSessionGuardThresholdPercent.value =
    isValidFiveHourNewSessionGuardThreshold(account.claude_oauth_5h_new_session_guard_threshold_percent)
      ? account.claude_oauth_5h_new_session_guard_threshold_percent
      : isValidFiveHourNewSessionGuardThreshold(accountExtra.claude_oauth_5h_new_session_guard_threshold_percent)
        ? (accountExtra.claude_oauth_5h_new_session_guard_threshold_percent as number)
        : 80
  claudeOAuthDisableTokenRefresh.value =
    typeof account.claude_oauth_disable_token_refresh === 'boolean'
      ? account.claude_oauth_disable_token_refresh
      : typeof accountExtra.claude_oauth_disable_token_refresh === 'boolean'
        ? (accountExtra.claude_oauth_disable_token_refresh as boolean)
        : claudeOAuthMode.value === 'single_device'
  claudeOAuthTokenDisableBeforeExpiryMinutes.value =
    typeof account.claude_oauth_token_disable_before_expiry_minutes === 'number'
      ? account.claude_oauth_token_disable_before_expiry_minutes
      : typeof accountExtra.claude_oauth_token_disable_before_expiry_minutes === 'number'
        ? (accountExtra.claude_oauth_token_disable_before_expiry_minutes as number)
        : 3
  claudeOAuthFixedAccountUUID.value = typeof accountExtra.account_uuid === 'string' ? accountExtra.account_uuid : ''
  claudeOAuthFixedDeviceID.value = typeof accountExtra.claude_oauth_fixed_device_id === 'string' ? accountExtra.claude_oauth_fixed_device_id : ''
  claudeOAuthFixedHeadersText.value = typeof accountExtra.claude_oauth_fixed_headers_text === 'string'
    ? accountExtra.claude_oauth_fixed_headers_text
    : typeof accountExtra.claude_oauth_fixed_headers_saved_text === 'string' ? accountExtra.claude_oauth_fixed_headers_saved_text : ''
  claudeOAuthFixedHeadersEnabled.value = typeof accountExtra.claude_oauth_fixed_headers_enabled === 'boolean'
    ? accountExtra.claude_oauth_fixed_headers_enabled
    : false
  claudeOAuthSingleDeviceAdmissionEnabled.value = accountExtra.claude_oauth_single_device_admission_enabled === true
  claudeOAuthSingleDeviceAdmissionLimit.value = typeof accountExtra.claude_oauth_single_device_admission_limit === 'number' ? accountExtra.claude_oauth_single_device_admission_limit : 5
  claudeOAuthSingleDeviceAdmissionAutoExpand.value = accountExtra.claude_oauth_single_device_admission_auto_expand_enabled === true
  claudeOAuthSingleDeviceAdmissionTarget.value = typeof accountExtra.claude_oauth_single_device_admission_target === 'number' ? accountExtra.claude_oauth_single_device_admission_target : 16
}

const formatClaudeOAuthTimestamp = (value?: number | null) => {
  if (!value) return '—'
  return new Date(value * 1000).toLocaleString()
}

const shortClaudeOAuthValue = (value?: string | null) => {
  const text = (value || '').trim()
  if (text.length <= 18) return text || '—'
  return `${text.slice(0, 8)}...${text.slice(-8)}`
}

const loadClaudeCarpoolDevices = async () => {
  if (!props.account || !props.show) return
  if (props.account.platform !== 'anthropic' || (props.account.type !== 'oauth' && props.account.type !== 'setup-token')) {
    carpoolDevicesOverview.value = null
    return
  }
  if (claudeOAuthMode.value !== 'carpool') {
    carpoolDevicesOverview.value = null
    return
  }
  if (claudeOAuthCarpoolUnlimitedDevices.value) {
    carpoolDevicesOverview.value = null
    return
  }
  carpoolDevicesLoading.value = true
  try {
    carpoolDevicesOverview.value = await adminAPI.accounts.listClaudeCarpoolDevices(props.account.id)
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to load carpool devices')
  } finally {
    carpoolDevicesLoading.value = false
  }
}

const handleDeleteCarpoolDevice = async (deviceKey: string) => {
  if (!props.account) return
  deletingCarpoolDeviceKey.value = deviceKey
  try {
    await adminAPI.accounts.deleteClaudeCarpoolDevice(props.account.id, deviceKey)
    await loadClaudeCarpoolDevices()
    appStore.showSuccess('Carpool device deleted')
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to delete carpool device')
  } finally {
    deletingCarpoolDeviceKey.value = null
  }
}

const loadClaudeSharedBuckets = async () => {
  if (!props.account || !props.show) return
  if (props.account.platform !== 'anthropic' || (props.account.type !== 'oauth' && props.account.type !== 'setup-token')) {
    sharedBuckets.value = []
    return
  }
  if (claudeOAuthMode.value !== 'shared') {
    sharedBuckets.value = []
    return
  }
  sharedBucketsLoading.value = true
  try {
    sharedBuckets.value = await adminAPI.accounts.listClaudeSharedBuckets(props.account.id)
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to load shared buckets')
  } finally {
    sharedBucketsLoading.value = false
  }
}

const loadClaudeSingleDeviceSlots = async () => {
  if (!props.account || !props.show) return
  if (props.account.platform !== 'anthropic' || (props.account.type !== 'oauth' && props.account.type !== 'setup-token')) {
    singleDeviceSlots.value = []
    return
  }
  if (claudeOAuthMode.value !== 'single_device') {
    singleDeviceSlots.value = []
    return
  }
  singleDeviceSlotsLoading.value = true
  try {
    singleDeviceSlots.value = await adminAPI.accounts.listClaudeSingleDeviceSlots(props.account.id)
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to load single_device slots')
  } finally {
    singleDeviceSlotsLoading.value = false
  }
}

const loadSingleDeviceAdmissions = async () => {
  if (!props.account || !props.show || claudeOAuthMode.value !== 'single_device' || !claudeOAuthSingleDeviceAdmissionEnabled.value) {
    singleDeviceAdmissions.value = null
    return
  }
  singleDeviceAdmissionsLoading.value = true
  try {
    singleDeviceAdmissions.value = await adminAPI.accounts.listClaudeSingleDeviceAdmissions(props.account.id)
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to load incoming devices')
  } finally {
    singleDeviceAdmissionsLoading.value = false
  }
}

const handleDeleteSingleDeviceAdmission = async (deviceKey: string) => {
  if (!props.account) return
  try {
    await adminAPI.accounts.deleteClaudeSingleDeviceAdmission(props.account.id, deviceKey)
    await loadSingleDeviceAdmissions()
    appStore.showSuccess('Incoming device deleted')
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to delete incoming device')
  }
}

const handleDeleteSharedBucket = async (bucket: number) => {
  if (!props.account) return
  deletingSharedBucket.value = bucket
  try {
    await adminAPI.accounts.deleteClaudeSharedBucket(props.account.id, bucket)
    await loadClaudeSharedBuckets()
    appStore.showSuccess('Shared bucket deleted')
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to delete shared bucket')
  } finally {
    deletingSharedBucket.value = null
  }
}

const loadClaudePinnedBinding = async () => {
  if (!props.account || !props.show) return
  if (props.account.platform !== 'anthropic' || (props.account.type !== 'oauth' && props.account.type !== 'setup-token')) {
    pinnedBinding.value = null
    return
  }
  if (claudeOAuthMode.value !== 'pinned') {
    pinnedBinding.value = null
    return
  }
  pinnedBindingLoading.value = true
  try {
    pinnedBinding.value = await adminAPI.accounts.getClaudePinnedBinding(props.account.id)
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to load pinned binding')
  } finally {
    pinnedBindingLoading.value = false
  }
}

const handleDeletePinnedBinding = async () => {
  if (!props.account) return
  deletingPinnedBinding.value = true
  try {
    await adminAPI.accounts.deleteClaudePinnedBinding(props.account.id)
    await loadClaudePinnedBinding()
    appStore.showSuccess('Pinned binding deleted')
  } catch (error: any) {
    appStore.showError(error?.message || 'Failed to delete pinned binding')
  } finally {
    deletingPinnedBinding.value = false
  }
}

const refreshClaudeOAuthModeState = async () => {
  if (claudeOAuthMode.value === 'shared') {
    carpoolDevicesOverview.value = null
    singleDeviceSlots.value = []
    pinnedBinding.value = null
    await loadClaudeSharedBuckets()
    return
  }
  if (claudeOAuthMode.value === 'pinned') {
    carpoolDevicesOverview.value = null
    sharedBuckets.value = []
    singleDeviceSlots.value = []
    await loadClaudePinnedBinding()
    return
  }
  if (claudeOAuthMode.value === 'single_device') {
    carpoolDevicesOverview.value = null
    sharedBuckets.value = []
    pinnedBinding.value = null
    await loadClaudeSingleDeviceSlots()
    await loadSingleDeviceAdmissions()
    return
  }
  sharedBuckets.value = []
  singleDeviceSlots.value = []
  pinnedBinding.value = null
  await loadClaudeCarpoolDevices()
}

watch(
  [() => props.show, () => props.account],
  ([show, newAccount], [wasShow, previousAccount]) => {
    if (!show || !newAccount) {
      carpoolDevicesOverview.value = null
      sharedBuckets.value = []
      denyLists.reset()
      return
    }
    if (!wasShow || newAccount !== previousAccount) {
      syncFormFromAccount(newAccount)
      void refreshClaudeOAuthModeState()
    }
    // Re-read only when another account is opened (a refreshed copy of the
    // same account must not discard the admin's unsaved list edits).
    if (!wasShow || newAccount.id !== previousAccount?.id) {
      void denyLists.load(newAccount.id)
    }
  },
  { immediate: true }
)

watch(
  [() => props.show, claudeOAuthMode, claudeOAuthCarpoolUnlimitedDevices],
  ([show]) => {
    if (!show) return
    void refreshClaudeOAuthModeState()
  }
)

function formatTempUnschedKeywords(value: unknown) {
  if (Array.isArray(value)) {
    return value
      .filter((item): item is string => typeof item === 'string')
      .map((item) => item.trim())
      .filter((item) => item.length > 0)
      .join(', ')
  }
  if (typeof value === 'string') {
    return value
  }
  return ''
}

const splitTempUnschedKeywords = (value: string) => {
  return value
    .split(/[,;]/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
}

function toPositiveNumber(value: unknown) {
  const num = Number(value)
  if (!Number.isFinite(num) || num <= 0) {
    return null
  }
  return Math.trunc(num)
}

const formatDateTimeLocal = formatDateTimeLocalInput
const parseDateTimeLocal = parseDateTimeLocalInput

// Methods
const handleClose = () => {
  emit('close')
}

const submitUpdateAccount = async (accountID: number, updatePayload: Record<string, unknown>, ownerPlan: HostedOwnerOffer | null = null) => {
  submitting.value = true
  try {
    const updatedAccount = await adminAPI.accounts.update(accountID, updatePayload)
    appStore.showSuccess(t('admin.accounts.accountUpdated'))
    if (updatedAccount?.cache_invalidation_incomplete) {
      appStore.showWarning(t('admin.accounts.denyLists.cacheInvalidationIncomplete'), 10000)
    }
    emit('updated', updatedAccount)
    if (ownerPlan && ((updatePayload.group_ids as number[] | undefined) ?? []).includes(ownerPlan.groupId)) {
      const { groupId, groupName, ownerUserId, ownerEmail } = ownerPlan
      emit('owner-assign', { groupId, groupName, ownerUserId, ownerEmail, accounts: [{ id: accountID, name: updatedAccount?.name || String(updatePayload.name ?? '') }] })
    }
    handleClose()
  } catch (error: any) {
    if (extractErrorReason(error) === 'PLATFORM_RETIRED') {
      forceAntigravityPlatformDisabled()
    } else if (isGrok.value && extractErrorReason(error) === 'PLATFORM_UNSUPPORTED') {
      forceGrokPlatformDisabled()
    }
    appStore.showError(error.message || t('admin.accounts.failedToUpdate'))
    emit('save-failed', accountID)
    if (extractErrorReason(error) === 'PLATFORM_RETIRED' || (isGrok.value && extractErrorReason(error) === 'PLATFORM_UNSUPPORTED')) {
      handleClose()
    }
  } finally {
    submitting.value = false
  }
}

const handleSubmit = async () => {
  if (!props.account) return
  const accountID = props.account.id

  if (form.status !== 'active' && form.status !== 'inactive' && form.status !== 'error') {
    appStore.showError(t('admin.accounts.pleaseSelectStatus'))
    return
  }

  // Antigravity & Grok accounts: never send credentials, type, or extra; omit unchanged group_ids;
  // skip hosted-owner prompt and guard manageability.
  if (isAntigravity.value || isGrok.value) {
    if (isAntigravity.value && !isAntigravityAccountManageable(props.account)) return
    if (isGrok.value && !isGrokAccountManageable(props.account)) return
    const groupIdsChanged = !sameGroupIdSet(form.group_ids, originalGroupIds.value)
    if (groupIdsChanged && props.groupsLoadState !== 'loaded') {
      appStore.showError(
        isGrok.value
          ? t('admin.accounts.grok.groupsLoadRequired')
          : t('admin.accounts.antigravity.groupsLoadRequired')
      )
      return
    }
    const lf = form.load_factor
    const managedPayload: Record<string, unknown> = {
      name: form.name,
      notes: form.notes,
      proxy_id: form.proxy_id === null ? 0 : form.proxy_id,
      concurrency: form.concurrency,
      load_factor: lf == null || Number.isNaN(lf) || lf <= 0 ? 0 : lf,
      priority: form.priority,
      rate_multiplier: form.rate_multiplier,
      status: form.status,
      expires_at: form.expires_at === null ? 0 : form.expires_at,
      auto_pause_on_expired: autoPauseOnExpired.value
    }
    if (groupIdsChanged) {
      managedPayload.group_ids = [...form.group_ids]
    }
    const hadAllowlist = ((props.account.extra as Record<string, unknown>) || {}).claude_oauth_carpool_users_only === true
    const allowlistChanged =
      Boolean(carpoolUsersOnly.value) !== hadAllowlist ||
      carpoolUsersOnly.value ||
      (props.account.carpool_user_ids?.length ?? 0) > 0 ||
      (props.account.carpool_api_keys?.length ?? 0) > 0 ||
      carpoolUserIDs.value.length > 0 ||
      carpoolAPIKeys.value.length > 0
    if (allowlistChanged) {
      managedPayload.carpool_users_only = Boolean(carpoolUsersOnly.value)
      managedPayload.carpool_user_ids = carpoolUserIDs.value
      managedPayload.carpool_api_key_ids = carpoolAPIKeys.value.map(k => k.id)
    }
    Object.assign(managedPayload, denyLists.payload())
    await submitUpdateAccount(accountID, managedPayload, null)
    return
  }

  const updatePayload: Record<string, unknown> = { ...form }
  try {
    // 后端期望 proxy_id: 0 表示清除代理，而不是 null
    if (updatePayload.proxy_id === null) {
      updatePayload.proxy_id = 0
    }
    if (form.expires_at === null) {
      updatePayload.expires_at = 0
    }
    // load_factor: 空值/NaN/0/负数 时发送 0（后端约定 <= 0 = 清除）
    const lf = form.load_factor
    if (lf == null || Number.isNaN(lf) || lf <= 0) {
      updatePayload.load_factor = 0
    }
    updatePayload.auto_pause_on_expired = autoPauseOnExpired.value

    // For apikey type, handle credentials update
    if (props.account.type === 'apikey') {
      const currentCredentials = (props.account.credentials as Record<string, unknown>) || {}
      const newBaseUrl = editBaseUrl.value.trim() || defaultBaseUrl.value
      if (
        isOpenAINativeRelay.value &&
        (!editBaseUrl.value.trim() || /^https?:\/\/api\.openai\.com(?:\/|$)/i.test(newBaseUrl))
      ) {
        appStore.showError(t('admin.accounts.openai.nativeRelayBaseUrlRequired'))
        return
      }
      // OpenAI 透传哲学：账号级模型映射 UI 已下线，对 OpenAI 账号始终跳过 model_mapping 编辑（保留旧值兜底）。
      const shouldApplyModelMapping = props.account.platform !== 'openai'

      // Always update credentials for apikey type to handle model mapping changes
      const newCredentials: Record<string, unknown> = {
        ...currentCredentials,
        base_url: newBaseUrl
      }

      // Handle API key
      if (editApiKey.value.trim()) {
        // User provided a new API key
        newCredentials.api_key = editApiKey.value.trim()
      } else if (currentCredentials.api_key) {
        // Preserve existing api_key
        newCredentials.api_key = currentCredentials.api_key
      } else {
        appStore.showError(t('admin.accounts.apiKeyIsRequired'))
        return
      }

      // Add model mapping if configured (skipped for OpenAI accounts under transparent passthrough)
      if (shouldApplyModelMapping) {
        const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
        if (modelMapping) {
          newCredentials.model_mapping = modelMapping
        } else {
          delete newCredentials.model_mapping
        }
      } else if (currentCredentials.model_mapping) {
        newCredentials.model_mapping = currentCredentials.model_mapping
      }

      // Add pool mode if enabled
      if (!isOpenAINativeRelay.value && poolModeEnabled.value) {
        newCredentials.pool_mode = true
        newCredentials.pool_mode_retry_count = normalizePoolModeRetryCount(poolModeRetryCount.value)
      } else {
        delete newCredentials.pool_mode
        delete newCredentials.pool_mode_retry_count
      }

      // Add custom error codes if enabled
      if (!isOpenAINativeRelay.value && customErrorCodesEnabled.value) {
        newCredentials.custom_error_codes_enabled = true
        newCredentials.custom_error_codes = [...selectedErrorCodes.value]
      } else {
        delete newCredentials.custom_error_codes_enabled
        delete newCredentials.custom_error_codes
      }

      // Add intercept warmup requests setting
      applyInterceptWarmup(newCredentials, interceptWarmupRequests.value, 'edit')
      if (!applyTempUnschedConfig(newCredentials)) {
        return
      }

      updatePayload.credentials = newCredentials
    } else if (props.account.type === 'upstream') {
      const currentCredentials = (props.account.credentials as Record<string, unknown>) || {}
      const newCredentials: Record<string, unknown> = { ...currentCredentials }

      newCredentials.base_url = editBaseUrl.value.trim()

      if (editApiKey.value.trim()) {
        newCredentials.api_key = editApiKey.value.trim()
      }

      // Add intercept warmup requests setting
      applyInterceptWarmup(newCredentials, interceptWarmupRequests.value, 'edit')

      if (!applyTempUnschedConfig(newCredentials)) {
        return
      }

      updatePayload.credentials = newCredentials
    } else if (props.account.type === 'bedrock') {
      const currentCredentials = (props.account.credentials as Record<string, unknown>) || {}
      const newCredentials: Record<string, unknown> = { ...currentCredentials }

      newCredentials.aws_region = editBedrockRegion.value.trim()
      if (editBedrockForceGlobal.value) {
        newCredentials.aws_force_global = 'true'
      } else {
        delete newCredentials.aws_force_global
      }

      if (isBedrockAPIKeyMode.value) {
        // API Key mode: only update api_key if user provided new value
        if (editBedrockApiKeyValue.value.trim()) {
          newCredentials.api_key = editBedrockApiKeyValue.value.trim()
        }
      } else {
        // SigV4 mode
        newCredentials.aws_access_key_id = editBedrockAccessKeyId.value.trim()
        if (editBedrockSecretAccessKey.value.trim()) {
          newCredentials.aws_secret_access_key = editBedrockSecretAccessKey.value.trim()
        }
        if (editBedrockSessionToken.value.trim()) {
          newCredentials.aws_session_token = editBedrockSessionToken.value.trim()
        }
      }

      // Pool mode
      if (poolModeEnabled.value) {
        newCredentials.pool_mode = true
        newCredentials.pool_mode_retry_count = normalizePoolModeRetryCount(poolModeRetryCount.value)
      } else {
        delete newCredentials.pool_mode
        delete newCredentials.pool_mode_retry_count
      }

      // Model mapping
      const modelMapping = buildModelMappingObject(modelRestrictionMode.value, allowedModels.value, modelMappings.value)
      if (modelMapping) {
        newCredentials.model_mapping = modelMapping
      } else {
        delete newCredentials.model_mapping
      }

      applyInterceptWarmup(newCredentials, interceptWarmupRequests.value, 'edit')
      if (!applyTempUnschedConfig(newCredentials)) {
        return
      }

      updatePayload.credentials = newCredentials
    } else {
      // For oauth/setup-token types, only update intercept_warmup_requests if changed
      const currentCredentials = (props.account.credentials as Record<string, unknown>) || {}
      const newCredentials: Record<string, unknown> = { ...currentCredentials }

      applyInterceptWarmup(newCredentials, interceptWarmupRequests.value, 'edit')
      if (!applyTempUnschedConfig(newCredentials)) {
        return
      }

      updatePayload.credentials = newCredentials
    }

    // OpenAI OAuth: persist model mapping to credentials
    // OpenAI OAuth 账号级模型映射 UI 已下线；此分支只为保留旧账号 credentials.model_mapping 的兼容值，不再写入。

    // For Anthropic OAuth/SetupToken accounts, handle quota control settings in extra
    if (props.account.platform === 'anthropic' && (props.account.type === 'oauth' || props.account.type === 'setup-token')) {
      const currentExtra = (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }

      // Window cost limit settings
      if (windowCostEnabled.value && windowCostLimit.value != null && windowCostLimit.value > 0) {
        newExtra.window_cost_limit = windowCostLimit.value
        newExtra.window_cost_sticky_reserve = windowCostStickyReserve.value ?? 10
      } else {
        delete newExtra.window_cost_limit
        delete newExtra.window_cost_sticky_reserve
      }

      // Session limit settings
      if (sessionLimitEnabled.value && maxSessions.value != null && maxSessions.value > 0) {
        newExtra.max_sessions = maxSessions.value
        newExtra.session_idle_timeout_minutes = sessionIdleTimeout.value ?? 5
      } else {
        delete newExtra.max_sessions
        delete newExtra.session_idle_timeout_minutes
      }

      // RPM limit settings
      if (rpmLimitEnabled.value) {
        const DEFAULT_BASE_RPM = 15
        newExtra.base_rpm = (baseRpm.value != null && baseRpm.value > 0)
          ? baseRpm.value
          : DEFAULT_BASE_RPM
        newExtra.rpm_strategy = rpmStrategy.value
        if (rpmStickyBuffer.value != null && rpmStickyBuffer.value > 0) {
          newExtra.rpm_sticky_buffer = rpmStickyBuffer.value
        } else {
          delete newExtra.rpm_sticky_buffer
        }
      } else {
        delete newExtra.base_rpm
        delete newExtra.rpm_strategy
        delete newExtra.rpm_sticky_buffer
      }

      // UMQ mode（独立于 RPM 保存）
      if (userMsgQueueMode.value) {
        newExtra.user_msg_queue_mode = userMsgQueueMode.value
      } else {
        delete newExtra.user_msg_queue_mode
      }
      delete newExtra.user_msg_queue_enabled  // 清理旧字段

      // TLS fingerprint setting
      newExtra.enable_tls_fingerprint = tlsFingerprintEnabled.value

      // Session ID masking setting
      if (sessionIdMaskingEnabled.value) {
        newExtra.session_id_masking_enabled = true
      } else {
        delete newExtra.session_id_masking_enabled
      }

      // Cache TTL override setting
      if (cacheTTLOverrideEnabled.value) {
        newExtra.cache_ttl_override_enabled = true
        newExtra.cache_ttl_override_target = cacheTTLOverrideTarget.value
      } else {
        delete newExtra.cache_ttl_override_enabled
        delete newExtra.cache_ttl_override_target
      }

      newExtra.claude_oauth_mode = claudeOAuthMode.value
      if (claudeOAuthFiveHourRateLimitThresholdPercent.value != null && claudeOAuthFiveHourRateLimitThresholdPercent.value > 0) {
        newExtra.claude_oauth_5h_rate_limit_threshold_percent = Math.min(100, Math.max(0, claudeOAuthFiveHourRateLimitThresholdPercent.value))
      } else {
        delete newExtra.claude_oauth_5h_rate_limit_threshold_percent
      }
      if (
        claudeOAuthFiveHourNewSessionGuardEnabled.value &&
        !isValidFiveHourNewSessionGuardThreshold(claudeOAuthFiveHourNewSessionGuardThresholdPercent.value)
      ) {
        appStore.showError(t('admin.accounts.quotaControl.fiveHourNewSessionGuard.invalidThreshold'))
        return
      }
      if (clientOSRoutingMode.value !== 'off' && clientOSRoutingTargets.value.length === 0) {
        appStore.showError(t('admin.accounts.clientOSRouting.targetsRequired'))
        return
      }
      if (clientOSRoutingMode.value !== 'off') {
        newExtra.client_os_routing_mode = clientOSRoutingMode.value
        newExtra.client_os_routing_targets = [...clientOSRoutingTargets.value]
      } else {
        delete newExtra.client_os_routing_mode
        delete newExtra.client_os_routing_targets
      }
      newExtra.claude_oauth_5h_new_session_guard_enabled = Boolean(claudeOAuthFiveHourNewSessionGuardEnabled.value)
      if (isValidFiveHourNewSessionGuardThreshold(claudeOAuthFiveHourNewSessionGuardThresholdPercent.value)) {
        newExtra.claude_oauth_5h_new_session_guard_threshold_percent = claudeOAuthFiveHourNewSessionGuardThresholdPercent.value
      } else {
        delete newExtra.claude_oauth_5h_new_session_guard_threshold_percent
      }
      delete newExtra.claude_oauth_carpool_group_device_ids
      if (claudeOAuthMode.value === 'carpool' && !claudeOAuthCarpoolUnlimitedDevices.value && claudeOAuthCarpoolGroupDeviceIDs.value) {
        newExtra.claude_oauth_carpool_group_device_ids = true
      }
      delete newExtra.claude_oauth_carpool_trusted_only
      if (claudeOAuthMode.value === 'carpool' && claudeOAuthCarpoolTrustedOnly.value) {
        newExtra.claude_oauth_carpool_trusted_only = true
      }
      delete newExtra.claude_oauth_quota_disable_threshold_percent
      if (claudeOAuthMode.value === 'shared') {
        newExtra.claude_oauth_shared_bucket_count = Math.min(32, Math.max(1, claudeOAuthSharedBucketCount.value || 5))
        delete newExtra.claude_oauth_carpool_device_limit
        delete newExtra.claude_oauth_carpool_unlimited_devices
        delete newExtra.claude_oauth_carpool_auto_expand_enabled
        delete newExtra.claude_oauth_carpool_auto_maintenance_target
        delete newExtra.claude_oauth_carpool_maintenance_free_slots
        delete newExtra.claude_oauth_disable_token_refresh
        delete newExtra.claude_oauth_token_disable_before_expiry_minutes
        delete newExtra.claude_oauth_fixed_device_id
        delete newExtra.claude_oauth_fixed_headers_text
        delete newExtra.claude_oauth_fixed_headers_saved_text
      } else if (claudeOAuthMode.value === 'carpool') {
        newExtra.claude_oauth_carpool_device_limit = Math.min(32, Math.max(1, claudeOAuthCarpoolDeviceLimit.value || 5))
        newExtra.claude_oauth_carpool_maintenance_interval_hours = Math.min(720, Math.max(1, Math.trunc(carpoolMaintenanceIntervalHours.value || 24)))
        newExtra.claude_oauth_carpool_maintenance_admissions_per_cycle = Math.min(claudeOAuthCarpoolDeviceLimit.value, Math.max(0, Math.trunc(carpoolAdmissionsPerCycle.value || 0)))
        newExtra.claude_oauth_carpool_maintenance_evict_idle_hours = normalizeCarpoolEvictIdleHours(carpoolEvictIdleHours.value)
        delete newExtra.claude_oauth_carpool_auto_maintenance_target
        delete newExtra.claude_oauth_carpool_maintenance_free_slots
        if (claudeOAuthCarpoolUnlimitedDevices.value) {
          newExtra.claude_oauth_carpool_unlimited_devices = true
          delete newExtra.claude_oauth_carpool_auto_expand_enabled
        } else {
          delete newExtra.claude_oauth_carpool_unlimited_devices
          if (claudeOAuthCarpoolAutoExpand.value) {
            newExtra.claude_oauth_carpool_auto_expand_enabled = true
          } else {
            delete newExtra.claude_oauth_carpool_auto_expand_enabled
          }
        }
        delete newExtra.claude_oauth_shared_bucket_count
        delete newExtra.claude_oauth_disable_token_refresh
        delete newExtra.claude_oauth_token_disable_before_expiry_minutes
        delete newExtra.claude_oauth_fixed_device_id
        delete newExtra.claude_oauth_fixed_headers_text
        delete newExtra.claude_oauth_fixed_headers_saved_text
      } else if (claudeOAuthMode.value === 'single_device') {
        newExtra.claude_oauth_disable_token_refresh = claudeOAuthDisableTokenRefresh.value
        if (claudeOAuthDisableTokenRefresh.value) {
          newExtra.claude_oauth_token_disable_before_expiry_minutes = claudeOAuthTokenDisableBeforeExpiryMinutes.value ?? 3
        } else {
          delete newExtra.claude_oauth_token_disable_before_expiry_minutes
        }
        if (props.account?.type === 'setup-token') {
          delete newExtra.account_uuid
        } else {
          const fixedAccountUUID = claudeOAuthFixedAccountUUID.value.trim()
          if (!fixedAccountUUID) {
            appStore.showError('single_device requires Fixed Account UUID')
            return
          }
          newExtra.account_uuid = fixedAccountUUID
        }
        newExtra.claude_oauth_fixed_device_id = claudeOAuthFixedDeviceID.value.trim()
        newExtra.claude_oauth_fixed_headers_enabled = claudeOAuthFixedHeadersEnabled.value
        newExtra.claude_oauth_single_device_admission_enabled = claudeOAuthSingleDeviceAdmissionEnabled.value
        newExtra.claude_oauth_single_device_admission_limit = Math.min(32, Math.max(1, claudeOAuthSingleDeviceAdmissionLimit.value || 5))
        newExtra.claude_oauth_single_device_admission_target = Math.min(32, Math.max(1, claudeOAuthSingleDeviceAdmissionTarget.value || 16))
        newExtra.claude_oauth_single_device_admission_auto_expand_enabled = claudeOAuthSingleDeviceAdmissionEnabled.value && claudeOAuthSingleDeviceAdmissionAutoExpand.value
        delete newExtra.claude_oauth_fixed_headers_text
        delete newExtra.claude_oauth_fixed_headers_saved_text
        if (claudeOAuthFixedHeadersText.value.trim()) {
          if (claudeOAuthFixedHeadersEnabled.value) {
            newExtra.claude_oauth_fixed_headers_text = claudeOAuthFixedHeadersText.value.trim()
          } else {
            newExtra.claude_oauth_fixed_headers_saved_text = claudeOAuthFixedHeadersText.value.trim()
          }
        }
        delete newExtra.claude_oauth_carpool_device_limit
        delete newExtra.claude_oauth_carpool_unlimited_devices
        delete newExtra.claude_oauth_carpool_auto_expand_enabled
        delete newExtra.claude_oauth_carpool_auto_maintenance_target
        delete newExtra.claude_oauth_carpool_maintenance_free_slots
        delete newExtra.claude_oauth_shared_bucket_count
      } else {
        delete newExtra.claude_oauth_carpool_device_limit
        delete newExtra.claude_oauth_carpool_unlimited_devices
        delete newExtra.claude_oauth_carpool_auto_expand_enabled
        delete newExtra.claude_oauth_carpool_auto_maintenance_target
        delete newExtra.claude_oauth_carpool_maintenance_free_slots
        delete newExtra.claude_oauth_shared_bucket_count
        delete newExtra.claude_oauth_disable_token_refresh
        delete newExtra.claude_oauth_token_disable_before_expiry_minutes
        delete newExtra.claude_oauth_fixed_device_id
        delete newExtra.claude_oauth_fixed_headers_text
        delete newExtra.claude_oauth_fixed_headers_saved_text
      }

      updatePayload.extra = newExtra
    }

    // For Anthropic API Key accounts, handle passthrough mode in extra
    if (props.account.platform === 'anthropic' && props.account.type === 'apikey') {
      const currentExtra = (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }
      if (anthropicPassthroughEnabled.value) {
        newExtra.anthropic_passthrough = true
      } else {
        delete newExtra.anthropic_passthrough
      }
      if (marketPlatformRelayEnabled.value) {
        newExtra.market_platform_relay = true
      } else {
        delete newExtra.market_platform_relay
      }
      updatePayload.extra = newExtra
    }

    // For OpenAI OAuth/API Key accounts, handle passthrough mode in extra
    if (props.account.platform === 'openai' && (props.account.type === 'oauth' || props.account.type === 'apikey')) {
      const currentExtra = (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }
      const hadCodexCLIOnlyEnabled = currentExtra.codex_cli_only === true
      const hadCodexTLSFingerprintEnabled = currentExtra.enable_tls_fingerprint === true
      if (props.account.type === 'oauth') {
        newExtra.openai_oauth_responses_websockets_v2_mode = openaiOAuthResponsesWebSocketV2Mode.value
        newExtra.openai_oauth_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(openaiOAuthResponsesWebSocketV2Mode.value)
      } else if (props.account.type === 'apikey') {
        newExtra.openai_upstream_protocol = openaiUpstreamProtocol.value
        const wsMode = isOpenAINativeRelay.value ? OPENAI_WS_MODE_PASSTHROUGH : openaiAPIKeyResponsesWebSocketV2Mode.value
        newExtra.openai_apikey_responses_websockets_v2_mode = wsMode
        newExtra.openai_apikey_responses_websockets_v2_enabled = isOpenAIWSModeEnabled(wsMode)
      }
      delete newExtra.responses_websockets_v2_enabled
      delete newExtra.openai_ws_enabled
      // OpenAI 自动透传开关已下线：清除旧字段以避免后端读到悬空配置
      delete newExtra.openai_passthrough
      delete newExtra.openai_oauth_passthrough

      if (props.account.type === 'oauth') {
        if (codexCLIOnlyEnabled.value) {
          newExtra.codex_cli_only = true
        } else if (hadCodexCLIOnlyEnabled) {
          // 关闭时显式写 false，避免 extra 为空被后端忽略导致旧值无法清除
          newExtra.codex_cli_only = false
        } else {
          delete newExtra.codex_cli_only
        }
        if (codexTLSFingerprintEnabled.value) {
          newExtra.enable_tls_fingerprint = true
        } else if (hadCodexTLSFingerprintEnabled) {
          // 显式写 false，确保旧的开启值被清除
          newExtra.enable_tls_fingerprint = false
        } else {
          delete newExtra.enable_tls_fingerprint
        }
        if (codexInstallationIDMode.value !== 'passthrough') {
          newExtra.openai_codex_installation_id_mode = codexInstallationIDMode.value
        } else {
          delete newExtra.openai_codex_installation_id_mode
        }
        delete newExtra.openai_codex_ua_normalize_enabled
        if (codexUAMode.value === 'normalize') {
          newExtra.openai_codex_ua_mode = 'normalize'
          delete newExtra.openai_codex_ua_fixed_preset
        } else if (codexUAMode.value === 'fixed') {
          newExtra.openai_codex_ua_mode = 'fixed'
          newExtra.openai_codex_ua_fixed_preset = codexUAFixedPreset.value
        } else {
          delete newExtra.openai_codex_ua_mode
          delete newExtra.openai_codex_ua_fixed_preset
        }
        if (clientOSRoutingMode.value !== 'off' && clientOSRoutingTargets.value.length === 0) {
          appStore.showError(t('admin.accounts.clientOSRouting.targetsRequired'))
          return
        }
        if (clientOSRoutingMode.value !== 'off') {
          newExtra.client_os_routing_mode = clientOSRoutingMode.value
          newExtra.client_os_routing_targets = [...clientOSRoutingTargets.value]
        } else {
          delete newExtra.client_os_routing_mode
          delete newExtra.client_os_routing_targets
        }
        if (sessionLimitEnabled.value && maxSessions.value != null && maxSessions.value > 0) {
          newExtra.max_sessions = maxSessions.value
          newExtra.session_idle_timeout_minutes = sessionIdleTimeout.value ?? 15
        } else {
          delete newExtra.max_sessions
          delete newExtra.session_idle_timeout_minutes
        }
      }

      updatePayload.extra = newExtra
    }

    // For apikey/bedrock accounts, handle quota_limit in extra
    if (props.account.type === 'apikey' || props.account.type === 'bedrock') {
      const currentExtra = (updatePayload.extra as Record<string, unknown>) ||
        (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }
      if (editQuotaLimit.value != null && editQuotaLimit.value > 0) {
        newExtra.quota_limit = editQuotaLimit.value
      } else {
        delete newExtra.quota_limit
      }
      if (editQuotaDailyLimit.value != null && editQuotaDailyLimit.value > 0) {
        newExtra.quota_daily_limit = editQuotaDailyLimit.value
      } else {
        delete newExtra.quota_daily_limit
      }
      if (editQuotaWeeklyLimit.value != null && editQuotaWeeklyLimit.value > 0) {
        newExtra.quota_weekly_limit = editQuotaWeeklyLimit.value
      } else {
        delete newExtra.quota_weekly_limit
      }
      // Quota reset mode config
      if (editDailyResetMode.value === 'fixed') {
        newExtra.quota_daily_reset_mode = 'fixed'
        newExtra.quota_daily_reset_hour = editDailyResetHour.value ?? 0
      } else {
        delete newExtra.quota_daily_reset_mode
        delete newExtra.quota_daily_reset_hour
      }
      if (editWeeklyResetMode.value === 'fixed') {
        newExtra.quota_weekly_reset_mode = 'fixed'
        newExtra.quota_weekly_reset_day = editWeeklyResetDay.value ?? 1
        newExtra.quota_weekly_reset_hour = editWeeklyResetHour.value ?? 0
      } else {
        delete newExtra.quota_weekly_reset_mode
        delete newExtra.quota_weekly_reset_day
        delete newExtra.quota_weekly_reset_hour
      }
      if (editDailyResetMode.value === 'fixed' || editWeeklyResetMode.value === 'fixed') {
        newExtra.quota_reset_timezone = editResetTimezone.value || 'UTC'
      } else {
        delete newExtra.quota_reset_timezone
      }
      updatePayload.extra = newExtra
    }

    if (props.account.platform !== 'openai') {
      const currentExtra = (updatePayload.extra as Record<string, unknown>) ||
        (props.account.extra as Record<string, unknown>) || {}
      const newExtra: Record<string, unknown> = { ...currentExtra }
      const blockedModelPatterns = parseAccountBlockedModelPatterns(blockedModelPatternsText.value)
      if (blockedModelPatterns.length > 0) {
        newExtra.blocked_model_patterns = blockedModelPatterns
      } else {
        delete newExtra.blocked_model_patterns
      }
      updatePayload.extra = newExtra
    }

    // Decided on the final admin bindings; unchanged bindings never ask.
    const { proceed, plan } = await resolveHostedOwnerPlan({
      groupIds: form.group_ids,
      groups: props.groups,
      originalGroupIds: props.account.group_ids ?? [],
      currentOwnerUserId: props.account.owner_user_id,
      currentOwnerEmail: props.account.owner_email
    })
    if (!proceed) return

    const allowListBaseExtra = (updatePayload.extra as Record<string, unknown>) ||
      (props.account.extra as Record<string, unknown>) || {}
    updatePayload.extra = {
      ...allowListBaseExtra,
      claude_oauth_carpool_users_only: Boolean(carpoolUsersOnly.value)
    }
    updatePayload.carpool_user_ids = carpoolUserIDs.value
    updatePayload.carpool_api_key_ids = carpoolAPIKeys.value.map(k => k.id)

    Object.assign(updatePayload, denyLists.payload())

    await submitUpdateAccount(accountID, updatePayload, plan)
  } catch (error: any) {
    appStore.showError(error.message || t('admin.accounts.failedToUpdate'))
  }
}
</script>

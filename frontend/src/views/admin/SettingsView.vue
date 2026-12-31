<template>
  <AppLayout>
    <div class="mx-auto max-w-4xl space-y-6">
      <!-- Loading State -->
      <div v-if="loading" class="flex items-center justify-center py-12">
        <div class="h-8 w-8 animate-spin rounded-full border-b-2 border-primary-600"></div>
      </div>

      <!-- Settings Form -->
      <!-- Validate URLs in saveSettings so hidden tabs cannot trigger a
           browser "invalid form control is not focusable" error. -->
      <form v-else novalidate @submit.prevent="saveSettings" class="space-y-6">
        <!-- Tab Navigation -->
        <div class="sticky top-0 z-10 overflow-x-auto settings-tabs-scroll">
          <nav class="settings-tabs">
            <button
              v-for="tab in settingsTabs"
              :key="tab.key"
              type="button"
              :class="['settings-tab', activeTab === tab.key && 'settings-tab-active']"
              @click="activeTab = tab.key"
            >
              <span class="settings-tab-icon">
                <Icon :name="tab.icon" size="sm" />
              </span>
              <span>{{ t(`admin.settings.tabs.${tab.key}`) }}</span>
            </button>
          </nav>
        </div>

        <!-- The last save had no definite answer / the answer lacked settings: saving is blocked until a reload -->
        <div
          v-if="!loading && settingsSaveUnknown"
          class="flex flex-col gap-3 rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300 sm:flex-row sm:items-center sm:justify-between"
          role="alert"
          data-testid="settings-save-unknown"
        >
          <span>{{ t('admin.settings.saveUnknown') }}</span>
          <button type="button" class="btn btn-secondary btn-sm flex-shrink-0" data-testid="settings-reload-after-unknown" @click="reloadSettingsDiscardingEdits">
            {{ t('admin.settings.reload') }}
          </button>
        </div>
        <div
          v-else-if="!loading && settingsLoaded && settingsMissingKeys.length > 0"
          class="flex flex-col gap-3 rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300 sm:flex-row sm:items-center sm:justify-between"
          role="alert"
          data-testid="settings-missing-fields"
        >
          <span class="break-words">{{ t('admin.settings.missingFields', { fields: settingsMissingKeys.join(', ') }) }}</span>
          <button type="button" class="btn btn-secondary btn-sm flex-shrink-0" @click="reloadSettingsDiscardingEdits">
            {{ t('admin.settings.reload') }}
          </button>
        </div>

        <!-- Tab: Security — Admin API Key -->
        <div v-show="activeTab === 'security'" class="space-y-6">
        <!-- Admin API Key Settings -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.adminApiKey.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.adminApiKey.description') }}
            </p>
          </div>
          <div class="space-y-4 p-6">
            <!-- Security Warning -->
            <div
              class="rounded-lg border border-amber-200 bg-amber-50 p-4 dark:border-amber-800 dark:bg-amber-900/20"
            >
              <div class="flex items-start">
                <Icon
                  name="exclamationTriangle"
                  size="md"
                  class="mt-0.5 flex-shrink-0 text-amber-500"
                />
                <p class="ml-3 text-sm text-amber-700 dark:text-amber-300">
                  {{ t('admin.settings.adminApiKey.securityWarning') }}
                </p>
              </div>
            </div>

            <!-- Loading State -->
            <div v-if="adminApiKeyState === 'loading'" class="flex items-center gap-2 text-gray-500">
              <div class="h-4 w-4 animate-spin rounded-full border-b-2 border-primary-600"></div>
              {{ t('common.loading') }}
            </div>

            <!-- Status unknown (read failed / last write had no definite answer): re-read only, never create -->
            <div
              v-else-if="adminApiKeyState === 'unknown'"
              class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between"
              data-testid="admin-api-key-unknown"
            >
              <span class="text-sm text-red-600 dark:text-red-400">
                {{
                  adminApiKeyUnknownReason === 'write'
                    ? t('admin.settings.adminApiKey.outcomeUnknown')
                    : t('admin.settings.adminApiKey.statusUnknown')
                }}
              </span>
              <button
                type="button"
                @click="loadAdminApiKey"
                class="btn btn-secondary btn-sm flex-shrink-0"
                data-testid="admin-api-key-retry"
              >
                {{ t('admin.settings.adminApiKey.retry') }}
              </button>
            </div>

            <!-- No Key Configured (the server said so) -->
            <div v-else-if="adminApiKeyState === 'absent'" class="flex items-center justify-between">
              <span class="text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.adminApiKey.notConfigured') }}
              </span>
              <button
                type="button"
                @click="createAdminApiKey"
                :disabled="adminApiKeyOperating"
                class="btn btn-primary btn-sm"
                data-testid="admin-api-key-create"
              >
                <svg
                  v-if="adminApiKeyOperating"
                  class="mr-1 h-4 w-4 animate-spin"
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
                  adminApiKeyOperating
                    ? t('admin.settings.adminApiKey.creating')
                    : t('admin.settings.adminApiKey.create')
                }}
              </button>
            </div>

            <!-- Key Exists -->
            <div v-else class="space-y-4" data-testid="admin-api-key-configured">
              <div class="flex items-center justify-between">
                <div>
                  <label class="mb-1 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.adminApiKey.currentKey') }}
                  </label>
                  <code
                    class="rounded-sm bg-gray-100 px-2 py-1 font-mono text-sm text-gray-900 dark:bg-dark-700 dark:text-gray-100"
                  >
                    {{ adminApiKeyMasked }}
                  </code>
                </div>
                <div class="flex gap-2">
                  <button
                    type="button"
                    @click="regenerateAdminApiKey"
                    :disabled="adminApiKeyOperating"
                    class="btn btn-secondary btn-sm"
                    data-testid="admin-api-key-regenerate"
                  >
                    {{
                      adminApiKeyOperating
                        ? t('admin.settings.adminApiKey.regenerating')
                        : t('admin.settings.adminApiKey.regenerate')
                    }}
                  </button>
                  <button
                    type="button"
                    @click="deleteAdminApiKey"
                    :disabled="adminApiKeyOperating"
                    data-testid="admin-api-key-delete"
                    class="btn btn-secondary btn-sm text-red-600 hover:text-red-700 dark:text-red-400"
                  >
                    {{ t('admin.settings.adminApiKey.delete') }}
                  </button>
                </div>
              </div>

              <!-- Newly Generated Key Display -->
              <div
                v-if="newAdminApiKey"
                class="space-y-3 rounded-lg border border-green-200 bg-green-50 p-4 dark:border-green-800 dark:bg-green-900/20"
              >
                <p class="text-sm font-medium text-green-700 dark:text-green-300">
                  {{ t('admin.settings.adminApiKey.keyWarning') }}
                </p>
                <div class="flex items-center gap-2">
                  <code
                    class="flex-1 select-all break-all rounded-sm border border-green-300 bg-white px-3 py-2 font-mono text-sm dark:border-green-700 dark:bg-dark-800"
                  >
                    {{ newAdminApiKey }}
                  </code>
                  <button
                    type="button"
                    @click="copyNewKey"
                    class="btn btn-primary btn-sm flex-shrink-0"
                  >
                    {{ t('admin.settings.adminApiKey.copyKey') }}
                  </button>
                </div>
                <p class="text-xs text-green-600 dark:text-green-400">
                  {{ t('admin.settings.adminApiKey.usage') }}
                </p>
              </div>
            </div>
          </div>
        </div>
        </div><!-- /Tab: Security — Admin API Key -->

        <!-- Tab: Gateway -->
        <div v-show="activeTab === 'gateway'" class="space-y-6">
        <AntigravitySwitchesSettings />
        <GrokSwitchesSettings />
        <ChatGPTBillingSettings />
        <JevSettings />

        <!-- Overload Cooldown (529) Settings -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.overloadCooldown.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.overloadCooldown.description') }}
            </p>
          </div>
          <div class="space-y-5 p-6">
            <div v-if="overloadCooldownLoading" class="flex items-center gap-2 text-gray-500">
              <div class="h-4 w-4 animate-spin rounded-full border-b-2 border-primary-600"></div>
              {{ t('common.loading') }}
            </div>

            <p v-else-if="overloadCooldownSaveUnknown" class="flex flex-col gap-2 text-sm text-red-600 dark:text-red-400 sm:flex-row sm:items-center" data-testid="overload-cooldown-save-unknown">
              {{ t('admin.settings.overloadCooldown.saveUnknown') }}
              <button type="button" class="btn btn-secondary btn-sm flex-shrink-0" data-testid="overload-cooldown-reload" @click="reloadOverloadCooldownSettings">{{ t('admin.settings.reload') }}</button>
            </p>

            <p v-else-if="overloadCooldownMissingKeys.length > 0" class="flex flex-col gap-2 text-sm text-red-600 dark:text-red-400 sm:flex-row sm:items-center" data-testid="overload-cooldown-missing">
              {{ t('admin.settings.missingFields', { fields: overloadCooldownMissingKeys.join(', ') }) }}
              <button type="button" class="btn btn-secondary btn-sm flex-shrink-0" data-testid="overload-cooldown-reload" @click="reloadOverloadCooldownSettings">{{ t('admin.settings.reload') }}</button>
            </p>

            <p v-else-if="!overloadCooldownLoaded" class="flex items-center gap-2 text-sm text-red-600 dark:text-red-400" data-testid="overload-cooldown-load-failed">
              {{ t('admin.settings.notLoadedNoSave') }}
              <button type="button" class="btn btn-secondary btn-sm" @click="loadOverloadCooldownSettings">{{ t('admin.settings.reload') }}</button>
            </p>

            <template v-else>
              <div class="flex items-center justify-between">
                <div>
                  <label class="font-medium text-gray-900 dark:text-white">{{
                    t('admin.settings.overloadCooldown.enabled')
                  }}</label>
                  <p class="text-sm text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.overloadCooldown.enabledHint') }}
                  </p>
                </div>
                <Toggle v-model="overloadCooldownForm.enabled" />
              </div>

              <div
                v-if="overloadCooldownForm.enabled"
                class="space-y-4 border-t border-gray-100 pt-4 dark:border-dark-700"
              >
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.overloadCooldown.cooldownMinutes') }}
                  </label>
                  <input
                    v-model.number="overloadCooldownForm.cooldown_minutes"
                    type="number"
                    min="1"
                    max="120"
                    class="input w-32"
                  />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.overloadCooldown.cooldownMinutesHint') }}
                  </p>
                </div>
              </div>

              <div class="flex justify-end border-t border-gray-100 pt-4 dark:border-dark-700">
                <button
                  type="button"
                  @click="saveOverloadCooldownSettings"
                  :disabled="overloadCooldownSaving || !overloadCooldownLoaded || overloadCooldownLoading"
                  data-testid="overload-cooldown-save"
                  class="btn btn-primary btn-sm"
                >
                  <svg
                    v-if="overloadCooldownSaving"
                    class="mr-1 h-4 w-4 animate-spin"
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
                  {{ overloadCooldownSaving ? t('common.saving') : t('common.save') }}
                </button>
              </div>
            </template>
          </div>
        </div>

        </div><!-- /Tab: Gateway -->

        <!-- Tab: Security — Registration, Turnstile, LinuxDo -->
        <div v-show="activeTab === 'security'" class="space-y-6">
        <!-- Registration Settings -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.registration.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.registration.description') }}
            </p>
          </div>
          <div class="space-y-5 p-6">
            <!-- Enable Registration -->
            <div class="flex items-center justify-between">
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.registration.enableRegistration')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.registration.enableRegistrationHint') }}
                </p>
              </div>
              <Toggle v-model="form.registration_enabled" />
            </div>

            <!-- Email Verification -->
            <div
              class="flex items-center justify-between border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.registration.emailVerification')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.registration.emailVerificationHint') }}
                </p>
              </div>
              <Toggle v-model="form.email_verify_enabled" />
            </div>

            <!-- Email Suffix Whitelist -->
            <div class="border-t border-gray-100 pt-4 dark:border-dark-700">
              <label class="font-medium text-gray-900 dark:text-white">{{
                t('admin.settings.registration.emailSuffixWhitelist')
              }}</label>
              <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.registration.emailSuffixWhitelistHint') }}
              </p>
              <div
                class="mt-3 rounded-lg border border-gray-300 bg-white p-2 dark:border-dark-500 dark:bg-dark-700"
              >
                <div class="flex flex-wrap items-center gap-2">
                  <span
                    v-for="suffix in registrationEmailSuffixWhitelistTags"
                    :key="suffix"
                    class="inline-flex items-center gap-1 rounded-sm bg-gray-100 px-2 py-1 text-xs font-mono text-gray-700 dark:bg-dark-600 dark:text-gray-200"
                  >
                    <span class="text-gray-400 dark:text-gray-500">@</span>
                    <span>{{ suffix }}</span>
                    <button
                      type="button"
                      class="rounded-full text-gray-500 hover:bg-gray-200 hover:text-gray-700 dark:text-gray-300 dark:hover:bg-dark-500 dark:hover:text-white"
                      @click="removeRegistrationEmailSuffixWhitelistTag(suffix)"
                    >
                      <Icon name="x" size="xs" class="h-3.5 w-3.5" :stroke-width="2" />
                    </button>
                  </span>

                  <div
                    class="flex min-w-[220px] flex-1 items-center gap-1 rounded-sm border border-transparent px-2 py-1 focus-within:border-primary-300 dark:focus-within:border-primary-700"
                  >
                    <span class="font-mono text-sm text-gray-400 dark:text-gray-500">@</span>
                    <input
                      v-model="registrationEmailSuffixWhitelistDraft"
                      type="text"
                      class="w-full bg-transparent text-sm font-mono text-gray-900 outline-hidden placeholder:text-gray-400 dark:text-white dark:placeholder:text-gray-500"
                      :placeholder="t('admin.settings.registration.emailSuffixWhitelistPlaceholder')"
                      @input="handleRegistrationEmailSuffixWhitelistDraftInput"
                      @keydown="handleRegistrationEmailSuffixWhitelistDraftKeydown"
                      @blur="commitRegistrationEmailSuffixWhitelistDraft"
                      @paste="handleRegistrationEmailSuffixWhitelistPaste"
                    />
                  </div>
                </div>
              </div>
              <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.registration.emailSuffixWhitelistInputHint') }}
              </p>
            </div>

            <!-- Promo Code -->
            <div
              class="flex items-center justify-between border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.registration.promoCode')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.registration.promoCodeHint') }}
                </p>
              </div>
              <Toggle v-model="form.promo_code_enabled" />
            </div>

            <!-- Invitation Code -->
            <div
              class="flex items-center justify-between border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.registration.invitationCode')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.registration.invitationCodeHint') }}
                </p>
              </div>
              <Toggle v-model="form.invitation_code_enabled" />
            </div>
            <!-- How to get an invitation code (shown under the field on the sign-up page) -->
            <div v-if="form.invitation_code_enabled" class="border-t border-gray-100 pt-4 dark:border-dark-700">
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.registration.invitationCodeHowTo') }}
              </label>
              <textarea
                v-model="form.invitation_code_hint"
                rows="2"
                maxlength="500"
                class="input"
                :placeholder="t('admin.settings.registration.invitationCodeHowToPlaceholder')"
              ></textarea>
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.registration.invitationCodeHowToHint') }}
              </p>
            </div>
            <!-- User-generated invitation codes -->
            <div class="border-t border-gray-100 pt-4 dark:border-dark-700">
              <div class="flex items-center justify-between">
                <div>
                  <label class="font-medium text-gray-900 dark:text-white">{{
                    t('admin.settings.registration.userInvite')
                  }}</label>
                  <p class="text-sm text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.registration.userInviteHint') }}
                  </p>
                </div>
                <Toggle v-model="form.user_invite_enabled" />
              </div>
              <div v-if="form.user_invite_enabled" class="mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.registration.userInviteMaxUnused') }}
                  </label>
                  <input v-model.number="form.user_invite_max_unused" type="number" min="1" max="100" step="1" class="input" />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.registration.userInviteMaxUnusedHint') }}
                  </p>
                </div>
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.registration.userInviteMaxTotal') }}
                  </label>
                  <input v-model.number="form.user_invite_max_total" type="number" min="0" max="100000" step="1" class="input" />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.registration.userInviteMaxTotalHint') }}
                  </p>
                </div>
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.registration.userInviteMaxPerWeek') }}
                  </label>
                  <input v-model.number="form.user_invite_max_per_week" type="number" min="0" max="1000" step="1" class="input" />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.registration.userInviteMaxPerWeekHint') }}
                  </p>
                </div>
              </div>
            </div>
            <!-- Invite rewards -->
            <div class="border-t border-gray-100 pt-4 dark:border-dark-700" data-testid="invite-reward-settings">
              <div class="flex items-center justify-between">
                <div>
                  <label class="font-medium text-gray-900 dark:text-white">{{
                    t('admin.settings.registration.inviteReward')
                  }}</label>
                  <p class="text-sm text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.registration.inviteRewardHint') }}
                  </p>
                </div>
                <Toggle v-if="inviteRewardKnown" v-model="form.invite_reward_enabled" />
              </div>
              <p v-if="!inviteRewardKnown" class="mt-2 text-xs text-amber-600 dark:text-amber-400" data-testid="invite-reward-unknown">
                {{ t('admin.settings.registration.inviteRewardUnknown') }}
              </p>
              <p v-else class="mt-2 text-xs text-gray-500 dark:text-gray-400" data-testid="invite-reward-since">
                {{
                  form.invite_reward_since
                    ? t('admin.settings.registration.inviteRewardSince', { time: formatDateTime(form.invite_reward_since) })
                    : t('admin.settings.registration.inviteRewardSinceNone')
                }}
              </p>
              <div v-if="inviteRewardKnown && form.invite_reward_enabled" class="mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.registration.inviteRewardAmount') }}
                  </label>
                  <input v-model.number="form.invite_reward_amount_usd" type="number" min="0.01" max="100" step="0.01" class="input" />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.registration.inviteRewardAmountHint') }}
                  </p>
                </div>
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.registration.inviteRewardThreshold') }}
                  </label>
                  <input v-model.number="form.invite_reward_threshold_usd" type="number" min="0" max="1000" step="0.01" class="input" />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.registration.inviteRewardThresholdHint') }}
                  </p>
                </div>
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.registration.inviteRewardCap') }}
                  </label>
                  <input v-model.number="form.invite_reward_inviter_monthly_cap" type="number" min="1" max="1000" step="1" class="input" />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.registration.inviteRewardCapHint') }}
                  </p>
                </div>
              </div>
            </div>
            <!-- Password Reset - Only show when email verification is enabled -->
            <div
              v-if="form.email_verify_enabled"
              class="flex items-center justify-between border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.registration.passwordReset')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.registration.passwordResetHint') }}
                </p>
              </div>
              <Toggle v-model="form.password_reset_enabled" />
            </div>
            <!-- Frontend URL - Only show when password reset is enabled -->
            <div
              v-if="form.email_verify_enabled && form.password_reset_enabled"
              class="border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.registration.frontendUrl') }}
              </label>
              <input
                v-model="form.frontend_url"
                type="url"
                class="input"
                :placeholder="t('admin.settings.registration.frontendUrlPlaceholder')"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.registration.frontendUrlHint') }}
              </p>
            </div>

            <!-- TOTP 2FA -->
            <div
              class="flex items-center justify-between border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.registration.totp')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.registration.totpHint') }}
                </p>
                <!-- Warning when encryption key not configured -->
                <p
                  v-if="!form.totp_encryption_key_configured"
                  class="mt-2 text-sm text-amber-600 dark:text-amber-400"
                >
                  {{ t('admin.settings.registration.totpKeyNotConfigured') }}
                </p>
              </div>
              <Toggle
                v-model="form.totp_enabled"
                :disabled="!form.totp_encryption_key_configured"
              />
            </div>
          </div>
        </div>

        <!-- Cloudflare Turnstile Settings -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.turnstile.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.turnstile.description') }}
            </p>
          </div>
          <div class="space-y-5 p-6">
            <!-- Enable Turnstile -->
            <div class="flex items-center justify-between">
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.turnstile.enableTurnstile')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.turnstile.enableTurnstileHint') }}
                </p>
              </div>
              <Toggle v-model="form.turnstile_enabled" />
            </div>

            <!-- Turnstile Keys - Only show when enabled -->
            <div
              v-if="form.turnstile_enabled"
              class="border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <div class="grid grid-cols-1 gap-6">
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.turnstile.siteKey') }}
                  </label>
                  <input
                    v-model="form.turnstile_site_key"
                    type="text"
                    class="input font-mono text-sm"
                    placeholder="0x4AAAAAAA..."
                  />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.turnstile.siteKeyHint') }}
                    <a
                      href="https://dash.cloudflare.com/"
                      target="_blank"
                      class="text-primary-600 hover:text-primary-500"
                      >{{ t('admin.settings.turnstile.cloudflareDashboard') }}</a
                    >
                  </p>
                </div>
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.turnstile.secretKey') }}
                  </label>
                  <input
                    v-model="form.turnstile_secret_key"
                    type="password"
                    class="input font-mono text-sm"
                    placeholder="0x4AAAAAAA..."
                  />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{
                      form.turnstile_secret_key_configured
                        ? t('admin.settings.turnstile.secretKeyConfiguredHint')
                        : t('admin.settings.turnstile.secretKeyHint')
                    }}
                  </p>
                </div>
              </div>
            </div>
          </div>
        </div>

        <!-- LinuxDo Connect OAuth 登录 -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.linuxdo.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.linuxdo.description') }}
            </p>
          </div>
          <div class="space-y-5 p-6">
            <div class="flex items-center justify-between">
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.linuxdo.enable')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.linuxdo.enableHint') }}
                </p>
              </div>
              <Toggle v-model="form.linuxdo_connect_enabled" />
            </div>

            <div
              v-if="form.linuxdo_connect_enabled"
              class="border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <div class="grid grid-cols-1 gap-6">
                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.linuxdo.clientId') }}
                  </label>
                  <input
                    v-model="form.linuxdo_connect_client_id"
                    type="text"
                    class="input font-mono text-sm"
                    :placeholder="t('admin.settings.linuxdo.clientIdPlaceholder')"
                  />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.linuxdo.clientIdHint') }}
                  </p>
                </div>

                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.linuxdo.clientSecret') }}
                  </label>
                  <input
                    v-model="form.linuxdo_connect_client_secret"
                    type="password"
                    class="input font-mono text-sm"
                    :placeholder="
                      form.linuxdo_connect_client_secret_configured
                        ? t('admin.settings.linuxdo.clientSecretConfiguredPlaceholder')
                        : t('admin.settings.linuxdo.clientSecretPlaceholder')
                    "
                  />
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{
                      form.linuxdo_connect_client_secret_configured
                        ? t('admin.settings.linuxdo.clientSecretConfiguredHint')
                        : t('admin.settings.linuxdo.clientSecretHint')
                    }}
                  </p>
                </div>

                <div>
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                    {{ t('admin.settings.linuxdo.redirectUrl') }}
                  </label>
                  <input
                    v-model="form.linuxdo_connect_redirect_url"
                    type="url"
                    class="input font-mono text-sm"
                    :placeholder="t('admin.settings.linuxdo.redirectUrlPlaceholder')"
                  />
                  <div class="mt-2 flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
                    <button
                      type="button"
                      class="btn btn-secondary btn-sm w-fit"
                      @click="setAndCopyLinuxdoRedirectUrl"
                    >
                      {{ t('admin.settings.linuxdo.quickSetCopy') }}
                    </button>
                    <code
                      v-if="linuxdoRedirectUrlSuggestion"
                      class="select-all break-all rounded-sm bg-gray-50 px-2 py-1 font-mono text-xs text-gray-600 dark:bg-dark-800 dark:text-gray-300"
                    >
                      {{ linuxdoRedirectUrlSuggestion }}
                    </code>
                  </div>
                  <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.linuxdo.redirectUrlHint') }}
                  </p>
                </div>
              </div>
            </div>
          </div>
        </div>

        <!-- Google / GitHub 登录 -->
        <SocialOAuthSettingsCard
          v-model:enabled="form.google_oauth_enabled"
          v-model:client-id="form.google_oauth_client_id"
          v-model:client-secret="form.google_oauth_client_secret"
          label="Google"
          :secret-configured="!!form.google_oauth_client_secret_configured"
          :redirect-url="form.google_oauth_redirect_url || ''"
        />
        <SocialOAuthSettingsCard
          v-model:enabled="form.github_oauth_enabled"
          v-model:client-id="form.github_oauth_client_id"
          v-model:client-secret="form.github_oauth_client_secret"
          label="GitHub"
          :secret-configured="!!form.github_oauth_client_secret_configured"
          :redirect-url="form.github_oauth_redirect_url || ''"
        />
        </div><!-- /Tab: Security — Registration, Turnstile, LinuxDo, Google, GitHub -->

        <!-- Tab: Users -->
        <div v-show="activeTab === 'users'" class="space-y-6">
        <!-- Default Settings -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.defaults.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.defaults.description') }}
            </p>
          </div>
          <div class="space-y-6 p-6">
            <div class="grid grid-cols-1 gap-6 md:grid-cols-2">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.defaults.defaultBalance') }}
                </label>
                <input
                  v-model.number="form.default_balance"
                  type="number"
                  step="0.01"
                  min="0"
                  class="input"
                  placeholder="0.00"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.defaults.defaultBalanceHint') }}
                </p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.defaults.defaultConcurrency') }}
                </label>
                <input
                  v-model.number="form.default_concurrency"
                  type="number"
                  min="1"
                  class="input"
                  placeholder="1"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.defaults.defaultConcurrencyHint') }}
                </p>
              </div>
            </div>

            <div class="border-t border-gray-100 pt-4 dark:border-dark-700">
              <div class="mb-3 flex items-center justify-between">
                <div>
                  <label class="font-medium text-gray-900 dark:text-white">
                    {{ t('admin.settings.defaults.defaultSubscriptions') }}
                  </label>
                  <p class="text-sm text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.defaults.defaultSubscriptionsHint') }}
                  </p>
                </div>
                <button
                  type="button"
                  class="btn btn-secondary btn-sm"
                  @click="addDefaultSubscription"
                  :disabled="subscriptionGroups.length === 0"
                >
                  {{ t('admin.settings.defaults.addDefaultSubscription') }}
                </button>
              </div>

              <div
                v-if="form.default_subscriptions.length === 0"
                class="rounded-sm border border-dashed border-gray-300 px-4 py-3 text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400"
              >
                {{ t('admin.settings.defaults.defaultSubscriptionsEmpty') }}
              </div>

              <div v-else class="space-y-3">
                <div
                  v-for="(item, index) in form.default_subscriptions"
                  :key="`default-sub-${index}`"
                  class="grid grid-cols-1 gap-3 rounded-sm border border-gray-200 p-3 md:grid-cols-[1fr_160px_auto] dark:border-dark-600"
                >
                  <div>
                    <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">
                      {{ t('admin.settings.defaults.subscriptionGroup') }}
                    </label>
                    <Select
                      v-model="item.group_id"
                      class="default-sub-group-select"
                      :options="defaultSubscriptionGroupOptions"
                      :placeholder="t('admin.settings.defaults.subscriptionGroup')"
                    >
                      <template #selected="{ option }">
                        <GroupBadge
                          v-if="option"
                          :name="(option as unknown as DefaultSubscriptionGroupOption).label"
                          :platform="(option as unknown as DefaultSubscriptionGroupOption).platform"
                          :subscription-type="(option as unknown as DefaultSubscriptionGroupOption).subscriptionType"
                          :rate-multiplier="(option as unknown as DefaultSubscriptionGroupOption).rate"
                        />
                        <span v-else class="text-gray-400">
                          {{ t('admin.settings.defaults.subscriptionGroup') }}
                        </span>
                      </template>
                      <template #option="{ option, selected }">
                        <GroupOptionItem
                          :name="(option as unknown as DefaultSubscriptionGroupOption).label"
                          :platform="(option as unknown as DefaultSubscriptionGroupOption).platform"
                          :subscription-type="(option as unknown as DefaultSubscriptionGroupOption).subscriptionType"
                          :rate-multiplier="(option as unknown as DefaultSubscriptionGroupOption).rate"
                          :description="(option as unknown as DefaultSubscriptionGroupOption).description"
                          :selected="selected"
                        />
                      </template>
                    </Select>
                  </div>
                  <div>
                    <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">
                      {{ t('admin.settings.defaults.subscriptionValidityDays') }}
                    </label>
                    <input
                      v-model.number="item.validity_days"
                      type="number"
                      min="1"
                      max="36500"
                      class="input h-[42px]"
                    />
                  </div>
                  <div class="flex items-end">
                    <button
                      type="button"
                      class="btn btn-secondary default-sub-delete-btn w-full text-red-600 hover:text-red-700 dark:text-red-400"
                      @click="removeDefaultSubscription(index)"
                    >
                      {{ t('common.delete') }}
                    </button>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>
        <!-- User-bought balance redeem codes -->
        <div class="card" data-testid="redeem-purchase-settings">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.redeemPurchase.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.redeemPurchase.description') }}
            </p>
          </div>
          <div class="space-y-6 p-6">
            <div class="flex items-center justify-between">
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.redeemPurchase.enabled')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.redeemPurchase.enabledHint') }}
                </p>
              </div>
              <Toggle v-model="form.redeem_purchase_enabled" />
            </div>
            <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.redeemPurchase.minAmount') }}
                </label>
                <input v-model.number="form.redeem_purchase_min_amount" type="number" min="0" max="1000000" step="0.01" class="input" />
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.redeemPurchase.maxAmount') }}
                </label>
                <input v-model.number="form.redeem_purchase_max_amount" type="number" min="0" max="1000000" step="0.01" class="input" />
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.redeemPurchase.windowMaxAmount') }}
                </label>
                <input v-model.number="form.redeem_purchase_window_max_amount" type="number" min="0" max="1000000" step="0.01" class="input" />
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.redeemPurchase.windowMaxCount') }}
                </label>
                <input v-model.number="form.redeem_purchase_window_max_count" type="number" min="0" max="10000" step="1" class="input" />
              </div>
            </div>
            <p class="text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.redeemPurchase.limitsHint') }}
            </p>
          </div>
        </div>
        <!-- Hosted self-onboarding: users submit their own Claude setup-token account, an admin approves -->
        <div class="card" data-testid="hosted-self-onboard-settings">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.hostedSelfOnboard.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.hostedSelfOnboard.description') }}
            </p>
          </div>
          <div class="space-y-6 p-6">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{ t('admin.settings.hostedSelfOnboard.enabled') }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">{{ t('admin.settings.hostedSelfOnboard.enabledHint') }}</p>
              </div>
              <Toggle v-model="form.hosted_self_onboard_enabled" data-testid="hosted-self-onboard-enabled" />
            </div>
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{ t('admin.settings.hostedSelfOnboard.autoApprove') }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">{{ t('admin.settings.hostedSelfOnboard.autoApproveHint') }}</p>
              </div>
              <Toggle v-model="form.hosted_self_onboard_auto_approve_enabled" data-testid="hosted-self-onboard-auto-approve" />
            </div>
            <div class="grid gap-4 md:grid-cols-2">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.hostedSelfOnboard.exchangeProxy') }}
                </label>
                <Select
                  v-model="form.hosted_self_onboard_exchange_proxy_id"
                  :options="hostedExchangeProxyOptions"
                  data-testid="hosted-self-onboard-exchange-proxy"
                />
                <p v-if="hostedProxiesFailed" class="mt-1.5 flex items-center gap-2 text-xs text-red-600 dark:text-red-400" data-testid="hosted-proxies-failed">
                  {{ t('admin.settings.hostedSelfOnboard.proxiesLoadFailed') }}
                  <button type="button" class="btn btn-secondary btn-sm" @click="loadHostedProxies">{{ t('admin.settings.reload') }}</button>
                </p>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.hostedSelfOnboard.exchangeProxyHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.hostedSelfOnboard.feeRate') }}
                </label>
                <input v-model.number="form.hosted_self_fee_rate" type="number" min="0" :max="HOSTED_FEE_RATE_MAX" step="0.0001" class="input" data-testid="hosted-self-fee-rate" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.hostedSelfOnboard.feeRateHint') }}</p>
              </div>
            </div>
            <div>
              <h3 class="text-sm font-medium text-gray-900 dark:text-white">{{ t('admin.settings.hostedSelfOnboard.defaultsTitle') }}</h3>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.hostedSelfOnboard.defaultsHint') }}</p>
              <div class="mt-3 grid gap-4 sm:grid-cols-2 lg:grid-cols-5">
                <div v-for="field in hostedSelfOnboardDefaultFields" :key="field.key">
                  <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ field.label }}</label>
                  <input
                    v-model.number="form[field.key]"
                    type="number"
                    :min="field.min"
                    :max="field.max"
                    step="1"
                    class="input"
                    :data-testid="`hosted-default-${field.key}`"
                  />
                </div>
              </div>
            </div>
          </div>
        </div>
        <!-- Sharing market: owners switch accounts between 自用 and 共享 (sold in the tiers of their plan); earnings convert into balance -->
        <div class="card" data-testid="market-settings">
          <div class="flex flex-wrap items-start justify-between gap-3 border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <div>
              <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('market.settings.title') }}</h2>
              <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">{{ t('market.settings.description') }}</p>
            </div>
            <RouterLink to="/admin/market-earnings" class="btn btn-secondary btn-sm" data-testid="market-earnings-link">{{ t('market.settings.openEarnings') }}</RouterLink>
          </div>
          <div class="space-y-6 p-6">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{ t('market.settings.enabled') }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">{{ t('market.settings.enabledHint') }}</p>
              </div>
              <Toggle v-model="form.market_enabled" data-testid="market-enabled" />
            </div>
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{ t('market.settings.freePricing') }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">{{ t('market.settings.freePricingHint') }}</p>
              </div>
              <Toggle v-model="form.market_free_pricing_enabled" data-testid="market-free-pricing" />
            </div>
            <div class="grid gap-4 md:grid-cols-2 xl:grid-cols-4">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('market.settings.cutRate') }}</label>
                <input v-model.number="form.market_platform_cut_rate" type="number" min="0" max="1" step="0.0001" class="input" data-testid="market-cut-rate" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('market.settings.cutRateHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('market.settings.freezeDays') }}</label>
                <input v-model.number="form.market_earning_freeze_days" type="number" min="0" :max="MARKET_FREEZE_DAYS_MAX" step="1" class="input" data-testid="market-freeze-days" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('market.settings.freezeDaysHint', { max: MARKET_FREEZE_DAYS_MAX }) }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('market.settings.minConvert') }}</label>
                <input v-model.number="form.market_min_convert_usd" type="number" min="0.01" max="10000" step="0.01" class="input" data-testid="market-min-convert" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('market.settings.minConvertHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('market.settings.switchCooldown') }}</label>
                <input
                  v-model.number="form.market_mode_switch_cooldown_hours"
                  type="number"
                  min="0"
                  :max="MARKET_SWITCH_COOLDOWN_MAX"
                  step="1"
                  class="input"
                  data-testid="market-switch-cooldown"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('market.settings.switchCooldownHint', { max: MARKET_SWITCH_COOLDOWN_MAX }) }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('market.settings.askChangeInterval') }}</label>
                <input
                  v-model.number="form.market_ask_change_min_interval_minutes"
                  type="number"
                  min="0"
                  :max="MARKET_ASK_CHANGE_INTERVAL_MAX"
                  step="1"
                  class="input"
                  data-testid="market-ask-change-interval"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('market.settings.askChangeIntervalHint', { max: MARKET_ASK_CHANGE_INTERVAL_MAX }) }}</p>
              </div>
            </div>
          </div>
        </div>
        </div><!-- /Tab: Users -->

        <!-- Tab: Gateway — Claude Code, Scheduling -->
        <div v-show="activeTab === 'gateway'" class="space-y-6">
        <!-- Claude Code Settings -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.claudeCode.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.claudeCode.description') }}
            </p>
          </div>
          <div class="p-6">
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.claudeCode.minVersion') }}
              </label>
              <input
                v-model="form.min_claude_code_version"
                type="text"
                class="input max-w-xs font-mono text-sm"
                :placeholder="t('admin.settings.claudeCode.minVersionPlaceholder')"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.claudeCode.minVersionHint') }}
              </p>
            </div>
            <div class="mt-4">
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.claudeCode.maxVersion') }}
              </label>
              <input
                v-model="form.max_claude_code_version"
                type="text"
                class="input max-w-xs font-mono text-sm"
                :placeholder="t('admin.settings.claudeCode.maxVersionPlaceholder')"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.claudeCode.maxVersionHint') }}
              </p>
            </div>
          </div>
        </div>

        <!-- Codex Version Gate -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.codexVersion.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.codexVersion.description') }}
            </p>
          </div>
          <div class="space-y-4 p-6">
            <div class="flex items-center justify-between">
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.codexVersion.enabled')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.codexVersion.enabledHint') }}
                </p>
              </div>
              <Toggle v-model="form.codex_version_gate_enabled" />
            </div>
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.codexVersion.minVersion') }}
              </label>
              <input
                v-model="form.codex_min_version"
                type="text"
                class="input max-w-xs font-mono text-sm"
                :placeholder="t('admin.settings.codexVersion.minVersionPlaceholder')"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.codexVersion.minVersionHint') }}
              </p>
            </div>
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.codexVersion.maxVersion') }}
              </label>
              <input
                v-model="form.codex_max_version"
                type="text"
                class="input max-w-xs font-mono text-sm"
                :placeholder="t('admin.settings.codexVersion.maxVersionPlaceholder')"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.codexVersion.maxVersionHint') }}
              </p>
            </div>
            <div class="border-t border-gray-100 pt-4 dark:border-dark-700">
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.codexVersion.fixedUAVersion') }}
              </label>
              <input
                v-model="form.codex_fixed_ua_version"
                data-testid="codex-fixed-ua-version-input"
                type="text"
                class="input max-w-xs font-mono text-sm"
                :placeholder="t('admin.settings.codexVersion.fixedUAVersionPlaceholder')"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.codexVersion.fixedUAVersionHint') }}
              </p>
            </div>
          </div>
        </div>

        <!-- Gateway Scheduling Settings -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.scheduling.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.scheduling.description') }}
            </p>
          </div>
          <div class="p-6">
            <div class="flex items-center justify-between">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.scheduling.allowUngroupedKey') }}
                </label>
                <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.scheduling.allowUngroupedKeyHint') }}
                </p>
              </div>
              <label class="toggle">
                <input v-model="form.allow_ungrouped_key_scheduling" type="checkbox" />
                <span class="toggle-slider"></span>
              </label>
            </div>
          </div>
        </div>

        <div class="card p-6">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.modelPricing.title') }}</h2>
          <p class="my-3 text-sm text-gray-500">{{ t('admin.modelPricing.settingsLinkHint') }}</p>
          <RouterLink to="/admin/model-pricing" class="btn btn-secondary">{{ t('admin.modelPricing.open') }}</RouterLink>
        </div>
        </div><!-- /Tab: Gateway — Claude Code, Scheduling -->

        <!-- Tab: General -->
        <div v-show="activeTab === 'general'" class="space-y-6">
        <!-- Site Settings -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.site.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.site.description') }}
            </p>
          </div>
          <div class="space-y-6 p-6">
            <!-- Backend Mode -->
            <div
              class="flex items-center justify-between rounded-lg border border-amber-200 bg-amber-50 p-4 dark:border-amber-800 dark:bg-amber-900/20"
            >
              <div>
                <h3 class="text-sm font-medium text-gray-900 dark:text-white">
                  {{ t('admin.settings.site.backendMode') }}
                </h3>
                <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.backendModeDescription') }}
                </p>
              </div>
              <Toggle v-model="form.backend_mode_enabled" />
            </div>

            <!-- Maintenance Mode -->
            <div class="rounded-lg border border-orange-200 bg-orange-50 p-4 dark:border-orange-800 dark:bg-orange-900/20">
              <div class="flex items-center justify-between">
                <div>
                  <h3 class="text-sm font-medium text-gray-900 dark:text-white">
                    {{ t('admin.settings.site.maintenanceMode') }}
                  </h3>
                  <p class="mt-1 text-xs text-gray-600 dark:text-gray-300">
                    {{ t('admin.settings.site.maintenanceModeHint') }}
                  </p>
                </div>
                <Toggle v-model="form.maintenance_mode_enabled" />
              </div>
              <div v-if="form.maintenance_mode_enabled" class="mt-4 border-t border-orange-200 pt-4 dark:border-orange-800">
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.site.maintenanceMessage') }}
                </label>
                <textarea
                  v-model="form.maintenance_message"
                  rows="3"
                  maxlength="1000"
                  class="input"
                  :placeholder="t('admin.settings.site.maintenanceMessagePlaceholder')"
                ></textarea>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.maintenanceMessageHint') }}
                </p>
              </div>
            </div>

            <!-- Public status page (GET /api/v1/status); the notice has its own route -->
            <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <div class="flex items-center justify-between gap-4">
                <div>
                  <h3 class="text-sm font-medium text-gray-900 dark:text-white">
                    {{ t('admin.settings.site.statusPage') }}
                  </h3>
                  <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.site.statusPageHint') }}
                  </p>
                </div>
                <label class="toggle">
                  <input v-model="form.status_page_enabled" type="checkbox" data-testid="status-page-enabled" />
                  <span class="toggle-slider"></span>
                </label>
              </div>
              <div class="mt-4 flex items-center justify-between gap-4 border-t border-gray-200 pt-4 dark:border-dark-700">
                <div>
                  <h3 class="text-sm font-medium text-gray-900 dark:text-white">
                    {{ t('admin.settings.site.statusAvailability') }}
                  </h3>
                  <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.site.statusAvailabilityHint') }}
                  </p>
                </div>
                <label class="toggle">
                  <input v-model="form.status_availability_enabled" type="checkbox" data-testid="status-availability-enabled" />
                  <span class="toggle-slider"></span>
                </label>
              </div>
              <StatusNoticeSettings class="mt-4 border-t border-gray-200 pt-4 dark:border-dark-700" />
            </div>

            <!-- Per-key resale price: creating a resale key is refused while off -->
            <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <div class="flex items-center justify-between gap-4">
                <div>
                  <h3 class="text-sm font-medium text-gray-900 dark:text-white">
                    {{ t('admin.settings.site.keyResale') }}
                  </h3>
                  <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.site.keyResaleHint') }}
                  </p>
                </div>
                <label class="toggle">
                  <input v-model="form.key_resale_enabled" type="checkbox" data-testid="key-resale-enabled" />
                  <span class="toggle-slider"></span>
                </label>
              </div>
            </div>

            <!-- Community link (Telegram group) shown on ccyou where a buyer gets stuck -->
            <div>
              <label for="community-url" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.site.communityUrl') }}
              </label>
              <input
                id="community-url"
                v-model="form.community_url"
                type="url"
                inputmode="url"
                maxlength="512"
                class="input"
                placeholder="https://t.me/..."
                data-testid="community-url"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.site.communityUrlHint') }}
              </p>
            </div>

            <div class="grid grid-cols-1 gap-6 md:grid-cols-2">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.site.siteName') }}
                </label>
                <input
                  v-model="form.site_name"
                  type="text"
                  class="input"
                  :placeholder="t('admin.settings.site.siteNamePlaceholder')"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.siteNameHint') }}
                </p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.site.siteSubtitle') }}
                </label>
                <input
                  v-model="form.site_subtitle"
                  type="text"
                  class="input"
                  :placeholder="t('admin.settings.site.siteSubtitlePlaceholder')"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.siteSubtitleHint') }}
                </p>
              </div>
            </div>

            <!-- Client brand used in client-facing error messages. maxlength counts
                 UTF-16 units; the server enforces the exact character limits. -->
            <div class="grid grid-cols-1 gap-6 md:grid-cols-2">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.site.clientBrandName') }}
                </label>
                <input
                  v-model="form.client_brand_name"
                  type="text"
                  maxlength="64"
                  class="input"
                  data-testid="client-brand-name"
                  :placeholder="t('admin.settings.site.clientBrandNamePlaceholder')"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.clientBrandNameHint') }}
                </p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.site.clientSetupCommand') }}
                </label>
                <input
                  v-model="form.client_setup_command"
                  type="text"
                  maxlength="128"
                  class="input font-mono text-sm"
                  data-testid="client-setup-command"
                  :placeholder="t('admin.settings.site.clientSetupCommandPlaceholder')"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.clientSetupCommandHint') }}
                </p>
              </div>
            </div>

            <!-- API Base URL -->
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.site.apiBaseUrl') }}
              </label>
              <input
                v-model="form.api_base_url"
                type="text"
                class="input font-mono text-sm"
                :placeholder="t('admin.settings.site.apiBaseUrlPlaceholder')"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.site.apiBaseUrlHint') }}
              </p>
            </div>

            <!-- One-time AITP install codes on the AOG Key page (needs a valid API base URL) -->
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.site.aitpInstallCode') }}
                </label>
                <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.aitpInstallCodeHint') }}
                </p>
              </div>
              <label class="toggle">
                <input v-model="form.aitp_install_code_enabled" type="checkbox" data-testid="aitp-install-code-enabled" />
                <span class="toggle-slider"></span>
              </label>
            </div>

            <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-700">
              <div class="mb-4 flex items-start justify-between gap-4">
                <div>
                  <h3 class="text-sm font-medium text-gray-900 dark:text-white">
                    {{ t('admin.settings.site.apiEndpoints') }}
                  </h3>
                  <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                    {{ t('admin.settings.site.apiEndpointsHint') }}
                  </p>
                </div>
                <button type="button" class="btn btn-secondary btn-sm" @click="addAPIEndpoint">
                  {{ t('admin.settings.site.addApiEndpoint') }}
                </button>
              </div>
              <div v-if="form.api_endpoints.length === 0" class="text-sm text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.site.apiEndpointsEmpty') }}
              </div>
              <div v-else class="space-y-3">
                <div v-for="(endpoint, index) in form.api_endpoints" :key="endpoint.id || index" class="grid grid-cols-1 gap-3 rounded-lg bg-gray-50 p-3 dark:bg-dark-800 md:grid-cols-[1fr_1.5fr_auto_auto] md:items-end">
                  <div>
                    <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">{{ t('admin.settings.site.apiEndpointName') }}</label>
                    <input v-model="endpoint.name" type="text" class="input text-sm" :placeholder="t('admin.settings.site.apiEndpointNamePlaceholder')" />
                  </div>
                  <div>
                    <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">{{ t('admin.settings.site.apiEndpointUrl') }}</label>
                    <input v-model="endpoint.url" type="url" class="input font-mono text-sm" :placeholder="t('admin.settings.site.apiEndpointUrlPlaceholder')" />
                  </div>
                  <label class="flex items-center gap-2 pb-2 text-sm text-gray-700 dark:text-gray-300">
                    <input v-model="endpoint.enabled" type="checkbox" class="h-4 w-4 rounded-sm border-gray-300 text-primary-600" />
                    {{ t('admin.settings.site.apiEndpointEnabled') }}
                  </label>
                  <button type="button" class="btn btn-secondary btn-sm pb-2" @click="removeAPIEndpoint(index)">
                    {{ t('common.delete') }}
                  </button>
                </div>
              </div>
            </div>

            <!-- Contact Info -->
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.site.contactInfo') }}
              </label>
              <input
                v-model="form.contact_info"
                type="text"
                class="input"
                :placeholder="t('admin.settings.site.contactInfoPlaceholder')"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.site.contactInfoHint') }}
              </p>
            </div>

            <!-- Doc URL -->
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.site.docUrl') }}
              </label>
              <input
                v-model="form.doc_url"
                type="url"
                class="input font-mono text-sm"
                :placeholder="t('admin.settings.site.docUrlPlaceholder')"
              />
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.site.docUrlHint') }}
              </p>
            </div>

            <!-- Visitor analytics on the new user UI (AOG) -->
            <div class="grid grid-cols-1 gap-6 md:grid-cols-2">
              <div>
                <label for="analytics-ga-id" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.site.analyticsGaId') }}
                </label>
                <input
                  id="analytics-ga-id"
                  v-model="form.analytics_ga_measurement_id"
                  type="text"
                  maxlength="64"
                  autocomplete="off"
                  spellcheck="false"
                  class="input font-mono text-sm"
                  placeholder="G-XXXXXXXXXX"
                  data-testid="analytics-ga-id"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.analyticsGaIdHint') }}
                </p>
              </div>
              <div>
                <label for="analytics-cf-token" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.site.analyticsCfToken') }}
                </label>
                <input
                  id="analytics-cf-token"
                  v-model="form.analytics_cf_beacon_token"
                  type="text"
                  maxlength="64"
                  autocomplete="off"
                  spellcheck="false"
                  class="input font-mono text-sm"
                  placeholder="0123456789abcdef0123456789abcdef"
                  data-testid="analytics-cf-token"
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.analyticsCfTokenHint') }}
                </p>
              </div>
            </div>

            <!-- Site Logo Upload -->
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.site.siteLogo') }}
              </label>
              <ImageUpload
                v-model="form.site_logo"
                mode="image"
                :upload-label="t('admin.settings.site.uploadImage')"
                :remove-label="t('admin.settings.site.remove')"
                :hint="t('admin.settings.site.logoHint')"
                :max-size="300 * 1024"
              />
            </div>

            <!-- Home Content -->
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.site.homeContent') }}
              </label>
              <textarea
                v-model="form.home_content"
                rows="6"
                class="input font-mono text-sm"
                :placeholder="t('admin.settings.site.homeContentPlaceholder')"
              ></textarea>
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.site.homeContentHint') }}
              </p>
              <!-- iframe CSP Warning -->
              <p class="mt-2 text-xs text-amber-600 dark:text-amber-400">
                {{ t('admin.settings.site.homeContentIframeWarning') }}
              </p>
            </div>

            <!-- Hide CCS Import Button -->
            <div
              class="flex items-center justify-between border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.site.hideCcsImportButton')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.site.hideCcsImportButtonHint') }}
                </p>
              </div>
              <Toggle v-model="form.hide_ccs_import_button" />
            </div>
          </div>
        </div>

        <!-- Custom Menu Items -->
        <div class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.customMenu.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.customMenu.description') }}
            </p>
          </div>
          <div class="space-y-4 p-6">
            <!-- Existing menu items -->
            <div
              v-for="(item, index) in form.custom_menu_items"
              :key="item.id || index"
              class="rounded-lg border border-gray-200 p-4 dark:border-dark-600"
            >
              <div class="mb-3 flex items-center justify-between">
                <span class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.customMenu.itemLabel', { n: index + 1 }) }}
                </span>
                <div class="flex items-center gap-2">
                  <!-- Move up -->
                  <button
                    v-if="index > 0"
                    type="button"
                    class="rounded-sm p-1 text-gray-400 hover:bg-gray-100 hover:text-gray-600 dark:hover:bg-dark-700"
                    :title="t('admin.settings.customMenu.moveUp')"
                    @click="moveMenuItem(index, -1)"
                  >
                    <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M5 15l7-7 7 7" /></svg>
                  </button>
                  <!-- Move down -->
                  <button
                    v-if="index < form.custom_menu_items.length - 1"
                    type="button"
                    class="rounded-sm p-1 text-gray-400 hover:bg-gray-100 hover:text-gray-600 dark:hover:bg-dark-700"
                    :title="t('admin.settings.customMenu.moveDown')"
                    @click="moveMenuItem(index, 1)"
                  >
                    <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M19 9l-7 7-7-7" /></svg>
                  </button>
                  <!-- Delete -->
                  <button
                    type="button"
                    class="rounded-sm p-1 text-red-400 hover:bg-red-50 hover:text-red-600 dark:hover:bg-red-900/20"
                    :title="t('admin.settings.customMenu.remove')"
                    @click="removeMenuItem(index)"
                  >
                    <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16" /></svg>
                  </button>
                </div>
              </div>

              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <!-- Label -->
                <div>
                  <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">
                    {{ t('admin.settings.customMenu.name') }}
                  </label>
                  <input
                    v-model="item.label"
                    type="text"
                    class="input text-sm"
                    :placeholder="t('admin.settings.customMenu.namePlaceholder')"
                  />
                </div>

                <!-- Visibility -->
                <div>
                  <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">
                    {{ t('admin.settings.customMenu.visibility') }}
                  </label>
                  <select v-model="item.visibility" class="input text-sm">
                    <option value="user">{{ t('admin.settings.customMenu.visibilityUser') }}</option>
                    <option value="admin">{{ t('admin.settings.customMenu.visibilityAdmin') }}</option>
                  </select>
                </div>

                <!-- URL (full width) -->
                <div class="sm:col-span-2">
                  <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">
                    {{ t('admin.settings.customMenu.url') }}
                  </label>
                  <input
                    v-model="item.url"
                    type="url"
                    class="input font-mono text-sm"
                    :placeholder="t('admin.settings.customMenu.urlPlaceholder')"
                  />
                </div>

                <!-- SVG Icon (full width) -->
                <div class="sm:col-span-2">
                  <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">
                    {{ t('admin.settings.customMenu.iconSvg') }}
                  </label>
                  <ImageUpload
                    :model-value="item.icon_svg"
                    mode="svg"
                    size="sm"
                    :upload-label="t('admin.settings.customMenu.uploadSvg')"
                    :remove-label="t('admin.settings.customMenu.removeSvg')"
                    @update:model-value="(v: string) => item.icon_svg = v"
                  />
                </div>
              </div>
            </div>

            <!-- Add button -->
            <button
              type="button"
              class="flex w-full items-center justify-center gap-2 rounded-lg border-2 border-dashed border-gray-300 py-3 text-sm text-gray-500 transition-colors hover:border-primary-400 hover:text-primary-600 dark:border-dark-600 dark:text-gray-400 dark:hover:border-primary-500 dark:hover:text-primary-400"
              @click="addMenuItem"
            >
              <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2"><path stroke-linecap="round" stroke-linejoin="round" d="M12 4v16m8-8H4" /></svg>
              {{ t('admin.settings.customMenu.add') }}
            </button>
          </div>
        </div>

        </div><!-- /Tab: General -->

        <!-- Tab: Email -->
        <div v-show="activeTab === 'email'" class="space-y-6">
        <!-- Email disabled hint - show when email_verify_enabled is off -->
        <div v-if="!form.email_verify_enabled" class="card">
          <div class="p-6">
            <div class="flex items-start gap-3">
              <Icon name="mail" size="md" class="mt-0.5 flex-shrink-0 text-gray-400 dark:text-gray-500" />
              <div>
                <h3 class="font-medium text-gray-900 dark:text-white">
                  {{ t('admin.settings.emailTabDisabledTitle') }}
                </h3>
                <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.emailTabDisabledHint') }}
                </p>
              </div>
            </div>
          </div>
        </div>

        <!-- SMTP Settings - Only show when email verification is enabled -->
        <div v-if="form.email_verify_enabled" class="card">
          <div
            class="flex items-center justify-between border-b border-gray-100 px-6 py-4 dark:border-dark-700"
          >
            <div>
              <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
                {{ t('admin.settings.smtp.title') }}
              </h2>
              <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.smtp.description') }}
              </p>
            </div>
            <button
              type="button"
              @click="testSmtpConnection"
              :disabled="testingSmtp"
              class="btn btn-secondary btn-sm"
            >
              <svg v-if="testingSmtp" class="h-4 w-4 animate-spin" fill="none" viewBox="0 0 24 24">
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
                testingSmtp
                  ? t('admin.settings.smtp.testing')
                  : t('admin.settings.smtp.testConnection')
              }}
            </button>
          </div>
          <div class="space-y-6 p-6">
            <div class="grid grid-cols-1 gap-6 md:grid-cols-2">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.smtp.host') }}
                </label>
                <input
                  v-model="form.smtp_host"
                  type="text"
                  class="input"
                  :placeholder="t('admin.settings.smtp.hostPlaceholder')"
                />
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.smtp.port') }}
                </label>
                <input
                  v-model.number="form.smtp_port"
                  type="number"
                  min="1"
                  max="65535"
                  class="input"
                  :placeholder="t('admin.settings.smtp.portPlaceholder')"
                />
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.smtp.username') }}
                </label>
                <input
                  v-model="form.smtp_username"
                  type="text"
                  class="input"
                  :placeholder="t('admin.settings.smtp.usernamePlaceholder')"
                />
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.smtp.password') }}
                </label>
                <input
                  v-model="form.smtp_password"
                  type="password"
                  class="input"
                  :placeholder="
                    form.smtp_password_configured
                      ? t('admin.settings.smtp.passwordConfiguredPlaceholder')
                      : t('admin.settings.smtp.passwordPlaceholder')
                  "
                />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{
                    form.smtp_password_configured
                      ? t('admin.settings.smtp.passwordConfiguredHint')
                      : t('admin.settings.smtp.passwordHint')
                  }}
                </p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.smtp.fromEmail') }}
                </label>
                <input
                  v-model="form.smtp_from_email"
                  type="email"
                  class="input"
                  :placeholder="t('admin.settings.smtp.fromEmailPlaceholder')"
                />
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.smtp.fromName') }}
                </label>
                <input
                  v-model="form.smtp_from_name"
                  type="text"
                  class="input"
                  :placeholder="t('admin.settings.smtp.fromNamePlaceholder')"
                />
              </div>
            </div>

            <!-- Use TLS Toggle -->
            <div
              class="flex items-center justify-between border-t border-gray-100 pt-4 dark:border-dark-700"
            >
              <div>
                <label class="font-medium text-gray-900 dark:text-white">{{
                  t('admin.settings.smtp.useTls')
                }}</label>
                <p class="text-sm text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.smtp.useTlsHint') }}
                </p>
              </div>
              <Toggle v-model="form.smtp_use_tls" />
            </div>

          </div>
        </div>

        <!-- Send Test Email - Only show when email verification is enabled -->
        <div v-if="form.email_verify_enabled" class="card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.testEmail.title') }}
            </h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.testEmail.description') }}
            </p>
          </div>
          <div class="p-6">
            <div class="flex items-end gap-4">
              <div class="flex-1">
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.testEmail.recipientEmail') }}
                </label>
                <input
                  v-model="testEmailAddress"
                  type="email"
                  class="input"
                  :placeholder="t('admin.settings.testEmail.recipientEmailPlaceholder')"
                />
              </div>
              <button
                type="button"
                @click="sendTestEmail"
                :disabled="sendingTestEmail || !testEmailAddress"
                class="btn btn-secondary"
              >
                <svg
                  v-if="sendingTestEmail"
                  class="h-4 w-4 animate-spin"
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
                  sendingTestEmail
                    ? t('admin.settings.testEmail.sending')
                    : t('admin.settings.testEmail.sendTestEmail')
                }}
              </button>
            </div>
          </div>
        </div>
        </div><!-- /Tab: Email -->

        <!-- Tab: Backup -->
        <div v-show="activeTab === 'backup'">
          <BackupSettings />
        </div>

        <!-- Save Button -->
        <div v-show="activeTab !== 'backup'" class="flex justify-end">
          <p v-if="!loading && !settingsLoaded && !settingsSaveUnknown" class="mr-3 flex items-center gap-2 text-sm text-red-600 dark:text-red-400" data-testid="settings-load-failed">
            {{ t('admin.settings.notLoadedNoSave') }}
            <button type="button" class="btn btn-secondary btn-sm" @click="loadSettings">{{ t('admin.settings.reload') }}</button>
          </p>
          <button type="submit" :disabled="saving || loading || !canSaveSettings" class="btn btn-primary" data-testid="settings-save">
            <svg v-if="saving" class="h-4 w-4 animate-spin" fill="none" viewBox="0 0 24 24">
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
            {{ saving ? t('admin.settings.saving') : t('admin.settings.saveSettings') }}
          </button>
        </div>
      </form>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, reactive, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import type {
  SystemSettings,
  UpdateSettingsRequest,
  DefaultSubscriptionSetting
} from '@/api/admin/settings'
import type { AdminGroup, Proxy } from '@/types'
import { APPROVE_LIMITS, HOSTED_FEE_RATE_MAX, validHostedFeeRate } from '@/api/admin/hostedApplications'
import { MARKET_ASK_CHANGE_INTERVAL_MAX, MARKET_FREEZE_DAYS_MAX, MARKET_SWITCH_COOLDOWN_MAX, validCutRate, validIntIn, validMinConvert } from '@/utils/market'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import Select from '@/components/common/Select.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import GroupOptionItem from '@/components/common/GroupOptionItem.vue'
import Toggle from '@/components/common/Toggle.vue'
import SocialOAuthSettingsCard from '@/components/admin/SocialOAuthSettingsCard.vue'
import ImageUpload from '@/components/common/ImageUpload.vue'
import AntigravitySwitchesSettings from '@/components/admin/AntigravitySwitchesSettings.vue'
import GrokSwitchesSettings from '@/components/admin/GrokSwitchesSettings.vue'
import ChatGPTBillingSettings from '@/components/admin/ChatGPTBillingSettings.vue'
import JevSettings from '@/components/admin/JevSettings.vue'
import StatusNoticeSettings from '@/components/admin/StatusNoticeSettings.vue'
import BackupSettings from '@/views/admin/BackupView.vue'
import { formatDateTime } from '@/utils/format'
import { useClipboard } from '@/composables/useClipboard'
import { isDefiniteRejection } from '@/utils/writeOutcome'
import { applySettingsAnswer, missingOverloadCooldownKeys } from './settingsFullSave'
import { useAppStore } from '@/stores'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import {
  isRegistrationEmailSuffixDomainValid,
  normalizeRegistrationEmailSuffixDomain,
  normalizeRegistrationEmailSuffixDomains,
  parseRegistrationEmailSuffixWhitelistInput
} from '@/utils/registrationEmailPolicy'

const { t } = useI18n()
const appStore = useAppStore()
const adminSettingsStore = useAdminSettingsStore()

type SettingsTab = 'general' | 'security' | 'users' | 'gateway' | 'email' | 'backup'
const activeTab = ref<SettingsTab>('general')
const settingsTabs = [
  { key: 'general'  as SettingsTab, icon: 'home'   as const },
  { key: 'security' as SettingsTab, icon: 'shield' as const },
  { key: 'users'    as SettingsTab, icon: 'user'   as const },
  { key: 'gateway'  as SettingsTab, icon: 'server' as const },
  { key: 'email'    as SettingsTab, icon: 'mail'   as const },
  { key: 'backup'   as SettingsTab, icon: 'database' as const },
]
const { copyToClipboard } = useClipboard()

const loading = ref(true)
const saving = ref(false)
/** True only after a full GET succeeded; saving is impossible before that. */
const settingsLoaded = ref(false)
/**
 * A full save got no definite answer (network error, timeout, 5xx): the server may already have stored it.
 * Saving stays blocked until a reload shows the stored values.
 */
const settingsSaveUnknown = ref(false)
/** Required keys the last GET/PUT answer lacked: the form shows defaults for them, so saving is blocked. */
const settingsMissingKeys = ref<string[]>([])
/** Bumped by every settings read and save: an answer that is no longer the newest is ignored. */
let settingsSeq = 0
const canSaveSettings = computed(
  () => settingsLoaded.value && !settingsSaveUnknown.value && settingsMissingKeys.value.length === 0
)
const testingSmtp = ref(false)
const sendingTestEmail = ref(false)
const testEmailAddress = ref('')
const registrationEmailSuffixWhitelistTags = ref<string[]>([])
const registrationEmailSuffixWhitelistDraft = ref('')

// Admin API Key 状态
/**
 * loading / configured / absent are server answers; unknown = the status read failed or the last write got no
 * definite answer. Only "absent" offers Create (which the server also refuses when a key exists); "unknown"
 * offers nothing but a re-read, so a working key is never replaced by mistake.
 */
type AdminApiKeyState = 'loading' | 'configured' | 'absent' | 'unknown'
const adminApiKeyState = ref<AdminApiKeyState>('loading')
/** Why the state is unknown: the read failed, or a write got no definite answer. */
const adminApiKeyUnknownReason = ref<'read' | 'write'>('read')
const adminApiKeyMasked = ref('')
/** Bumped by every status read and key write: an older answer never overwrites a newer state. */
let adminApiKeySeq = 0
const adminApiKeyOperating = ref(false)
const newAdminApiKey = ref('')
const subscriptionGroups = ref<AdminGroup[]>([])

// Overload Cooldown (529) 状态
const overloadCooldownLoading = ref(true)
const overloadCooldownSaving = ref(false)
const overloadCooldownLoaded = ref(false)
/** The last cooldown save got no definite answer: the form is hidden until a reload. */
const overloadCooldownSaveUnknown = ref(false)
/** Keys the last cooldown answer lacked (the form would show defaults): the form is hidden. */
const overloadCooldownMissingKeys = ref<string[]>([])
let overloadCooldownSeq = 0
const overloadCooldownForm = reactive({
  enabled: true,
  cooldown_minutes: 10
})

interface DefaultSubscriptionGroupOption {
  value: number
  label: string
  description: string | null
  platform: AdminGroup['platform']
  subscriptionType: AdminGroup['subscription_type']
  rate: number
  [key: string]: unknown
}

type SettingsForm = SystemSettings & {
  smtp_password: string
  turnstile_secret_key: string
  linuxdo_connect_client_secret: string
  google_oauth_enabled: boolean
  google_oauth_client_id: string
  google_oauth_client_secret: string
  github_oauth_enabled: boolean
  github_oauth_client_id: string
  github_oauth_client_secret: string
}

const form = reactive<SettingsForm>({
  registration_enabled: true,
  email_verify_enabled: false,
  registration_email_suffix_whitelist: [],
  promo_code_enabled: true,
  invitation_code_enabled: false,
  invitation_code_hint: '',
  user_invite_enabled: false,
  user_invite_max_unused: 5,
  user_invite_max_total: 0,
  user_invite_max_per_week: 0,
  invite_reward_enabled: false,
  invite_reward_amount_usd: 1,
  invite_reward_threshold_usd: 0.5,
  invite_reward_inviter_monthly_cap: 10,
  invite_reward_since: null,
  redeem_purchase_enabled: false,
  redeem_purchase_min_amount: 1,
  redeem_purchase_max_amount: 500,
  redeem_purchase_window_max_amount: 1000,
  redeem_purchase_window_max_count: 20,
  password_reset_enabled: false,
  totp_enabled: false,
  totp_encryption_key_configured: false,
  default_balance: 0,
  default_concurrency: 1,
  default_subscriptions: [],
  pricing_model_aliases: {
    'claude-fable-5.1': 'claude-fable-5',
    'claude-fable-5-1': 'claude-fable-5'
  },
  site_name: 'SAiAi',
  site_logo: '',
  site_subtitle: 'Subscription to API Conversion Platform',
  api_base_url: '',
  api_endpoints: [],
  contact_info: '',
  doc_url: '',
  home_content: '',
  backend_mode_enabled: false,
  hide_ccs_import_button: false,
  purchase_subscription_enabled: false,
  purchase_subscription_url: '',
  custom_menu_items: [] as Array<{id: string; label: string; icon_svg: string; url: string; visibility: 'user' | 'admin'; sort_order: number}>,
  frontend_url: '',
  smtp_host: '',
  smtp_port: 587,
  smtp_username: '',
  smtp_password: '',
  smtp_password_configured: false,
  smtp_from_email: '',
  smtp_from_name: '',
  smtp_use_tls: true,
  // Cloudflare Turnstile
  turnstile_enabled: false,
  turnstile_site_key: '',
  turnstile_secret_key: '',
  turnstile_secret_key_configured: false,
  // LinuxDo Connect OAuth 登录
  linuxdo_connect_enabled: false,
  linuxdo_connect_client_id: '',
  linuxdo_connect_client_secret: '',
  linuxdo_connect_client_secret_configured: false,
  linuxdo_connect_redirect_url: '',
  // Google / GitHub 登录
  google_oauth_enabled: false,
  google_oauth_client_id: '',
  google_oauth_client_secret: '',
  google_oauth_client_secret_configured: false,
  google_oauth_redirect_url: '',
  github_oauth_enabled: false,
  github_oauth_client_id: '',
  github_oauth_client_secret: '',
  github_oauth_client_secret_configured: false,
  github_oauth_redirect_url: '',
  // Model fallback
  enable_model_fallback: false,
  fallback_model_anthropic: 'claude-3-5-sonnet-20241022',
  fallback_model_openai: 'gpt-4o',
  // Ops monitoring (vNext)
  ops_monitoring_enabled: true,
  ops_realtime_monitoring_enabled: true,
  ops_query_mode_default: 'auto',
  ops_metrics_interval_seconds: 60,
  // Claude Code version check
  min_claude_code_version: '',
  max_claude_code_version: '',
  // Codex version gate & fixed UA version
  codex_version_gate_enabled: false,
  codex_min_version: '',
  codex_max_version: '',
  codex_fixed_ua_version: '0.180.0',
  // 分组隔离
  allow_ungrouped_key_scheduling: false,
  maintenance_mode_enabled: false,
  maintenance_message: '',
  client_brand_name: '',
  client_setup_command: '',
  aitp_install_code_enabled: false,
  status_page_enabled: false,
  status_availability_enabled: false,
  key_resale_enabled: false,
  community_url: '',
  analytics_ga_measurement_id: '',
  analytics_cf_beacon_token: '',
  hosted_self_onboard_enabled: false,
  hosted_self_onboard_exchange_proxy_id: 0,
  hosted_self_fee_rate: 0.01,
  hosted_self_onboard_default_concurrency: 3,
  hosted_self_onboard_default_priority: 1,
  hosted_self_onboard_default_device_limit: 5,
  hosted_self_onboard_default_admissions_per_cycle: 1,
  hosted_self_onboard_default_interval_hours: 24,
  hosted_self_onboard_auto_approve_enabled: false,
  market_enabled: false,
  market_platform_cut_rate: 0.2,
  market_earning_freeze_days: 7,
  market_min_convert_usd: 1,
  market_mode_switch_cooldown_hours: 24,
  market_free_pricing_enabled: false,
  market_ask_change_min_interval_minutes: 60
})

/* ---------- Sharing market ---------- */
const MARKET_NUMBER_KEYS = [
  'market_platform_cut_rate',
  'market_earning_freeze_days',
  'market_min_convert_usd',
  'market_mode_switch_cooldown_hours',
  'market_ask_change_min_interval_minutes'
] as const
type MarketNumberKey = (typeof MARKET_NUMBER_KEYS)[number]
/** Market values as last read from (or saved to) the server. */
const marketLastRead = reactive({} as Record<MarketNumberKey, number>)
const marketEnabledLastRead = ref(false)
// The status page switch as last returned by the server: a save sends it only when changed.
const statusPageLastRead = ref(false)
const statusAvailabilityLastRead = ref(false)
function rememberStatusPage() {
  statusPageLastRead.value = form.status_page_enabled
  statusAvailabilityLastRead.value = form.status_availability_enabled
}
// The resale switch as last returned by the server: a save sends it only when changed.
const keyResaleLastRead = ref(false)
function rememberKeyResale() {
  keyResaleLastRead.value = form.key_resale_enabled
  hostedAutoApproveLastRead.value = form.hosted_self_onboard_auto_approve_enabled === true
}
// The automatic approval switch as last returned by the server: sent only when changed here, so a
// tab opened before someone turned it on (or off) never writes the old value back.
const hostedAutoApproveLastRead = ref(false)
// The community link as last returned by the server: a save sends it only when edited here.
const communityUrlLastRead = ref('')
function rememberCommunityUrl() {
  communityUrlLastRead.value = (form.community_url ?? '').trim()
}
function communityUrlChange(): Partial<Pick<SettingsForm, 'community_url'>> {
  const value = (form.community_url ?? '').trim()
  return value !== communityUrlLastRead.value ? { community_url: value } : {}
}
// Visitor analytics IDs (normalized like the server: GA upper-case, Cloudflare lower-case) as last returned by the
// server: a save sends each only when edited here (the server keeps an omitted one).
const analyticsGaIdOf = () => (form.analytics_ga_measurement_id ?? '').trim().toUpperCase()
const analyticsCfTokenOf = () => (form.analytics_cf_beacon_token ?? '').trim().toLowerCase()
const analyticsLastRead = { ga: '', cf: '' }
function rememberAnalytics() {
  analyticsLastRead.ga = analyticsGaIdOf()
  analyticsLastRead.cf = analyticsCfTokenOf()
}
function analyticsChanges(): Partial<Pick<SettingsForm, 'analytics_ga_measurement_id' | 'analytics_cf_beacon_token'>> {
  const out: Partial<Pick<SettingsForm, 'analytics_ga_measurement_id' | 'analytics_cf_beacon_token'>> = {}
  if (analyticsGaIdOf() !== analyticsLastRead.ga) out.analytics_ga_measurement_id = analyticsGaIdOf()
  if (analyticsCfTokenOf() !== analyticsLastRead.cf) out.analytics_cf_beacon_token = analyticsCfTokenOf()
  return out
}
const marketFreePricingLastRead = ref(false)
function rememberMarketNumbers() {
  for (const key of MARKET_NUMBER_KEYS) marketLastRead[key] = form[key]
  marketEnabledLastRead.value = form.market_enabled
  marketFreePricingLastRead.value = form.market_free_pricing_enabled
}

/** The market keys whose value differs from what the server last returned (0 is a value, compared exactly). */
function marketChanges(): Partial<Pick<SettingsForm, MarketNumberKey | 'market_enabled' | 'market_free_pricing_enabled'>> {
  const out: Partial<Pick<SettingsForm, MarketNumberKey | 'market_enabled' | 'market_free_pricing_enabled'>> = {}
  if (form.market_enabled !== marketEnabledLastRead.value) out.market_enabled = form.market_enabled
  if (form.market_free_pricing_enabled !== marketFreePricingLastRead.value) out.market_free_pricing_enabled = form.market_free_pricing_enabled
  for (const key of MARKET_NUMBER_KEYS) if (form[key] !== marketLastRead[key]) out[key] = form[key]
  return out
}
/* ---------- Invite rewards ---------- */
const INVITE_REWARD_KEYS = ['invite_reward_enabled', 'invite_reward_amount_usd', 'invite_reward_threshold_usd', 'invite_reward_inviter_monthly_cap'] as const
type InviteRewardKey = (typeof INVITE_REWARD_KEYS)[number]
// The values as last returned by the server; a save sends only the ones edited here.
const inviteRewardLastRead: Partial<Pick<SettingsForm, InviteRewardKey>> = {}
/**
 * The server answered every invite reward key (start included). A missing key is unknown, never the form's
 * default: the block then shows nothing editable and a save sends no reward key.
 */
const inviteRewardKnown = ref(false)
function rememberInviteReward(from: object | null) {
  const answer = (from ?? {}) as Record<string, unknown>
  inviteRewardKnown.value =
    typeof answer.invite_reward_enabled === 'boolean' &&
    typeof answer.invite_reward_amount_usd === 'number' &&
    typeof answer.invite_reward_threshold_usd === 'number' &&
    typeof answer.invite_reward_inviter_monthly_cap === 'number' &&
    'invite_reward_since' in answer
  for (const key of INVITE_REWARD_KEYS) (inviteRewardLastRead as Record<string, unknown>)[key] = form[key]
}
function inviteRewardChanges(): Partial<Pick<SettingsForm, InviteRewardKey>> {
  if (!inviteRewardKnown.value) return {}
  const out: Record<string, unknown> = {}
  for (const key of INVITE_REWARD_KEYS) if (form[key] !== inviteRewardLastRead[key]) out[key] = form[key]
  return out as Partial<Pick<SettingsForm, InviteRewardKey>>
}
/** At most 2 decimals within [min, max] (the server's rule). */
function centsIn(v: unknown, min: number, max: number): boolean {
  return typeof v === 'number' && Number.isFinite(v) && v >= min && v <= max && Math.abs(v * 100 - Math.round(v * 100)) < 1e-6
}
/** Edited invite reward values must be valid; untouched ones are never sent. */
function validateInviteReward(): boolean {
  const changed = inviteRewardChanges()
  const bad =
    ('invite_reward_amount_usd' in changed && !centsIn(form.invite_reward_amount_usd, 0.01, 100)) ||
    ('invite_reward_threshold_usd' in changed && !centsIn(form.invite_reward_threshold_usd, 0, 1000)) ||
    ('invite_reward_inviter_monthly_cap' in changed && !validIntIn(form.invite_reward_inviter_monthly_cap, 1, 1000))
  if (bad) appStore.showError(t('admin.settings.registration.inviteRewardInvalid'))
  return !bad
}

rememberMarketNumbers()
rememberStatusPage()
rememberCommunityUrl()
rememberAnalytics()
rememberKeyResale()
rememberInviteReward(null)

/** Each market number: label and whether the server would accept it (0 is a value: cut rate and freeze days may be 0). */
function marketFieldChecks(): Array<{ key: MarketNumberKey; label: string; ok: boolean }> {
  return [
    { key: 'market_platform_cut_rate', label: t('market.settings.cutRate'), ok: validCutRate(form.market_platform_cut_rate) },
    { key: 'market_earning_freeze_days', label: t('market.settings.freezeDays'), ok: validIntIn(form.market_earning_freeze_days, 0, MARKET_FREEZE_DAYS_MAX) },
    { key: 'market_min_convert_usd', label: t('market.settings.minConvert'), ok: validMinConvert(form.market_min_convert_usd) },
    {
      key: 'market_mode_switch_cooldown_hours',
      label: t('market.settings.switchCooldown'),
      ok: validIntIn(form.market_mode_switch_cooldown_hours, 0, MARKET_SWITCH_COOLDOWN_MAX)
    },
    {
      key: 'market_ask_change_min_interval_minutes',
      label: t('market.settings.askChangeInterval'),
      ok: validIntIn(form.market_ask_change_min_interval_minutes, 0, MARKET_ASK_CHANGE_INTERVAL_MAX)
    }
  ]
}

/**
 * Like the hosted block: while the market is on, an invalid value blocks the
 * save with a message; while it is off, it never blocks other settings — each
 * invalid field (only that one) goes back to what the server last returned.
 */
function validateMarket(): boolean {
  const bad = marketFieldChecks().filter((c) => !c.ok)
  if (!bad.length) return true
  if (form.market_enabled) {
    appStore.showError(t('market.settings.invalidField', { field: bad[0].label }))
    return false
  }
  for (const c of bad) form[c.key] = marketLastRead[c.key]
  return true
}

/* ---------- Hosted self-onboarding ---------- */
const hostedProxies = ref<Proxy[]>([])
/** The proxy list could not be read (not the same as "there are no proxies"). */
const hostedProxiesFailed = ref(false)

const hostedExchangeProxyOptions = computed(() => {
  const options = [{ value: 0, label: t('admin.settings.hostedSelfOnboard.exchangeProxyNone') }]
  for (const p of hostedProxies.value) {
    options.push({ value: p.id, label: `${p.name} · ${p.protocol}://${p.host}:${p.port}` })
  }
  // A stored proxy that is no longer listed (deleted or inactive) still shows, by ID.
  const current = form.hosted_self_onboard_exchange_proxy_id
  if (current > 0 && !hostedProxies.value.some((p) => p.id === current)) {
    options.push({
      value: current,
      label: hostedProxiesFailed.value
        ? t('admin.settings.hostedSelfOnboard.exchangeProxyById', { id: current })
        : t('admin.settings.hostedSelfOnboard.exchangeProxyMissing', { id: current })
    })
  }
  return options
})

type HostedDefaultKey =
  | 'hosted_self_onboard_default_concurrency'
  | 'hosted_self_onboard_default_priority'
  | 'hosted_self_onboard_default_device_limit'
  | 'hosted_self_onboard_default_admissions_per_cycle'
  | 'hosted_self_onboard_default_interval_hours'

const hostedSelfOnboardDefaultFields = computed<Array<{ key: HostedDefaultKey; label: string; min: number; max: number }>>(() => [
  { key: 'hosted_self_onboard_default_concurrency', label: t('admin.hostedApplications.fields.concurrency'), ...APPROVE_LIMITS.concurrency },
  { key: 'hosted_self_onboard_default_priority', label: t('admin.hostedApplications.fields.priority'), ...APPROVE_LIMITS.priority },
  { key: 'hosted_self_onboard_default_device_limit', label: t('admin.hostedApplications.fields.deviceLimit'), ...APPROVE_LIMITS.carpool_device_limit },
  { key: 'hosted_self_onboard_default_admissions_per_cycle', label: t('admin.hostedApplications.fields.admissionsPerCycle'), ...APPROVE_LIMITS.carpool_admissions_per_cycle },
  { key: 'hosted_self_onboard_default_interval_hours', label: t('admin.hostedApplications.fields.intervalHours'), ...APPROVE_LIMITS.carpool_interval_hours }
])

const HOSTED_NUMBER_KEYS = [
  'hosted_self_onboard_exchange_proxy_id',
  'hosted_self_fee_rate',
  'hosted_self_onboard_default_concurrency',
  'hosted_self_onboard_default_priority',
  'hosted_self_onboard_default_device_limit',
  'hosted_self_onboard_default_admissions_per_cycle',
  'hosted_self_onboard_default_interval_hours'
] as const
type HostedNumberKey = (typeof HOSTED_NUMBER_KEYS)[number]
/** Hosted numbers as last read from (or saved to) the server. */
const hostedLastRead = reactive({} as Record<HostedNumberKey, number>)
function rememberHostedNumbers() {
  for (const key of HOSTED_NUMBER_KEYS) hostedLastRead[key] = form[key]
}
rememberHostedNumbers()

async function loadHostedProxies() {
  try {
    hostedProxies.value = (await adminAPI.proxies.getAll()) ?? []
    hostedProxiesFailed.value = false
  } catch (error) {
    console.error('Failed to load proxies:', error)
    hostedProxiesFailed.value = true
  }
}

const defaultSubscriptionGroupOptions = computed<DefaultSubscriptionGroupOption[]>(() =>
  subscriptionGroups.value.map((group) => ({
    value: group.id,
    label: group.name,
    description: group.description,
    platform: group.platform,
    subscriptionType: group.subscription_type,
    rate: group.rate_multiplier
  }))
)

const registrationEmailSuffixWhitelistSeparatorKeys = new Set([' ', ',', '，', 'Enter', 'Tab'])

function removeRegistrationEmailSuffixWhitelistTag(suffix: string) {
  registrationEmailSuffixWhitelistTags.value = registrationEmailSuffixWhitelistTags.value.filter(
    (item) => item !== suffix
  )
}

function addRegistrationEmailSuffixWhitelistTag(raw: string) {
  const suffix = normalizeRegistrationEmailSuffixDomain(raw)
  if (
    !isRegistrationEmailSuffixDomainValid(suffix) ||
    registrationEmailSuffixWhitelistTags.value.includes(suffix)
  ) {
    return
  }
  registrationEmailSuffixWhitelistTags.value = [
    ...registrationEmailSuffixWhitelistTags.value,
    suffix
  ]
}

function commitRegistrationEmailSuffixWhitelistDraft() {
  if (!registrationEmailSuffixWhitelistDraft.value) {
    return
  }
  addRegistrationEmailSuffixWhitelistTag(registrationEmailSuffixWhitelistDraft.value)
  registrationEmailSuffixWhitelistDraft.value = ''
}

function handleRegistrationEmailSuffixWhitelistDraftInput() {
  registrationEmailSuffixWhitelistDraft.value = normalizeRegistrationEmailSuffixDomain(
    registrationEmailSuffixWhitelistDraft.value
  )
}

function handleRegistrationEmailSuffixWhitelistDraftKeydown(event: KeyboardEvent) {
  if (event.isComposing) {
    return
  }

  if (registrationEmailSuffixWhitelistSeparatorKeys.has(event.key)) {
    event.preventDefault()
    commitRegistrationEmailSuffixWhitelistDraft()
    return
  }

  if (
    event.key === 'Backspace' &&
    !registrationEmailSuffixWhitelistDraft.value &&
    registrationEmailSuffixWhitelistTags.value.length > 0
  ) {
    registrationEmailSuffixWhitelistTags.value.pop()
  }
}

function handleRegistrationEmailSuffixWhitelistPaste(event: ClipboardEvent) {
  const text = event.clipboardData?.getData('text') || ''
  if (!text.trim()) {
    return
  }
  event.preventDefault()
  const tokens = parseRegistrationEmailSuffixWhitelistInput(text)
  for (const token of tokens) {
    addRegistrationEmailSuffixWhitelistTag(token)
  }
}

// LinuxDo OAuth redirect URL suggestion
const linuxdoRedirectUrlSuggestion = computed(() => {
  if (typeof window === 'undefined') return ''
  const origin =
    window.location.origin || `${window.location.protocol}//${window.location.host}`
  return `${origin}/api/v1/auth/oauth/linuxdo/callback`
})

async function setAndCopyLinuxdoRedirectUrl() {
  const url = linuxdoRedirectUrlSuggestion.value
  if (!url) return

  form.linuxdo_connect_redirect_url = url
  await copyToClipboard(url, t('admin.settings.linuxdo.redirectUrlSetAndCopied'))
}

// Custom menu item management
function addMenuItem() {
  form.custom_menu_items.push({
    id: '',
    label: '',
    icon_svg: '',
    url: '',
    visibility: 'user',
    sort_order: form.custom_menu_items.length,
  })
}

function removeMenuItem(index: number) {
  form.custom_menu_items.splice(index, 1)
  // Re-index sort_order
  form.custom_menu_items.forEach((item, i) => {
    item.sort_order = i
  })
}

function moveMenuItem(index: number, direction: -1 | 1) {
  const targetIndex = index + direction
  if (targetIndex < 0 || targetIndex >= form.custom_menu_items.length) return
  const items = form.custom_menu_items
  const temp = items[index]
  items[index] = items[targetIndex]
  items[targetIndex] = temp
  // Re-index sort_order
  items.forEach((item, i) => {
    item.sort_order = i
  })
}

function addAPIEndpoint() {
  form.api_endpoints.push({
    id: `endpoint-${Date.now()}-${form.api_endpoints.length}`,
    name: '',
    url: '',
    enabled: true
  })
}

function removeAPIEndpoint(index: number) {
  form.api_endpoints.splice(index, 1)
}

async function loadSettings() {
  const seq = ++settingsSeq
  loading.value = true
  settingsLoaded.value = false
  try {
    const settings = await adminAPI.settings.getSettings()
    if (seq !== settingsSeq) return
    // Never copies a value that would break the form (null arrays etc.); those keys are listed and block saving.
    settingsMissingKeys.value = applySettingsAnswer(form as unknown as Record<string, unknown>, settings)
    settingsSaveUnknown.value = false
    form.default_subscriptions = form.default_subscriptions
      .filter((item) => item.group_id > 0 && item.validity_days > 0)
      .map((item) => ({
        group_id: item.group_id,
        validity_days: item.validity_days
      }))
    registrationEmailSuffixWhitelistTags.value = normalizeRegistrationEmailSuffixDomains(
      form.registration_email_suffix_whitelist
    )
    registrationEmailSuffixWhitelistDraft.value = ''
    rememberHostedNumbers()
    rememberMarketNumbers()
    rememberStatusPage()
    rememberCommunityUrl()
    rememberAnalytics()
    rememberKeyResale()
    rememberInviteReward(settings)
    settingsLoaded.value = true
    form.smtp_password = ''
    form.turnstile_secret_key = ''
    form.linuxdo_connect_client_secret = ''
    form.google_oauth_client_secret = ''
    form.github_oauth_client_secret = ''
  } catch (error: any) {
    if (seq !== settingsSeq) return
    appStore.showError(
      t('admin.settings.failedToLoad') + ': ' + (error.message || t('common.unknownError'))
    )
  } finally {
    if (seq === settingsSeq) loading.value = false
  }
}

/** Reload after an unknown save outcome: the stored values replace the form (unsaved edits are lost). */
async function reloadSettingsDiscardingEdits() {
  if (!confirm(t('admin.settings.reloadDiscardsEdits'))) return
  const afterUnknownSave = settingsSaveUnknown.value
  await loadSettings()
  // The stored values are known again: derived displays (sidebar/header caches) follow them.
  if (afterUnknownSave && settingsLoaded.value && !settingsSaveUnknown.value) await refreshDerivedSettings()
}

/** Sidebar/header and other pages read cached settings: refresh them after any write, whatever its outcome. */
async function refreshDerivedSettings() {
  try {
    await appStore.fetchPublicSettings(true)
  } catch (error) {
    console.error('Failed to refresh public settings:', error)
  }
  try {
    await adminSettingsStore.fetch(true)
  } catch (error) {
    console.error('Failed to refresh admin settings cache:', error)
  }
}

async function loadSubscriptionGroups() {
  try {
    const groups = await adminAPI.groups.getAll()
    subscriptionGroups.value = groups.filter(
      (group) => group.subscription_type === 'subscription' && group.status === 'active'
    )
  } catch (error) {
    console.error('Failed to load subscription groups:', error)
    subscriptionGroups.value = []
  }
}

function addDefaultSubscription() {
  if (subscriptionGroups.value.length === 0) return
  const existing = new Set(form.default_subscriptions.map((item) => item.group_id))
  const candidate = subscriptionGroups.value.find((group) => !existing.has(group.id))
  if (!candidate) return
  form.default_subscriptions.push({
    group_id: candidate.id,
    validity_days: 30
  })
}

function removeDefaultSubscription(index: number) {
  form.default_subscriptions.splice(index, 1)
}

function isOptionalHttpUrlValid(value: string | null | undefined): boolean {
  const normalized = (value || '').trim()
  if (!normalized) return true

  try {
    const parsed = new URL(normalized)
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && !!parsed.hostname
  } catch {
    return false
  }
}

function validateUrlSettings(): boolean {
  const fields: Array<{ label: string; value: string | null | undefined }> = [
    { label: t('admin.settings.registration.frontendUrl'), value: form.frontend_url },
    { label: t('admin.settings.linuxdo.redirectUrl'), value: form.linuxdo_connect_redirect_url },
    { label: t('admin.settings.site.docUrl'), value: form.doc_url },
    { label: t('admin.settings.purchase.url'), value: form.purchase_subscription_url }
  ]

  form.custom_menu_items.forEach((item, index) => {
    fields.push({
      label: `${t('admin.settings.customMenu.url')} #${index + 1}`,
      value: item.url
    })
  })

  const invalidField = fields.find((field) => !isOptionalHttpUrlValid(field.value))
  if (!invalidField) return true

  appStore.showError(t('admin.settings.invalidUrl', { field: invalidField.label }))
  return false
}

/** The community link, when edited: https only (the server checks the rest and answers with the reason). */
function validateCommunityUrl(): boolean {
  const value = communityUrlChange().community_url
  if (value === undefined || value === '' || /^https:\/\/[^\s/\\]/.test(value)) return true
  appStore.showError(t('admin.settings.site.communityUrlInvalid'))
  return false
}

/** The analytics IDs, when edited: the same formats the server accepts ('' turns one off). */
function validateAnalytics(): boolean {
  const changes = analyticsChanges()
  const ga = changes.analytics_ga_measurement_id
  if (ga !== undefined && ga !== '' && !/^G-[A-Z0-9]{4,20}$/.test(ga)) {
    appStore.showError(t('admin.settings.site.analyticsGaIdInvalid'))
    return false
  }
  const cf = changes.analytics_cf_beacon_token
  if (cf !== undefined && cf !== '' && !/^[a-f0-9]{32}$/.test(cf)) {
    appStore.showError(t('admin.settings.site.analyticsCfTokenInvalid'))
    return false
  }
  return true
}

/** Each hosted number field: its label and whether the backend would accept its current value on its own. */
function hostedFieldChecks(): Array<{ key: HostedNumberKey; label: string; ok: boolean }> {
  const int = (v: unknown, min: number, max: number) => typeof v === 'number' && Number.isInteger(v) && v >= min && v <= max
  return [
    {
      key: 'hosted_self_onboard_exchange_proxy_id',
      label: t('admin.settings.hostedSelfOnboard.exchangeProxy'),
      ok: int(form.hosted_self_onboard_exchange_proxy_id, 0, Number.MAX_SAFE_INTEGER)
    },
    { key: 'hosted_self_fee_rate', label: t('admin.settings.hostedSelfOnboard.feeRate'), ok: validHostedFeeRate(form.hosted_self_fee_rate) },
    ...hostedSelfOnboardDefaultFields.value.map((f) => ({ key: f.key, label: f.label, ok: int(form[f.key], f.min, f.max) }))
  ]
}

const admissionsExceedDevices = () =>
  form.hosted_self_onboard_default_admissions_per_cycle > form.hosted_self_onboard_default_device_limit

/** The first hosted field the backend would reject (an i18n message), or '' when all are valid. */
function hostedSelfOnboardProblem(): string {
  const bad = hostedFieldChecks().find((c) => !c.ok)
  if (bad?.key === 'hosted_self_fee_rate') return t('admin.settings.hostedSelfOnboard.invalidFeeRate', { max: HOSTED_FEE_RATE_MAX })
  if (bad) return t('admin.settings.hostedSelfOnboard.invalidDefault', { field: bad.label })
  if (admissionsExceedDevices()) {
    return t('admin.settings.hostedSelfOnboard.invalidDefault', { field: t('admin.hostedApplications.fields.admissionsPerCycle') })
  }
  return ''
}

/**
 * The hosted block is part of the full-object save, and the backend rejects
 * any out-of-range value it receives. While the switch is on, a problem
 * blocks the save with a message. While it is off, the block never blocks
 * saving other settings: each invalid field (only that field) goes back to
 * what the server last returned, legal edits are kept; if admissions per
 * cycle then exceed the device limit, admissions go back first, then the
 * device limit.
 */
function validateHostedSelfOnboard(): boolean {
  const problem = hostedSelfOnboardProblem()
  if (!problem) return true
  if (form.hosted_self_onboard_enabled) {
    appStore.showError(problem)
    return false
  }
  for (const c of hostedFieldChecks()) if (!c.ok) form[c.key] = hostedLastRead[c.key]
  if (admissionsExceedDevices()) form.hosted_self_onboard_default_admissions_per_cycle = hostedLastRead.hosted_self_onboard_default_admissions_per_cycle
  if (admissionsExceedDevices()) form.hosted_self_onboard_default_device_limit = hostedLastRead.hosted_self_onboard_default_device_limit
  return true
}

async function saveSettings() {
  // A full-object save from a form that never loaded would write defaults over every stored setting.
  if (!settingsLoaded.value || loading.value) {
    appStore.showError(t('admin.settings.notLoadedNoSave'))
    return
  }
  // The last save may already be stored, or the form shows defaults for keys the server did not send.
  if (settingsSaveUnknown.value) {
    appStore.showError(t('admin.settings.saveUnknown'))
    return
  }
  if (settingsMissingKeys.value.length > 0) {
    appStore.showError(t('admin.settings.missingFields', { fields: settingsMissingKeys.value.join(', ') }))
    return
  }
  if (saving.value) return
  if (!validateUrlSettings()) return
  if (!validateCommunityUrl()) return
  if (!validateAnalytics()) return
  if (!validateHostedSelfOnboard()) return
  if (!validateMarket()) return
  if (!validateInviteReward()) return

  saving.value = true
  try {
    const normalizedDefaultSubscriptions = form.default_subscriptions
      .filter((item) => item.group_id > 0 && item.validity_days > 0)
      .map((item: DefaultSubscriptionSetting) => ({
        group_id: item.group_id,
        validity_days: Math.min(36500, Math.max(1, Math.floor(item.validity_days)))
      }))

    const seenGroupIDs = new Set<number>()
    const duplicateDefaultSubscription = normalizedDefaultSubscriptions.find((item) => {
      if (seenGroupIDs.has(item.group_id)) {
        return true
      }
      seenGroupIDs.add(item.group_id)
      return false
    })
    if (duplicateDefaultSubscription) {
      appStore.showError(
        t('admin.settings.defaults.defaultSubscriptionsDuplicate', {
          groupId: duplicateDefaultSubscription.group_id
        })
      )
      return
    }

    const payload: UpdateSettingsRequest = {
      registration_enabled: form.registration_enabled,
      email_verify_enabled: form.email_verify_enabled,
      registration_email_suffix_whitelist: registrationEmailSuffixWhitelistTags.value.map(
        (suffix) => `@${suffix}`
      ),
      promo_code_enabled: form.promo_code_enabled,
      invitation_code_enabled: form.invitation_code_enabled,
      invitation_code_hint: form.invitation_code_hint,
      user_invite_enabled: form.user_invite_enabled,
      user_invite_max_unused: form.user_invite_max_unused,
      user_invite_max_total: form.user_invite_max_total,
      user_invite_max_per_week: form.user_invite_max_per_week,
      // Only the invite reward values edited here: a stale tab never writes old values (or the switch) back.
      ...inviteRewardChanges(),
      redeem_purchase_enabled: form.redeem_purchase_enabled,
      redeem_purchase_min_amount: form.redeem_purchase_min_amount,
      redeem_purchase_max_amount: form.redeem_purchase_max_amount,
      redeem_purchase_window_max_amount: form.redeem_purchase_window_max_amount,
      redeem_purchase_window_max_count: form.redeem_purchase_window_max_count,
      password_reset_enabled: form.password_reset_enabled,
      totp_enabled: form.totp_enabled,
      default_balance: form.default_balance,
      default_concurrency: form.default_concurrency,
      default_subscriptions: normalizedDefaultSubscriptions,
      site_name: form.site_name,
      site_logo: form.site_logo,
      site_subtitle: form.site_subtitle,
      api_base_url: form.api_base_url,
      api_endpoints: form.api_endpoints,
      contact_info: form.contact_info,
      doc_url: form.doc_url,
      home_content: form.home_content,
      backend_mode_enabled: form.backend_mode_enabled,
      hide_ccs_import_button: form.hide_ccs_import_button,
      custom_menu_items: form.custom_menu_items,
      frontend_url: form.frontend_url,
      smtp_host: form.smtp_host,
      smtp_port: form.smtp_port,
      smtp_username: form.smtp_username,
      smtp_password: form.smtp_password || undefined,
      smtp_from_email: form.smtp_from_email,
      smtp_from_name: form.smtp_from_name,
      smtp_use_tls: form.smtp_use_tls,
      turnstile_enabled: form.turnstile_enabled,
      turnstile_site_key: form.turnstile_site_key,
      turnstile_secret_key: form.turnstile_secret_key || undefined,
      linuxdo_connect_enabled: form.linuxdo_connect_enabled,
      linuxdo_connect_client_id: form.linuxdo_connect_client_id,
      linuxdo_connect_client_secret: form.linuxdo_connect_client_secret || undefined,
      linuxdo_connect_redirect_url: form.linuxdo_connect_redirect_url,
      google_oauth_enabled: form.google_oauth_enabled,
      google_oauth_client_id: form.google_oauth_client_id,
      google_oauth_client_secret: form.google_oauth_client_secret || undefined,
      github_oauth_enabled: form.github_oauth_enabled,
      github_oauth_client_id: form.github_oauth_client_id,
      github_oauth_client_secret: form.github_oauth_client_secret || undefined,
      enable_model_fallback: form.enable_model_fallback,
      fallback_model_anthropic: form.fallback_model_anthropic,
      fallback_model_openai: form.fallback_model_openai,
      min_claude_code_version: form.min_claude_code_version,
      max_claude_code_version: form.max_claude_code_version,
      codex_version_gate_enabled: form.codex_version_gate_enabled,
      codex_min_version: form.codex_min_version,
      codex_max_version: form.codex_max_version,
      codex_fixed_ua_version: form.codex_fixed_ua_version,
      allow_ungrouped_key_scheduling: form.allow_ungrouped_key_scheduling,
      maintenance_mode_enabled: form.maintenance_mode_enabled,
      maintenance_message: form.maintenance_message,
      client_brand_name: form.client_brand_name,
      client_setup_command: form.client_setup_command,
      aitp_install_code_enabled: form.aitp_install_code_enabled,
      // Only when edited here: the server keeps an omitted switch (a stale tab never writes it back).
      ...(form.status_page_enabled !== statusPageLastRead.value ? { status_page_enabled: form.status_page_enabled } : {}),
      ...(form.status_availability_enabled !== statusAvailabilityLastRead.value
        ? { status_availability_enabled: form.status_availability_enabled }
        : {}),
      // Same for the resale switch: an unchanged value is never sent back.
      ...(form.key_resale_enabled !== keyResaleLastRead.value ? { key_resale_enabled: form.key_resale_enabled } : {}),
      // Same for the community link: an untouched field is never sent, so it is never cleared by a save.
      ...communityUrlChange(),
      // Same for the analytics IDs.
      ...analyticsChanges(),
      hosted_self_onboard_enabled: form.hosted_self_onboard_enabled,
      hosted_self_onboard_exchange_proxy_id: form.hosted_self_onboard_exchange_proxy_id,
      hosted_self_fee_rate: form.hosted_self_fee_rate,
      hosted_self_onboard_default_concurrency: form.hosted_self_onboard_default_concurrency,
      hosted_self_onboard_default_priority: form.hosted_self_onboard_default_priority,
      hosted_self_onboard_default_device_limit: form.hosted_self_onboard_default_device_limit,
      hosted_self_onboard_default_admissions_per_cycle: form.hosted_self_onboard_default_admissions_per_cycle,
      hosted_self_onboard_default_interval_hours: form.hosted_self_onboard_default_interval_hours,
      ...(form.hosted_self_onboard_auto_approve_enabled !== hostedAutoApproveLastRead.value
        ? { hosted_self_onboard_auto_approve_enabled: form.hosted_self_onboard_auto_approve_enabled }
        : {}),
      // Only the market keys edited here: the server keeps omitted ones, so a stale tab never writes old values back.
      ...marketChanges()
    }
    const seq = ++settingsSeq
    let updated: SystemSettings
    try {
      updated = await adminAPI.settings.updateSettings(payload)
    } catch (error: any) {
      if (seq !== settingsSeq) return
      if (isDefiniteRejection(error)) {
        // Refused: nothing was stored; keep the form and the edits as they are.
        appStore.showError(
          t('admin.settings.failedToSave') + ': ' + (error.message || t('common.unknownError'))
        )
        return
      }
      // No definite answer: the server may have stored it. Never save this form again before a reload.
      settingsSaveUnknown.value = true
      appStore.showError(t('admin.settings.saveUnknown'))
      void refreshDerivedSettings()
      return
    }
    if (seq !== settingsSeq) return
    settingsMissingKeys.value = applySettingsAnswer(form as unknown as Record<string, unknown>, updated)
    registrationEmailSuffixWhitelistTags.value = normalizeRegistrationEmailSuffixDomains(
      form.registration_email_suffix_whitelist
    )
    registrationEmailSuffixWhitelistDraft.value = ''
    rememberHostedNumbers()
    rememberMarketNumbers()
    rememberStatusPage()
    rememberCommunityUrl()
    rememberAnalytics()
    rememberKeyResale()
    rememberInviteReward(updated)
    form.smtp_password = ''
    form.turnstile_secret_key = ''
    form.linuxdo_connect_client_secret = ''
    form.google_oauth_client_secret = ''
    form.github_oauth_client_secret = ''
    // Refresh cached settings so sidebar/header update immediately
    await refreshDerivedSettings()
    appStore.showSuccess(t('admin.settings.settingsSaved'))
    if (settingsMissingKeys.value.length > 0) {
      appStore.showError(t('admin.settings.missingFields', { fields: settingsMissingKeys.value.join(', ') }))
    }
  } catch (error: any) {
    appStore.showError(
      t('admin.settings.failedToSave') + ': ' + (error.message || t('common.unknownError'))
    )
  } finally {
    saving.value = false
  }
}

async function testSmtpConnection() {
  testingSmtp.value = true
  try {
    const result = await adminAPI.settings.testSmtpConnection({
      smtp_host: form.smtp_host,
      smtp_port: form.smtp_port,
      smtp_username: form.smtp_username,
      smtp_password: form.smtp_password,
      smtp_use_tls: form.smtp_use_tls
    })
    // API returns { message: "..." } on success, errors are thrown as exceptions
    appStore.showSuccess(result.message || t('admin.settings.smtpConnectionSuccess'))
  } catch (error: any) {
    appStore.showError(
      t('admin.settings.failedToTestSmtp') + ': ' + (error.message || t('common.unknownError'))
    )
  } finally {
    testingSmtp.value = false
  }
}

async function sendTestEmail() {
  if (!testEmailAddress.value) {
    appStore.showError(t('admin.settings.testEmail.enterRecipientHint'))
    return
  }

  sendingTestEmail.value = true
  try {
    const result = await adminAPI.settings.sendTestEmail({
      email: testEmailAddress.value,
      smtp_host: form.smtp_host,
      smtp_port: form.smtp_port,
      smtp_username: form.smtp_username,
      smtp_password: form.smtp_password,
      smtp_from_email: form.smtp_from_email,
      smtp_from_name: form.smtp_from_name,
      smtp_use_tls: form.smtp_use_tls
    })
    // API returns { message: "..." } on success, errors are thrown as exceptions
    appStore.showSuccess(result.message || t('admin.settings.testEmailSent'))
  } catch (error: any) {
    appStore.showError(
      t('admin.settings.failedToSendTestEmail') + ': ' + (error.message || t('common.unknownError'))
    )
  } finally {
    sendingTestEmail.value = false
  }
}

// Admin API Key 方法
async function loadAdminApiKey() {
  const seq = ++adminApiKeySeq
  adminApiKeyState.value = 'loading'
  try {
    const status = await adminAPI.settings.getAdminApiKey()
    if (seq !== adminApiKeySeq) return
    if (typeof status?.exists !== 'boolean') {
      // An answer without "exists" says nothing about the key: unknown, never "not configured".
      adminApiKeyUnknownReason.value = 'read'
      adminApiKeyState.value = 'unknown'
      return
    }
    adminApiKeyMasked.value = status.exists ? status.masked_key ?? '' : ''
    adminApiKeyState.value = status.exists ? 'configured' : 'absent'
  } catch (error: any) {
    if (seq !== adminApiKeySeq) return
    console.error('Failed to load admin API key status:', error)
    adminApiKeyUnknownReason.value = 'read'
    adminApiKeyState.value = 'unknown'
  }
}

/** A key write failed: a refusal keeps the state; no definite answer makes it unknown (re-read only). */
function adminApiKeyWriteFailed(error: any) {
  if (isDefiniteRejection(error)) {
    appStore.showError(error?.message || t('common.error'))
    return
  }
  newAdminApiKey.value = ''
  adminApiKeyUnknownReason.value = 'write'
  adminApiKeyState.value = 'unknown'
  appStore.showError(t('admin.settings.adminApiKey.outcomeUnknown'))
}

function adminApiKeyWritten(key: string) {
  newAdminApiKey.value = key
  adminApiKeyMasked.value = key.substring(0, 10) + '...' + key.slice(-4)
  adminApiKeyState.value = 'configured'
  appStore.showSuccess(t('admin.settings.adminApiKey.keyGenerated'))
}

/** Only offered when the server said no key exists; the server refuses it (409) if one exists by now. */
async function createAdminApiKey() {
  if (adminApiKeyState.value !== 'absent' || adminApiKeyOperating.value) return
  const seq = ++adminApiKeySeq
  adminApiKeyOperating.value = true
  try {
    const result = await adminAPI.settings.createAdminApiKey()
    if (seq !== adminApiKeySeq) return
    adminApiKeyWritten(result.key)
  } catch (error: any) {
    if (seq !== adminApiKeySeq) return
    if (error?.status === 409) {
      appStore.showError(t('admin.settings.adminApiKey.alreadyExists'))
      void loadAdminApiKey()
      return
    }
    adminApiKeyWriteFailed(error)
  } finally {
    adminApiKeyOperating.value = false
  }
}

/** Replaces the configured key: only from the configured state and only after a confirm. */
async function regenerateAdminApiKey() {
  if (adminApiKeyState.value !== 'configured' || adminApiKeyOperating.value) return
  if (!confirm(t('admin.settings.adminApiKey.regenerateConfirm'))) return
  const seq = ++adminApiKeySeq
  adminApiKeyOperating.value = true
  try {
    const result = await adminAPI.settings.regenerateAdminApiKey()
    if (seq !== adminApiKeySeq) return
    adminApiKeyWritten(result.key)
  } catch (error: any) {
    if (seq !== adminApiKeySeq) return
    adminApiKeyWriteFailed(error)
  } finally {
    adminApiKeyOperating.value = false
  }
}

async function deleteAdminApiKey() {
  if (adminApiKeyState.value !== 'configured' || adminApiKeyOperating.value) return
  if (!confirm(t('admin.settings.adminApiKey.deleteConfirm'))) return
  const seq = ++adminApiKeySeq
  adminApiKeyOperating.value = true
  try {
    await adminAPI.settings.deleteAdminApiKey()
    if (seq !== adminApiKeySeq) return
    adminApiKeyState.value = 'absent'
    adminApiKeyMasked.value = ''
    newAdminApiKey.value = ''
    appStore.showSuccess(t('admin.settings.adminApiKey.keyDeleted'))
  } catch (error: any) {
    if (seq !== adminApiKeySeq) return
    adminApiKeyWriteFailed(error)
  } finally {
    adminApiKeyOperating.value = false
  }
}

function copyNewKey() {
  navigator.clipboard
    .writeText(newAdminApiKey.value)
    .then(() => {
      appStore.showSuccess(t('admin.settings.adminApiKey.keyCopied'))
    })
    .catch(() => {
      appStore.showError(t('common.copyFailed'))
    })
}

// Overload Cooldown 方法
async function loadOverloadCooldownSettings() {
  const seq = ++overloadCooldownSeq
  overloadCooldownLoading.value = true
  try {
    const settings = await adminAPI.settings.getOverloadCooldownSettings()
    if (seq !== overloadCooldownSeq) return
    overloadCooldownSaveUnknown.value = false
    overloadCooldownMissingKeys.value = missingOverloadCooldownKeys(settings)
    if (overloadCooldownMissingKeys.value.length > 0) {
      // Never show (and later save) the built-in defaults for a value the server did not send.
      overloadCooldownLoaded.value = false
      return
    }
    Object.assign(overloadCooldownForm, settings)
    overloadCooldownLoaded.value = true
  } catch (error: any) {
    if (seq !== overloadCooldownSeq) return
    overloadCooldownLoaded.value = false
    overloadCooldownMissingKeys.value = []
    console.error('Failed to load overload cooldown settings:', error)
  } finally {
    if (seq === overloadCooldownSeq) overloadCooldownLoading.value = false
  }
}

function reloadOverloadCooldownSettings() {
  if (overloadCooldownSaveUnknown.value && !confirm(t('admin.settings.reloadDiscardsEdits'))) return
  void loadOverloadCooldownSettings()
}

async function saveOverloadCooldownSettings() {
  // Never write the built-in defaults over a value that could not be read.
  if (!overloadCooldownLoaded.value || overloadCooldownLoading.value) {
    appStore.showError(t('admin.settings.notLoadedNoSave'))
    return
  }
  if (overloadCooldownSaving.value) return
  // One snapshot per submit.
  const request = {
    enabled: overloadCooldownForm.enabled,
    cooldown_minutes: overloadCooldownForm.cooldown_minutes
  }
  const seq = ++overloadCooldownSeq
  overloadCooldownSaving.value = true
  try {
    const updated = await adminAPI.settings.updateOverloadCooldownSettings(request)
    if (seq !== overloadCooldownSeq) return
    overloadCooldownMissingKeys.value = missingOverloadCooldownKeys(updated)
    if (overloadCooldownMissingKeys.value.length > 0) {
      // Saved, but the answer does not say what is stored now: hide the form until a reload.
      overloadCooldownLoaded.value = false
      appStore.showError(t('admin.settings.missingFields', { fields: overloadCooldownMissingKeys.value.join(', ') }))
      return
    }
    Object.assign(overloadCooldownForm, updated)
    appStore.showSuccess(t('admin.settings.overloadCooldown.saved'))
  } catch (error: any) {
    if (seq !== overloadCooldownSeq) return
    if (isDefiniteRejection(error)) {
      appStore.showError(
        t('admin.settings.overloadCooldown.saveFailed') + ': ' + (error.message || t('common.unknownError'))
      )
      return
    }
    overloadCooldownSaveUnknown.value = true
    overloadCooldownLoaded.value = false
    appStore.showError(t('admin.settings.overloadCooldown.saveUnknown'))
  } finally {
    overloadCooldownSaving.value = false
  }
}

onMounted(() => {
  loadSettings()
  loadSubscriptionGroups()
  loadHostedProxies()
  loadAdminApiKey()
  loadOverloadCooldownSettings()
})
</script>

<style scoped>
@reference "../../style.css";

.default-sub-group-select :deep(.select-trigger) {
  @apply h-[42px];
}

.default-sub-delete-btn {
  @apply h-[42px];
}

/* ============ Settings Tab Navigation ============ */

/* Scroll container: thin scrollbar on PC, auto-hide on mobile */
.settings-tabs-scroll {
  scrollbar-width: thin;
  scrollbar-color: transparent transparent;
}
.settings-tabs-scroll:hover {
  scrollbar-color: rgb(0 0 0 / 0.15) transparent;
}
:root.dark .settings-tabs-scroll:hover {
  scrollbar-color: rgb(255 255 255 / 0.2) transparent;
}
.settings-tabs-scroll::-webkit-scrollbar {
  height: 3px;
}
.settings-tabs-scroll::-webkit-scrollbar-track {
  background: transparent;
}
.settings-tabs-scroll::-webkit-scrollbar-thumb {
  background: transparent;
  border-radius: 3px;
}
.settings-tabs-scroll:hover::-webkit-scrollbar-thumb {
  background: rgb(0 0 0 / 0.15);
}
:root.dark .settings-tabs-scroll:hover::-webkit-scrollbar-thumb {
  background: rgb(255 255 255 / 0.2);
}

.settings-tabs {
  @apply inline-flex min-w-full gap-0.5 rounded-2xl
         border border-gray-100 bg-white/80 p-1 backdrop-blur-sm
         dark:border-dark-700/50 dark:bg-dark-800/80;
  box-shadow: 0 1px 3px rgb(0 0 0 / 0.04), 0 1px 2px rgb(0 0 0 / 0.02);
}

@media (min-width: 640px) {
  .settings-tabs {
    @apply flex;
  }
}

.settings-tab {
  @apply relative flex flex-1 items-center justify-center gap-1.5
         whitespace-nowrap rounded-xl px-2.5 py-2
         text-sm font-medium
         text-gray-500 dark:text-dark-400
         transition-all duration-200 ease-out;
}

.settings-tab:hover:not(.settings-tab-active) {
  @apply text-gray-700 dark:text-gray-300;
  background: rgb(0 0 0 / 0.03);
}

:root.dark .settings-tab:hover:not(.settings-tab-active) {
  background: rgb(255 255 255 / 0.04);
}

.settings-tab-active {
  @apply text-primary-600 dark:text-primary-400;
  background: linear-gradient(135deg, rgba(20, 184, 166, 0.08), rgba(20, 184, 166, 0.03));
  box-shadow: 0 1px 2px rgba(20, 184, 166, 0.1);
}

:root.dark .settings-tab-active {
  background: linear-gradient(135deg, rgba(45, 212, 191, 0.12), rgba(45, 212, 191, 0.05));
  box-shadow: 0 1px 3px rgb(0 0 0 / 0.25);
}

.settings-tab-icon {
  @apply flex h-6 w-6 items-center justify-center rounded-lg
         transition-all duration-200;
}

.settings-tab-active .settings-tab-icon {
  @apply bg-primary-500/15 text-primary-600
         dark:bg-primary-400/15 dark:text-primary-400;
}
</style>

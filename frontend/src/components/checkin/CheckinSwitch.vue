<template>
  <div class="card flex flex-wrap items-start justify-between gap-3 p-4">
    <div class="min-w-0 flex-1">
      <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('checkin.switchTitle') }}</h3>
      <p class="mt-0.5 max-w-3xl text-xs text-gray-500 dark:text-dark-400">{{ t('checkin.switchHint') }}</p>
      <p v-if="failed" role="alert" class="mt-2 text-xs text-red-600 dark:text-red-400">
        {{ t('checkin.switchLoadFailed') }}
        <button type="button" data-testid="checkin-switch-retry" class="ml-2 underline" @click="load">
          {{ t('checkin.retry') }}
        </button>
      </p>
    </div>
    <div class="flex shrink-0 items-center gap-2">
      <span v-if="enabled !== undefined" class="text-xs text-gray-500 dark:text-dark-400">
        {{ t(enabled ? 'admin.tierConfig.switchEnabled' : 'admin.tierConfig.switchDisabled') }}
      </span>
      <Toggle
        data-testid="checkin-switch"
        :aria-label="t('checkin.switchTitle')"
        :model-value="enabled === true"
        :disabled="enabled === undefined || saving"
        @update:model-value="save"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { checkinAPI } from '@/api/checkin'
import Toggle from '@/components/common/Toggle.vue'
import { useAppStore } from '@/stores/app'

const { t } = useI18n()
const app = useAppStore()
const enabled = ref<boolean>()
const failed = ref(false)
const saving = ref(false)

async function load() {
  failed.value = false
  try {
    const result = await checkinAPI.getSwitch()
    if (typeof result.enabled !== 'boolean') throw new Error('Invalid check-in switch')
    enabled.value = result.enabled
  } catch {
    failed.value = true
  }
}

async function save(value: boolean) {
  if (saving.value || enabled.value === undefined) return
  saving.value = true
  try {
    const result = await checkinAPI.saveSwitch(value)
    if (result.enabled !== value) throw new Error('Invalid check-in switch')
    enabled.value = value
    if (app.cachedPublicSettings) app.cachedPublicSettings.user_checkin_enabled = value
    // 首次刷新可能复用保存前发起的公开设置请求。
    let settings = await app.fetchPublicSettings(true)
    if (settings && settings.user_checkin_enabled !== value) {
      settings = await app.fetchPublicSettings(true)
    }
    if (settings?.user_checkin_enabled !== value) {
      if (app.cachedPublicSettings) app.cachedPublicSettings.user_checkin_enabled = value
      app.showError(t('checkin.switchRefreshFailed'))
      return
    }
    app.showSuccess(t(value ? 'checkin.switchOn' : 'checkin.switchOff'))
  } catch {
    app.showError(t('checkin.switchSaveFailed'))
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <button
    v-if="visible"
    v-bind="$attrs"
    type="button"
    class="inline-flex h-9 shrink-0 items-center justify-center gap-1.5 rounded-lg px-2 text-sm font-medium transition-colors hover:bg-gray-400/15"
    :title="t('checkin.title')"
    :aria-label="t('checkin.title')"
    aria-haspopup="dialog"
    @click="open"
  >
    <Icon name="calendar" size="md" />
    <span v-if="!iconOnly" class="hidden sm:inline">{{ t('checkin.entry') }}</span>
  </button>
  <BaseDialog v-if="visible" :show="shown" :title="t('checkin.title')" width="narrow" @close="shown = false">
    <div class="space-y-4 text-sm text-gray-700 dark:text-dark-200">
      <template v-if="status">
        <div class="rounded-xl bg-primary-50 p-4 dark:bg-primary-900/25">
          <div class="flex items-center justify-between gap-2">
            <span>{{ t('checkin.monthly') }}</span>
            <strong class="text-xl tabular-nums text-primary-700 dark:text-primary-300">
              {{ money(status.monthly_cents) }}
            </strong>
          </div>
          <p v-if="status.today" class="mt-2 flex items-center gap-1.5">
            <Icon name="checkCircle" size="sm" />
            {{ t('checkin.today', { amount: money(status.today.amount_cents) }) }}
          </p>
          <p v-else-if="status.blocked_reason" class="mt-2">{{ reasonLabel(status.blocked_reason) }}</p>
          <button
            v-else
            type="button"
            data-testid="checkin-sign"
            class="btn btn-primary mt-3 w-full"
            :disabled="busy"
            @click="submit('sign')"
          >{{ t('checkin.entry') }}</button>
        </div>
        <CheckinPending />
      </template>
      <p v-else-if="busy">{{ t('common.loading') }}</p>
      <p v-if="message" role="status">{{ message }}</p>
      <p v-if="error" role="alert" class="text-red-600 dark:text-red-400">{{ error }}</p>
      <button v-if="!status && !busy" class="btn btn-secondary" @click="open">{{ t('checkin.retry') }}</button>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores/app'
import CheckinPending from './CheckinPending.vue'
import { money, useCheckin } from './useCheckin'

const { t } = useI18n()
defineOptions({ inheritAttrs: false })
defineProps<{ iconOnly?: boolean }>()
const app = useAppStore()
const { userID, busy, status, message, error, reasonLabel, load, submit } = useCheckin()
const visible = computed(() => !!userID.value && app.cachedPublicSettings?.user_checkin_enabled === true)
const shown = ref(false)
watch([visible, userID], () => { shown.value = false })

function open() {
  shown.value = true
  void load()
}
</script>

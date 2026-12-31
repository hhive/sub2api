<template>
  <BaseDialog
    :show="true"
    :title="t('checkin.config', { name: tierName })"
    width="narrow"
    @close="close"
  >
    <p v-if="loading">{{ t('common.loading') }}</p>
    <form v-else-if="loaded" class="space-y-4" @submit.prevent="save">
      <div class="flex items-center justify-between gap-2">
        <span class="text-sm font-medium">{{ t('checkin.enabled') }}</span>
        <Toggle v-model="enabled" :aria-label="t('checkin.enabled')" :disabled="saving" />
      </div>
      <fieldset v-if="enabled" class="grid grid-cols-2 gap-4" :disabled="saving">
        <label v-for="key in amountFields" :key="key" class="block text-sm">
          {{ t(`checkin.${key}`) }}
          <input
            v-model="amounts[key]"
            class="input mt-1 w-full"
            :name="key"
            inputmode="decimal"
            type="text"
            required
          />
        </label>
        <label class="block text-sm">
          {{ t('checkin.validity_days') }}
          <input v-model.number="days" class="input mt-1 w-full" name="validity_days" type="number" min="1" max="36500" required />
        </label>
        <p class="col-span-2 text-xs text-gray-500 dark:text-dark-400">{{ t('checkin.hint') }}</p>
      </fieldset>
      <div class="flex justify-end gap-2">
        <button type="button" class="btn btn-secondary" :disabled="saving" @click="close">{{ t('common.cancel') }}</button>
        <button type="submit" class="btn btn-primary" :disabled="saving">{{ t('common.save') }}</button>
      </div>
    </form>
    <p v-if="error" role="alert" class="mt-3 text-sm text-red-600 dark:text-red-400">{{ error }}</p>
  </BaseDialog>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { checkinAPI } from '@/api/checkin'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Toggle from '@/components/common/Toggle.vue'

const props = defineProps<{ tierId: number; tierName: string }>()
const emit = defineEmits<{ close: []; saved: [] }>()
const { t } = useI18n()
const amountFields = ['min_cents', 'max_cents', 'monthly_cap_cents'] as const
const amounts = reactive({ min_cents: '', max_cents: '', monthly_cap_cents: '' })
const enabled = ref(false)
const days = ref<number | ''>('')
const loading = ref(true)
const loaded = ref(false)
const saving = ref(false)
const error = ref('')

onMounted(async () => {
  try {
    const cfg = await checkinAPI.config(props.tierId)
    enabled.value = cfg.enabled
    for (const key of amountFields) amounts[key] = cfg[key] ? (cfg[key] / 100).toFixed(2) : ''
    days.value = cfg.validity_days || ''
    loaded.value = true
  } catch {
    error.value = t('checkin.CHECKIN_UNAVAILABLE')
  } finally {
    loading.value = false
  }
})

function close() {
  if (!saving.value) emit('close')
}

function cents(text: string) {
  if (!/^\d+(\.\d{1,2})?$/.test(text.trim())) return 0
  return Math.round(Number(text) * 100)
}

async function save() {
  if (saving.value) return
  const min = cents(amounts.min_cents)
  const max = cents(amounts.max_cents)
  const cap = cents(amounts.monthly_cap_cents)
  const validity = Number(days.value)
  if (enabled.value && (min < 1 || max < min || cap < max || cap < min * 31 || cap > 1_000_000_000 ||
    !Number.isInteger(validity) || validity < 1 || validity > 36500)) {
    error.value = t('checkin.invalid')
    return
  }
  saving.value = true
  error.value = ''
  try {
    await checkinAPI.save(props.tierId, enabled.value ? {
      enabled: true, min_cents: min, max_cents: max, monthly_cap_cents: cap, validity_days: validity
    } : { enabled: false })
    emit('saved')
    emit('close')
  } catch {
    error.value = t('checkin.CHECKIN_UNAVAILABLE')
  } finally {
    saving.value = false
  }
}
</script>

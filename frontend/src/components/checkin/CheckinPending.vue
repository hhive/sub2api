<template>
  <section
    v-if="pending.length"
    :class="standalone ? 'card space-y-3 p-5 text-sm' : 'space-y-3'"
  >
    <div class="flex flex-wrap items-center justify-between gap-2">
      <h4 class="font-medium">
        {{ t(standalone ? 'checkin.pendingRewards' : 'checkin.pending') }} · {{ money(pendingTotal) }}
      </h4>
      <button
        type="button"
        data-testid="checkin-claim"
        class="btn btn-secondary"
        :disabled="busy"
        @click="claim"
      >{{ t('checkin.claim') }}</button>
    </div>
    <ul class="max-h-52 divide-y divide-gray-100 overflow-y-auto dark:divide-dark-700">
      <li v-for="item in pending" :key="item.id" class="flex items-center justify-between gap-3 py-2">
        <span class="font-semibold tabular-nums">{{ money(item.amount_cents) }}</span>
        <span class="text-right text-xs text-gray-500 dark:text-dark-400">
          {{ t('checkin.expires', { date: expiry(item.expires_at) }) }}
        </span>
      </li>
    </ul>
  </section>
  <div v-else-if="standalone && !status && error && !busy" role="alert" class="text-sm">
    {{ error }}
    <button type="button" class="btn btn-secondary ml-2" @click="load">{{ t('checkin.retry') }}</button>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { money, useCheckin } from './useCheckin'

const props = defineProps<{ standalone?: boolean }>()
const { t, locale } = useI18n()
const app = useAppStore()
const { status, userID, busy, error, load, submit } = useCheckin()
const now = ref(Date.now())
const pending = computed(() => status.value?.pending.filter(item => Date.parse(item.expires_at) > now.value) ?? [])
const pendingTotal = computed(() => pending.value.reduce((sum, item) => sum + item.amount_cents, 0))
const expiry = (date: string) => new Date(date).toLocaleString(locale.value, {
  timeZone: 'Asia/Shanghai', dateStyle: 'medium', timeStyle: 'short', hour12: false
})

if (props.standalone) watch(userID, load, { immediate: true })

// 服务端按到期时间升序返回。只在最近一笔到期时更新展示。
watch(status, (current, _, onCleanup) => {
  let timer: ReturnType<typeof setTimeout>
  function tick() {
    now.value = Date.now()
    const first = current?.pending.find(item => Date.parse(item.expires_at) > now.value)
    if (first) timer = setTimeout(tick, Math.min(Date.parse(first.expires_at) - now.value, 2_147_483_647))
  }
  tick()
  onCleanup(() => clearTimeout(timer))
}, { immediate: true })

async function claim() {
  const result = await submit('claim')
  if (!props.standalone || !result) return
  if (result.error) app.showError(result.error)
  else if (result.message) app.showSuccess(result.message)
}
</script>

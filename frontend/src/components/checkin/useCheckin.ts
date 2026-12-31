import { computed, onScopeDispose, ref, watch } from 'vue'
import { createSharedComposable, useEventListener } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { checkinAPI, type CheckinStatus } from '@/api/checkin'
import { getStoredUserID } from '@/api/tokenRefresh'
import { useAuthStore } from '@/stores'
import { extractApiErrorCode } from '@/utils/apiError'

export const money = (cents: number) => '$' + (cents / 100).toFixed(2)

// 顶栏和等级页共享当前账号的请求状态。最后一个入口卸载时释放状态。
export const useCheckin = createSharedComposable(() => {
  const { t, te } = useI18n({ useScope: 'global' })
  const auth = useAuthStore()
  const storedID = ref(getStoredUserID())
  const userID = computed(() => auth.user?.id === storedID.value ? storedID.value : null)
  const busy = ref(false)
  const status = ref<CheckinStatus>()
  const message = ref('')
  const error = ref('')
  let session = 0
  onScopeDispose(() => { session++ })

  function syncAccount() {
    storedID.value = getStoredUserID()
  }

  // 其他标签页的登录变更可能先于 storage 事件生效，提交和处理响应时复核账号。
  function isCurrent(owner: number) {
    syncAccount()
    return owner === session && !!userID.value
  }

  useEventListener('storage', syncAccount)
  watch(() => auth.user?.id, syncAccount)

  function clearFeedback() {
    message.value = ''
    error.value = ''
  }

  watch(userID, () => {
    session++
    status.value = undefined
    busy.value = false
    clearFeedback()
  }, { flush: 'sync' })

  function reasonLabel(reason?: string) {
    const key = `checkin.${reason}`
    return te(key) ? t(key) : t('checkin.unknown')
  }

  async function reload(owner: number) {
    try {
      const next = await checkinAPI.status()
      if (isCurrent(owner)) status.value = next
    } catch {
      if (!isCurrent(owner)) return
      status.value = undefined
      error.value = t('checkin.CHECKIN_UNAVAILABLE')
    }
  }

  async function load() {
    const owner = session
    if (busy.value || !isCurrent(owner)) return
    busy.value = true
    clearFeedback()
    await reload(owner)
    if (owner === session) busy.value = false
  }

  async function signForDate(date: string, owner: number) {
    try {
      return await checkinAPI.sign(date)
    } catch (err) {
      // 断网重试沿用首次请求的账号及北京时间日期。
      if (isCurrent(owner) && err && typeof err === 'object' && 'status' in err && err.status === 0) {
        return checkinAPI.sign(date)
      }
      throw err
    }
  }

  async function submit(action: 'sign' | 'claim') {
    const owner = session
    if (busy.value || !isCurrent(owner) || !status.value) return
    busy.value = true
    clearFeedback()
    let refreshBalance = false
    try {
      if (action === 'sign') {
        const reward = await signForDate(status.value.checkin_date, owner)
        if (!isCurrent(owner)) return
        refreshBalance = !!reward.claimed_at
        message.value = t(refreshBalance ? 'checkin.credited' : 'checkin.waiting', { amount: money(reward.amount_cents) })
      } else {
        const receipt = await checkinAPI.claim()
        if (!isCurrent(owner)) return
        refreshBalance = true
        if (receipt.count) message.value = t('checkin.credited', { amount: money(receipt.amount_cents) })
      }
    } catch (err) {
      if (!isCurrent(owner)) return
      error.value = reasonLabel(extractApiErrorCode(err))
      refreshBalance = true
    }
    await reload(owner)
    if (!isCurrent(owner)) return
    if (refreshBalance) {
      try {
        await auth.refreshUser()
      } catch {
        if (isCurrent(owner)) error.value = t('checkin.refreshError')
      }
    }
    if (!isCurrent(owner)) return
    busy.value = false
    return { message: message.value, error: error.value }
  }

  return { userID, busy, status, message, error, reasonLabel, load, submit }
})

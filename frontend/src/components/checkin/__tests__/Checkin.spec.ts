import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { createI18n } from 'vue-i18n'
import CheckinEntry from '../CheckinEntry.vue'
import CheckinConfigDialog from '../CheckinConfigDialog.vue'
import checkin from '@/i18n/locales/zh/checkin'

const api = vi.hoisted(() => ({
  status: vi.fn(), sign: vi.fn(), claim: vi.fn(), config: vi.fn(), save: vi.fn()
}))
const refreshUser = vi.hoisted(() => vi.fn())
vi.mock('@/api/checkin', () => ({ checkinAPI: api }))
const auth = reactive({ user: { id: 1 }, refreshUser })
const app = reactive({ cachedPublicSettings: { user_checkin_enabled: true as boolean | undefined } })
vi.mock('@/stores', () => ({ useAuthStore: () => auth }))
vi.mock('@/stores/app', () => ({ useAppStore: () => app }))
enableAutoUnmount(afterEach)
afterEach(() => localStorage.removeItem('auth_user'))
const global = {
  plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: { checkin, common: { save: '保存', cancel: '取消', loading: '加载中' } } } })],
  stubs: { BaseDialog: { props: ['show'], template: '<div v-if="show"><slot/><slot name="footer"/></div>' } }
}
const reward = { id: 1, amount_cents: 17, expires_at: '2099-01-03T01:00:00Z' }
const status = { checkin_date: '2026-12-31', monthly_cents: 37, today: null, pending: [] }

beforeEach(() => {
  vi.resetAllMocks()
  auth.user.id = 1
  localStorage.setItem('auth_user', JSON.stringify({ id: 1 }))
  app.cachedPublicSettings.user_checkin_enabled = true
  api.status.mockResolvedValue(status)
  refreshUser.mockResolvedValue({})
})

describe('checkin', () => {
  it.each([undefined, false])('hides the entry with switch %s and closes an open panel on disable', async (enabled) => {
    app.cachedPublicSettings.user_checkin_enabled = enabled
    const wrapper = mount(CheckinEntry, { global })
    expect(wrapper.find('button').exists()).toBe(false)
    expect(api.status).not.toHaveBeenCalled()
    app.cachedPublicSettings.user_checkin_enabled = true
    await flushPromises()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="checkin-sign"]').exists()).toBe(true)
    app.cachedPublicSettings.user_checkin_enabled = false
    await flushPromises()
    expect(wrapper.find('button').exists()).toBe(false)
    app.cachedPublicSettings.user_checkin_enabled = true
    await flushPromises()
    expect(wrapper.find('[data-testid="checkin-sign"]').exists()).toBe(false)
  })

  it('discards responses from the previous account', async () => {
    let finish!: (value: unknown) => void
    api.status.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    auth.user.id = 2
    finish({ ...status, pending: [reward] })
    await flushPromises()
    expect(wrapper.text()).not.toContain('$0.17')
    expect(wrapper.find('[data-testid="checkin-claim"]').exists()).toBe(false)
  })

  it('does not replay an uncertain sign-in after leaving the page and switching accounts', async () => {
    let fail!: (reason: unknown) => void
    api.sign.mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="checkin-sign"]').trigger('click')
    wrapper.unmount()
    auth.user.id = 2
    fail({ status: 0 })
    await flushPromises()
    expect(api.sign).toHaveBeenCalledOnce()
  })

  it('clears pending rewards when a second tab changes accounts', async () => {
    api.status.mockResolvedValueOnce({ ...status, pending: [reward] })
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('$0.17')
    localStorage.setItem('auth_user', JSON.stringify({ id: 2 }))
    window.dispatchEvent(new StorageEvent('storage', { key: 'auth_user' }))
    await flushPromises()
    expect(wrapper.find('button').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('$0.17')
  })

  it('blocks claims even before a second tab storage event arrives', async () => {
    api.status.mockResolvedValueOnce({ ...status, pending: [reward] })
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    localStorage.setItem('auth_user', JSON.stringify({ id: 2 }))
    await wrapper.get('[data-testid="checkin-claim"]').trigger('click')
    await flushPromises()
    expect(api.claim).not.toHaveBeenCalled()
    expect(wrapper.text()).not.toContain('$0.17')
  })

  it('checks the stored account before replaying a lost sign-in', async () => {
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    api.sign.mockImplementationOnce(async () => {
      localStorage.setItem('auth_user', JSON.stringify({ id: 2 }))
      throw { status: 0 }
    })
    await wrapper.get('[data-testid="checkin-sign"]').trigger('click')
    await flushPromises()
    expect(api.sign).toHaveBeenCalledOnce()
    expect(refreshUser).not.toHaveBeenCalled()
  })

  it('loads on open and submits the displayed date once', async () => {
    const wrapper = mount(CheckinEntry, { global })
    expect(api.status).not.toHaveBeenCalled()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('$0.37')
    api.sign.mockResolvedValue({ ...reward, claimed_at: '2026-12-31T01:00:00Z' })
    api.status.mockResolvedValue({ ...status, today: reward, monthly_cents: 54 })
    const sign = wrapper.get('[data-testid="checkin-sign"]')
    await Promise.all([sign.trigger('click'), sign.trigger('click')])
    await flushPromises()
    expect(api.sign).toHaveBeenCalledOnce()
    expect(api.sign).toHaveBeenCalledWith(status.checkin_date)
    expect(refreshUser).toHaveBeenCalledOnce()
    expect(wrapper.text()).toContain('$0.54')
  })

  it('allows pending rewards to be claimed after closing enrollment', async () => {
    api.status.mockResolvedValueOnce({ ...status, blocked_reason: 'CHECKIN_CLOSED', pending: [reward] })
    api.claim.mockResolvedValue({ count: 1, amount_cents: 17, pending: [] })
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('09:00')
    await wrapper.get('[data-testid="checkin-claim"]').trigger('click')
    await flushPromises()
    expect(refreshUser).toHaveBeenCalledOnce()
    expect(wrapper.find('[data-testid="checkin-claim"]').exists()).toBe(false)
  })

  it('shows the limit message and hides the cap', async () => {
    api.status.mockResolvedValue({ ...status, blocked_reason: 'CHECKIN_LIMIT', monthly_cap_cents: 999 })
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('本月已获取最大额度，下月再来')
    expect(wrapper.text()).not.toContain('9.99')
    expect(wrapper.find('[data-testid="checkin-sign"]').exists()).toBe(false)
  })

  it('replays the original date after a lost response across months', async () => {
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    api.sign.mockRejectedValueOnce({ status: 0, code: 'ECONNABORTED' })
      .mockResolvedValueOnce({ ...reward, claimed_at: '2026-12-31T15:59:59Z' })
    api.status.mockResolvedValueOnce({ ...status, checkin_date: '2027-01-01', monthly_cents: 0 })
    await wrapper.get('[data-testid="checkin-sign"]').trigger('click')
    await flushPromises()
    expect(api.sign.mock.calls).toEqual([['2026-12-31'], ['2026-12-31']])
    expect(wrapper.text()).toContain('$0.17')
    expect(wrapper.text()).toContain('$0.00')
    expect(refreshUser).toHaveBeenCalledOnce()
  })

  it('bounds the retry to one extra request on connection loss', async () => {
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    api.sign.mockRejectedValue({ status: 0, code: 'ERR_NETWORK' })
    await wrapper.get('[data-testid="checkin-sign"]').trigger('click')
    await flushPromises()
    expect(api.sign).toHaveBeenCalledTimes(2)
    expect(api.status).toHaveBeenCalledTimes(2)
    expect(refreshUser).toHaveBeenCalledOnce()
  })

  it('refreshes a stale date and waits for a new click before signing again', async () => {
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    api.sign.mockRejectedValueOnce({ reason: 'CHECKIN_DATE_CHANGED' })
    api.status.mockResolvedValueOnce({ ...status, checkin_date: '2027-01-01' })
    await wrapper.get('[data-testid="checkin-sign"]').trigger('click')
    await flushPromises()
    expect(api.sign).toHaveBeenCalledOnce()
    expect(wrapper.text()).toContain('请重新签到')
    api.sign.mockResolvedValueOnce(reward)
    await wrapper.get('[data-testid="checkin-sign"]').trigger('click')
    await flushPromises()
    expect(api.sign).toHaveBeenLastCalledWith('2027-01-01')
    expect(wrapper.text()).toContain('有兑换余额后可领取')
  })

  it('refreshes after an uncertain claim without claiming new rewards', async () => {
    api.status.mockResolvedValue({ ...status, pending: [reward] })
    api.claim.mockRejectedValueOnce(new Error('timeout'))
    const wrapper = mount(CheckinEntry, { global })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="checkin-claim"]').trigger('click')
    await flushPromises()
    expect(api.claim).toHaveBeenCalledOnce()
    expect(api.status).toHaveBeenCalledTimes(2)
    expect(refreshUser).toHaveBeenCalledOnce()
  })

  it('rejects insufficient monthly budget and saves integer cents', async () => {
    api.config.mockResolvedValue({ enabled: true, min_cents: 10, max_cents: 30, monthly_cap_cents: 310, validity_days: 3 })
    const wrapper = mount(CheckinConfigDialog, { global, props: { tierId: 2, tierName: '常客' } })
    await flushPromises()
    const cap = wrapper.get('input[name="monthly_cap_cents"]')
    await cap.setValue('3.09')
    await wrapper.get('form').trigger('submit')
    expect(api.save).not.toHaveBeenCalled()
    await cap.setValue('5.01')
    await wrapper.get('form').trigger('submit')
    expect(api.save).toHaveBeenCalledWith(2, { enabled: true, min_cents: 10, max_cents: 30, monthly_cap_cents: 501, validity_days: 3 })
  })
})

import { apiClient } from './client'

export interface CheckinReward {
  id: number
  amount_cents: number
  expires_at: string
  claimed_at?: string
}

export interface CheckinStatus {
  checkin_date: string
  today: CheckinReward | null
  monthly_cents: number
  pending: CheckinReward[]
  blocked_reason?: string
}

export interface CheckinConfig {
  enabled: boolean
  min_cents: number
  max_cents: number
  monthly_cap_cents: number
  validity_days: number
}

const path = '/user/checkin'
const switchPath = '/admin/tiers/checkin-switch'
const configPath = (id: number) => `/admin/tiers/${id}/checkin`

export const checkinAPI = {
  async getSwitch() {
    return (await apiClient.get<{ enabled: boolean }>(switchPath)).data
  },
  async saveSwitch(enabled: boolean) {
    return (await apiClient.put<{ enabled: boolean }>(switchPath, { enabled })).data
  },
  async status() {
    return (await apiClient.get<CheckinStatus>(path)).data
  },
  async sign(checkin_date: string) {
    return (await apiClient.post<CheckinReward>(path, { checkin_date })).data
  },
  async claim() {
    return (await apiClient.post<{ count: number; amount_cents: number; pending: CheckinReward[] }>(`${path}/claim`)).data
  },
  async config(id: number) {
    return (await apiClient.get<CheckinConfig>(configPath(id))).data
  },
  async save(id: number, config: CheckinConfig | { enabled: false }) {
    return (await apiClient.put<CheckinConfig>(configPath(id), config)).data
  }
}

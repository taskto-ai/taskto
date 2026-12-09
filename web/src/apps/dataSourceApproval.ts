import { ApiError, api, type DataSourceApproval, type DataSourceSlotStatus, ws } from '../api'

export class ContractChanged extends Error {}

export const CONTRACT_CHANGED = ['app_data_source_contract_changed', 'app_data_source_slot_unknown']

export const isContractChange = (e: unknown) => e instanceof ApiError && CONTRACT_CHANGED.includes(e.code ?? '')

export async function requestApproval(base: string, slot: DataSourceSlotStatus): Promise<DataSourceApproval> {
  return api<DataSourceApproval>(`${base}/data-sources/${encodeURIComponent(slot.slot)}/request`, {
    method: 'POST',
    body: { contract_hash: slot.contract_hash },
  })
}

export async function approveSlot(workspace: number, base: string, slot: DataSourceSlotStatus): Promise<void> {
  let id = slot.status === 'requested' ? slot.approval_id : null
  if (id === null) {
    const asked = await requestApproval(base, slot)
    if (asked.contract_hash !== slot.contract_hash) throw new ContractChanged(slot.slot)
    id = asked.id
  }
  try {
    await api(`${ws(workspace)}/data-source-approvals/${id}/approve`, { method: 'POST', body: {} })
  } finally {
    window.dispatchEvent(new Event('taskto:approvals-changed'))
  }
}

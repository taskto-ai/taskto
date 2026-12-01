import { defineDoc } from '@earendil-works/pi-durable'

export const AdmissionProofs = defineDoc<{ bySubmission: Record<string, string> }>({
  kind: 'taskto.admission-proofs',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'initial',
  initial: () => ({ bySubmission: {} }),
  checkpointWhen: () => true,
})

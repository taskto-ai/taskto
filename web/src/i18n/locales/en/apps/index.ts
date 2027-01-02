import { merge } from '../../../merge'
import aboutMessages from './about.json'
import agentConsentMessages from './agentConsent.json'
import barcodeMessages from './barcode.json'
import builderMessages from './builder.json'
import calculationMessages from './calculation.json'
import calendarMessages from './calendar.json'
import chartMessages from './chart.json'
import commonMessages from './common.json'
import dataSourcesMessages from './dataSources.json'
import dictationMessages from './dictation.json'
import duplicateMessages from './duplicate.json'
import effectsMessages from './effects.json'
import emptyMessages from './empty.json'
import explorerMessages from './explorer.json'
import fieldTypeMessages from './fieldType.json'
import galleryMessages from './gallery.json'
import integrationsMessages from './integrations.json'
import kanbanMessages from './kanban.json'
import locationMessages from './location.json'
import markdownInputMessages from './markdownInput.json'
import migrationMessages from './migration.json'
import needsMessages from './needs.json'
import photosMessages from './photos.json'
import recordsMessages from './records.json'
import releasesMessages from './releases.json'
import reviewMessages from './review.json'
import rolesMessages from './roles.json'
import scheduleMessages from './schedule.json'
import schedulesMessages from './schedules.json'
import screenMessages from './screen.json'
import signatureMessages from './signature.json'
import stageMessages from './stage.json'
import tableMessages from './table.json'
import takeOfflineConfirmMessages from './takeOfflineConfirm.json'
import templatesMessages from './templates.json'
import updateRequiredMessages from './updateRequired.json'

export default merge(
  aboutMessages,
  agentConsentMessages,
  barcodeMessages,
  builderMessages,
  calculationMessages,
  calendarMessages,
  chartMessages,
  commonMessages,
  dataSourcesMessages,
  dictationMessages,
  duplicateMessages,
  effectsMessages,
  emptyMessages,
  explorerMessages,
  fieldTypeMessages,
  galleryMessages,
  integrationsMessages,
  kanbanMessages,
  locationMessages,
  markdownInputMessages,
  migrationMessages,
  needsMessages,
  photosMessages,
  recordsMessages,
  releasesMessages,
  reviewMessages,
  rolesMessages,
  scheduleMessages,
  schedulesMessages,
  screenMessages,
  signatureMessages,
  stageMessages,
  tableMessages,
  takeOfflineConfirmMessages,
  templatesMessages,
  updateRequiredMessages,
)

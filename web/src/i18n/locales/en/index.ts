import { merge } from '../../merge'
import appMessages from './app.json'
import appsMessages from './apps'
import authMessages from './auth.json'
import boardsMessages from './boards.json'
import browserMessages from './browser.json'
import checklistMessages from './checklist.json'
import commonMessages from './common.json'
import conversationsMessages from './conversations'
import deskMessages from './desk.json'
import errorsMessages from './errors.json'
import filesMessages from './files.json'
import galleryMessages from './gallery.json'
import homeMessages from './home.json'
import knowledgeMessages from './knowledge'
import languageMessages from './language.json'
import notificationsMessages from './notifications.json'
import offlineMessages from './offline.json'
import paletteMessages from './palette.json'
import paymentMessages from './payment.json'
import publishMessages from './publish.json'
import pwaMessages from './pwa.json'
import routinesMessages from './routines.json'
import searchMessages from './search.json'
import settingsMessages from './settings'
import shellMessages from './shell.json'
import uiMessages from './ui.json'
import whiteboardMessages from './whiteboard.json'

export default merge(
  appMessages,
  appsMessages,
  authMessages,
  boardsMessages,
  browserMessages,
  checklistMessages,
  commonMessages,
  conversationsMessages,
  deskMessages,
  errorsMessages,
  filesMessages,
  galleryMessages,
  homeMessages,
  knowledgeMessages,
  languageMessages,
  notificationsMessages,
  offlineMessages,
  paletteMessages,
  paymentMessages,
  publishMessages,
  pwaMessages,
  routinesMessages,
  searchMessages,
  settingsMessages,
  shellMessages,
  uiMessages,
  whiteboardMessages,
)

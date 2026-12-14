import { merge } from '../../../merge'
import commentsMessages from './comments.json'
import commonMessages from './common.json'
import copyMessages from './copy.json'
import deleteMessages from './delete.json'
import deletedMessages from './deleted.json'
import deletedListMessages from './deletedList.json'
import destinationMessages from './destination.json'
import docMessages from './doc.json'
import dropMessages from './drop.json'
import editorMessages from './editor.json'
import errorsMessages from './errors.json'
import folderDeleteMessages from './folderDelete.json'
import folderMoveMessages from './folderMove.json'
import historyMessages from './history.json'
import impactMessages from './impact.json'
import landingMessages from './landing.json'
import moveMessages from './move.json'
import newDocMessages from './newDoc.json'
import newWhiteboardMessages from './newWhiteboard.json'
import previewMessages from './preview.json'
import privateMessages from './private.json'
import shareMessages from './share.json'
import spacesMessages from './spaces.json'
import treeMessages from './tree.json'
import uploadFormMessages from './uploadForm.json'
import whiteboardsMessages from './whiteboards.json'

export default merge(
  commentsMessages,
  commonMessages,
  copyMessages,
  deleteMessages,
  deletedMessages,
  deletedListMessages,
  destinationMessages,
  docMessages,
  dropMessages,
  editorMessages,
  errorsMessages,
  folderDeleteMessages,
  folderMoveMessages,
  historyMessages,
  impactMessages,
  landingMessages,
  moveMessages,
  newDocMessages,
  newWhiteboardMessages,
  previewMessages,
  privateMessages,
  shareMessages,
  spacesMessages,
  treeMessages,
  uploadFormMessages,
  whiteboardsMessages,
)

import { type KeyOf, type TranslatorOf, useT } from '../i18n'
import type { en } from './catalog'

export type PanelKey = KeyOf<typeof en>
export type PanelT = TranslatorOf<PanelKey>

export const usePanelT = useT as unknown as () => PanelT

import {
  createFormatCurrencyImplementation,
  createFormatDateImplementation,
  createFormatNumberImplementation,
  createPluralizeImplementation,
  type FunctionImplementation,
  getValue,
  setValue,
  signal,
} from '@a2ui/web_core/v0_9'
import { currentLocale, onLocaleChange } from '../i18n'

const locale = signal(currentLocale())
onLocaleChange(() => setValue(locale, currentLocale()))

function inTheReadersLanguage(make: (locale?: string) => FunctionImplementation): FunctionImplementation {
  const whatAnActionSends = make()
  const byLocale = new Map<string, FunctionImplementation>()
  const whatTheScreenShows = (tag: string) => {
    const made = byLocale.get(tag) ?? make(tag)
    byLocale.set(tag, made)
    return made
  }
  return Object.assign(make(), {
    execute: ((args, context, abortSignal) =>
      (context.isUserActivated ? whatAnActionSends : whatTheScreenShows(getValue(locale))).execute(
        args,
        context,
        abortSignal,
      )) satisfies FunctionImplementation['execute'],
  })
}

export const localeFunctions = [
  createFormatNumberImplementation,
  createFormatCurrencyImplementation,
  createFormatDateImplementation,
  createPluralizeImplementation,
].map(inTheReadersLanguage)

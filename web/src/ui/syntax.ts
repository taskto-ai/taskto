import { tags } from '@lezer/highlight'

export const SYNTAX_COLORS = {
  link: '--color-link',
  keyword: '--color-info',
  string: '--color-text-soft',
  number: '--color-danger',
  comment: '--color-text-muted',
  property: '--color-text-soft',
  meta: '--color-text-muted',
} as const

export const SYNTAX_TAGS = {
  link: [tags.link, tags.url],
  keyword: [tags.keyword, tags.operatorKeyword, tags.modifier],
  string: [tags.string, tags.regexp],
  number: [tags.number, tags.bool, tags.null],
  comment: [tags.comment, tags.quote],
  property: [tags.propertyName, tags.attributeName, tags.typeName],
  meta: [tags.meta, tags.labelName],
} as const

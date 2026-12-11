import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { type Catalog, mergeCatalogs } from '../i18n/merge'

const localesDir = resolve(__dirname, '../i18n/locales')

function jsonFiles(dir: string): string[] {
  return readdirSync(dir)
    .sort()
    .flatMap((name) => {
      const path = join(dir, name)
      if (statSync(path).isDirectory()) return jsonFiles(path)
      return name.endsWith('.json') ? [path] : []
    })
}

export function readLocale(tag: string) {
  const parts = jsonFiles(join(localesDir, tag)).map((path) => JSON.parse(readFileSync(path, 'utf8')) as Catalog)
  return JSON.parse(JSON.stringify(mergeCatalogs(parts)))
}

export const ptBR = readLocale('pt-BR')

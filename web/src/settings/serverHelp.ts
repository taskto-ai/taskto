import { type Format, has, type Key, useFormat, useT } from '../i18n'

const mib = (f: Format, n: number) => `${f.number(n)} MiB`
const gib = (f: Format, n: number) => `${f.number(n)} GiB`

const PARAMS: Record<string, (f: Format) => Record<string, string>> = {
  account_deletion_days: (f) => ({ min: f.number(1), max: f.number(365), days: f.number(14) }),
  kb_max_file_size: (f) => ({ size: gib(f, 2) }),
  kb_large_file_size: (f) => ({ size: mib(f, 50) }),
  kb_max_repo_size: (f) => ({ size: gib(f, 1) }),
  kb_max_unversioned_size: (f) => ({ size: gib(f, 20) }),
  search_vector_cache: (f) => ({ size: gib(f, 1) }),
  audit_retention: (f) => ({ days: f.number(365) }),
  app_deleted_retention: (f) => ({ days: f.number(90) }),
  session_lifetime: (f) => ({ min: f.number(60), max: f.number(43200), minutes: f.number(43200) }),
  session_idle_timeout: (f) => ({ min: f.number(15), max: f.number(43200) }),
  record_max_kib: (f) => ({ min: f.number(1), max: f.number(1024), kib: f.number(64) }),
  space_deletion_days: (f) => ({ min: f.number(1), max: f.number(365), days: f.number(30) }),
  record_page_size: (f) => ({ min: f.number(1), max: f.number(1000), records: f.number(100) }),
  cli_files_max_files: (f) => ({ min: f.number(1), max: f.number(7000), files: f.number(5000) }),
  cli_files_max_bytes: (f) => ({ size: mib(f, 512) }),
  cli_files_max_file: (f) => ({ size: mib(f, 100) }),
  cli_files_per_person: (f) => ({ min: f.number(1), max: f.number(50), folders: f.number(3) }),
  cli_files_seconds: (f) => ({ min: f.number(1), max: f.number(900), seconds: f.number(120) }),
}

export function useServerHelp(): (name: string) => string | undefined {
  const t = useT()
  const f = useFormat()
  return (name) => {
    const key = `settings.server.help.${name}`
    if (!has(key)) return undefined
    return t(key as Key, PARAMS[name]?.(f))
  }
}

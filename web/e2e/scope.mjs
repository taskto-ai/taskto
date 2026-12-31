import { execFileSync } from 'node:child_process'

// On a PR checkout HEAD is the merge commit. Only narrow a diff made entirely
// of added or modified, standalone scenario files. Never interpret a path as a glob.
export function scenarios(event, diff = changedFiles) {
  const all = '**/app/*.e2e.mjs'
  if (event !== 'pull_request') return all
  let fields
  try {
    fields = diff().split('\0')
  } catch {
    return all
  }
  if (fields.pop() !== '' || !fields.length || fields.length % 2) return all
  const matches = []
  for (let i = 0; i < fields.length; i += 2) {
    if (!['A', 'M'].includes(fields[i])) return all
    const file = /^web\/e2e\/app\/([a-z0-9-]+\.e2e\.mjs)$/.exec(fields[i + 1])
    if (!file) return all
    matches.push(`**/app/${file[1]}`)
  }
  return matches
}

function changedFiles() {
  return execFileSync('git', ['diff', '--no-renames', '--name-status', '-z', 'HEAD^1', 'HEAD'], {
    cwd: new URL('../../', import.meta.url),
    encoding: 'utf8',
  })
}

import { useRef, useState } from 'react'
import { useT } from '../i18n'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'

export function useReauth() {
  const t = useT()
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const clear = () => {
    setPassword('')
    setCode('')
  }
  const latest = useRef({ password, code })
  latest.current = { password, code }
  const take = () => {
    const taken = { password: latest.current.password, code: latest.current.code.trim() }
    clear()
    return taken
  }
  const fields = (
    <>
      <Field label={t('settings.computers.password')} required>
        <Input
          type="password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          autoComplete="current-password"
        />
      </Field>
      <Field label={t('settings.computers.code')} hint={t('settings.computers.codeHint')}>
        <Input value={code} onChange={(e) => setCode(e.target.value)} autoComplete="one-time-code" spellCheck={false} />
      </Field>
    </>
  )
  return { ready: password !== '', fields, take, clear }
}

import { useEffect, useRef, useState } from 'react'
import { api } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'

const SLOW_MS = 1000

export function useReauth() {
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [taken, setTaken] = useState(0)
  const clear = () => {
    setPassword('')
    setCode('')
  }
  const latest = useRef({ password, code })
  latest.current = { password, code }
  const take = () => {
    const typed = { password: latest.current.password, code: latest.current.code.trim() }
    clear()
    setTaken((n) => n + 1)
    return typed
  }
  const fields = (
    <ReauthFields password={password} onPassword={setPassword} code={code} onCode={setCode} taken={taken} />
  )
  return { ready: password !== '', fields, take, clear }
}

type ReauthFieldsProps = {
  password: string
  onPassword: (value: string) => void
  code: string
  onCode: (value: string) => void
  taken: number
}

function ReauthFields({ password, onPassword, code, onCode, taken }: ReauthFieldsProps) {
  const t = useT()
  const twoFactor = useLoad(() => api<{ enabled: boolean }>('/api/me/two-factor'), [])
  const on = twoFactor.data?.enabled === true
  const [slow, setSlow] = useState(false)
  const { reload } = twoFactor
  const seen = useRef(taken)
  useEffect(() => {
    const timer = setTimeout(() => setSlow(true), SLOW_MS)
    return () => clearTimeout(timer)
  }, [])
  useEffect(() => {
    if (seen.current === taken) return
    seen.current = taken
    reload()
  }, [taken, reload])
  const unknown = twoFactor.error !== null || (slow && twoFactor.data === undefined)
  return (
    <>
      <Field label={t('settings.computers.password')} required>
        <Input
          type="password"
          value={password}
          onChange={(e) => onPassword(e.target.value)}
          autoComplete="current-password"
        />
      </Field>
      {(on || unknown) && (
        <Field
          label={t('settings.computers.code')}
          hint={t(on ? 'settings.computers.codeHint' : 'settings.computers.codeHintUnknown')}
          required={on}
        >
          <Input
            value={code}
            onChange={(e) => onCode(e.target.value)}
            autoComplete="one-time-code"
            spellCheck={false}
          />
        </Field>
      )}
    </>
  )
}

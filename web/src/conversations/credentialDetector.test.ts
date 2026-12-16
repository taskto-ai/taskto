import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'
import { likelyCredential } from './credentialDetector'

type Case = { name: string; parts: string[]; server: boolean; web: boolean }

const cases: Case[] = JSON.parse(
  readFileSync(resolve(__dirname, '../../../internal/credscan/testdata/cases.json'), 'utf8'),
)

test('the browser detector gives the answers the shared table lists', () => {
  expect(cases.length).toBeGreaterThan(20)
  for (const c of cases) expect(likelyCredential(c.parts.join('')), c.name).toBe(c.web)
})

test('whatever the server refuses, the browser flags first', () => {
  for (const c of cases.filter((x) => x.server)) expect(likelyCredential(c.parts.join('')), c.name).toBe(true)
})

test('a multiline AWS snippet is flagged', () => {
  const text = [
    ['AWS_ACCESS_KEY_ID=AKIA', 'ABCDEFGHIJKLMNOP'].join(''),
    ['AWS_SECRET_ACCESS_KEY=', 'wJalrXUtnFEMI/K7MDENG/bPxRfiCYzZqLkTmNpV'].join(''),
  ].join('\n')
  expect(likelyCredential(text)).toBe(true)
  expect(likelyCredential(text.split('\n')[1])).toBe(true)
})

test('a git commit hash and a bare "password:" are not flagged', () => {
  expect(likelyCredential('3f786850e387550fdab836ed7e6dc881de23001b')).toBe(false)
  expect(likelyCredential('password: required')).toBe(false)
  expect(likelyCredential('password: hunter')).toBe(false)
})

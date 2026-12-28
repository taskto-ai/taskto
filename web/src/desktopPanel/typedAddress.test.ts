import { expect, test } from 'vitest'
import { typedAddress } from './typedAddress'

test.each([
  ['127.0.0.1:8080', '127.0.0.1:8080'],
  [' http://localhost:8080/v1 ', '127.0.0.1:8080'],
  ['http://127.0.0.1:1234/', '127.0.0.1:1234'],
  ['HTTP://LocalHost:1234/v1/', '127.0.0.1:1234'],
  ['http://[::1]:8000/v1', '[::1]:8000'],
])('the address a program shows, %s, is its host and port', (typed, address) => {
  expect(typedAddress(typed)).toBe(address)
})

test.each([
  'https://localhost:8080/v1',
  'http://localhost.example:8080/v1',
  'http://192.168.1.5:8080/v1',
  'http://localhost:8080/other/v1',
  'http://localhost:8080@example.com/v1',
  'http://localhost/v1',
])('%s is left as it was typed, for the app to refuse', (typed) => {
  expect(typedAddress(typed)).toBe(typed)
})

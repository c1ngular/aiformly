// user 单元测试：localStorage 用户缓存的安全读取（缺失/损坏不抛错）。
import { describe, it, expect, beforeEach, afterEach } from 'vitest'
import { USER_KEY, readStoredUser, storedUserId, storedRole } from './user'

const store = new Map()
const fakeLocalStorage = {
  getItem: (k) => (store.has(k) ? store.get(k) : null),
  setItem: (k, v) => store.set(k, String(v)),
  removeItem: (k) => store.delete(k),
}

beforeEach(() => {
  store.clear()
  globalThis.localStorage = fakeLocalStorage
})
afterEach(() => {
  delete globalThis.localStorage
})

describe('readStoredUser', () => {
  it('正常缓存返回对象', () => {
    store.set(USER_KEY, JSON.stringify({ id: 7, role: 'admin' }))
    expect(readStoredUser()).toEqual({ id: 7, role: 'admin' })
  })

  it('缺失/损坏/非对象一律返回空对象', () => {
    expect(readStoredUser()).toEqual({})
    store.set(USER_KEY, '{oops')
    expect(readStoredUser()).toEqual({})
    store.set(USER_KEY, 'null')
    expect(readStoredUser()).toEqual({})
    store.set(USER_KEY, '"str"')
    expect(readStoredUser()).toEqual({})
  })
})

describe('storedUserId / storedRole', () => {
  it('取 id 与 role，缺失时兜底 null / normal', () => {
    store.set(USER_KEY, JSON.stringify({ id: 3, role: 'systemadmin' }))
    expect(storedUserId()).toBe(3)
    expect(storedRole()).toBe('systemadmin')

    store.set(USER_KEY, JSON.stringify({ username: 'x' }))
    expect(storedUserId()).toBe(null)
    expect(storedRole()).toBe('normal')

    store.set(USER_KEY, 'broken')
    expect(storedUserId()).toBe(null)
    expect(storedRole()).toBe('normal')
  })
})

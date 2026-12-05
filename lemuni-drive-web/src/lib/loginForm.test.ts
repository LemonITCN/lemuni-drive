// 存储表单登录按钮与状态的纯逻辑（docs/desktop.md §6.1.1）。
import { describe, expect, it } from 'vitest'
import type { Field } from '@/api/types'
import { authState, currentMode, fieldHelp, loginAction, savedAccount } from './driverForm'

describe('loginAction 按登录方式给按钮文字', () => {
  const auth = { modes: ['web_qrcode', 'web_login', 'paste_cookie', 'openapi_device'], mode_field: 'login_mode', webview_modes: ['web_login', 'oauth_web'] }
  it.each([
    ['web_qrcode', 'qr'], ['open_qrcode', 'qr'], ['web_login', 'web'], ['oauth_web', 'web'],
    ['paste_cookie', 'cookie'], ['paste_token', 'token'], ['device_code', 'device'], ['openapi_device', 'device'],
    ['auth_code', 'auth'], ['openapi', 'auth'],
  ])('%s → %s', (mode, want) => {
    expect(loginAction(auth, mode)).toBe(want)
  })
})

describe('loginAction 优先用内核给的 mode_actions', () => {
  const auth = {
    modes: ['web_qrcode', 'scan', 'cookie_paste', 'x', 'open'],
    mode_field: 'login_mode',
    mode_actions: { scan: 'qrcode', cookie_paste: 'paste_cookie', x: 'none', open: 'authorize', web_qrcode: 'webview' } as const,
  }
  it('按声明的动作给按钮', () => {
    expect(loginAction(auth as any, 'scan')).toBe('qr')
    expect(loginAction(auth as any, 'cookie_paste')).toBe('cookie')
    expect(loginAction(auth as any, 'x')).toBe('none')
    expect(loginAction(auth as any, 'open')).toBe('auth')
    expect(loginAction(auth as any, 'web_qrcode')).toBe('web')
  })
  it('没声明的方式、或声明了不认识的值，退回按名字推断', () => {
    expect(loginAction(auth as any, 'paste_token')).toBe('token')
    expect(loginAction({ modes: ['a'], mode_actions: { a: 'weird' } } as any, 'a')).toBe('auth')
  })
})

describe('currentMode', () => {
  const fields = [{ key: 'login_mode', label: '', label_en: '', type: 'select', default: 'b', options: [{ value: 'a', label: '', label_en: '' }, { value: 'b', label: '', label_en: '' }] }] as Field[]
  it('取表单值，没填时取默认值；没有 mode_field 时取唯一方式', () => {
    expect(currentMode({ modes: ['a', 'b'], mode_field: 'login_mode' }, fields, {})).toBe('b')
    expect(currentMode({ modes: ['a', 'b'], mode_field: 'login_mode' }, fields, { login_mode: 'a' })).toBe('a')
    expect(currentMode({ modes: ['auth_code'] }, [], {})).toBe('auth_code')
    expect(currentMode(null, fields, {})).toBe('')
  })
})

describe('savedAccount', () => {
  it('只认 account_field 的非空、非密钥值', () => {
    expect(savedAccount({ account_field: 'username' }, { username: ' bob ' })).toBe('bob')
    expect(savedAccount({ account_field: 'username' }, { username: '' })).toBe('')
    expect(savedAccount({ account_field: 'username' }, { username: { set: true } })).toBe('')
    expect(savedAccount({}, { username: 'bob' })).toBe('')
  })
})

describe('authState', () => {
  it('添加：登录前未登录，登录后已登录（带账号）', () => {
    expect(authState({ mode: 'create', authorized: false })).toEqual({ state: 'none', account: '' })
    expect(authState({ mode: 'create', authorized: true, account: 'alice' })).toEqual({ state: 'ok', account: 'alice' })
    expect(authState({ mode: 'create', authorized: true })).toEqual({ state: 'ok', account: '' })
  })
  it('编辑：失效 / 已保存账号 / 刚重新登录 / 改了方式', () => {
    expect(authState({ mode: 'edit', authorized: false, storageStatus: 'auth_expired', savedAccount: 'bob' }).state).toBe('expired')
    expect(authState({ mode: 'edit', authorized: false, storageStatus: 'ok', savedAccount: 'bob' })).toEqual({ state: 'ok', account: 'bob' })
    expect(authState({ mode: 'edit', authorized: true, storageStatus: 'auth_expired', account: 'carol', savedAccount: 'bob' })).toEqual({ state: 'ok', account: 'carol' })
    expect(authState({ mode: 'edit', authorized: false, modeChanged: true, savedAccount: 'bob' })).toEqual({ state: 'none', account: '' })
    expect(authState({ mode: 'edit', authorized: true, modeChanged: true, account: 'dave' })).toEqual({ state: 'ok', account: 'dave' })
  })
})

describe('fieldHelp', () => {
  const f = (x: Partial<Field>) => ({ key: 'k', label: '', label_en: '', type: 'text', ...x }) as Field
  it('中文用 help，英文用 help_en；空白视为没有说明', () => {
    expect(fieldHelp(f({ help: '说明', help_en: 'Help' }), true)).toBe('说明')
    expect(fieldHelp(f({ help: '说明', help_en: 'Help' }), false)).toBe('Help')
    expect(fieldHelp(f({ help: '  ' }), true)).toBe('')
    expect(fieldHelp(f({}), false)).toBe('')
  })
})

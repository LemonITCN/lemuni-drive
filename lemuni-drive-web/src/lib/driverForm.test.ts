import { describe, expect, it } from 'vitest'
import type { Field } from '@/api/types'
import { authPrefill, buildConfig, endpointChanged, fieldVisible, initialValues, isSecretSet, needsInteractiveAuth, validStorageName, visibleFields } from './driverForm'

const f = (x: Partial<Field> & { key: string }): Field => ({ label: x.key, label_en: x.key, type: 'text', ...x }) as Field

const s3: Field[] = [
  f({ key: 'preset', type: 'select', default: 'aws', options: [{ value: 'aws', label: 'AWS', label_en: 'AWS' }, { value: 'custom', label: '自定义', label_en: 'Custom' }] }),
  f({ key: 'endpoint', required: true, endpoint: true, show_if: { preset: ['custom', 'minio'] } }),
  f({ key: 'bucket', required: true, endpoint: true }),
  f({ key: 'ak', required: true }),
  f({ key: 'sk', type: 'password', secret: true, required: true }),
  f({ key: 'part', type: 'number', advanced: true, default: 16 }),
  f({ key: 'path_style', type: 'bool', advanced: true }),
]

const baidu: Field[] = [
  f({ key: 'login_mode', type: 'select', default: 'web_qrcode', options: [{ value: 'web_qrcode', label: '', label_en: '' }, { value: 'openapi_device', label: '', label_en: '' }] }),
  f({ key: 'app_key', required: true, show_if: { login_mode: 'openapi_device' } }),
  f({ key: 'cookie', secret: true, from_auth: true, type: 'password' }),
]

describe('驱动表单', () => {
  it('show_if 按当前值（缺省时按默认值）判断，支持数组', () => {
    expect(fieldVisible(s3[1], {}, s3)).toBe(false)
    expect(fieldVisible(s3[1], { preset: 'custom' }, s3)).toBe(true)
    expect(fieldVisible(s3[1], { preset: 'minio' }, s3)).toBe(true)
    expect(visibleFields(baidu, { login_mode: 'openapi_device' }).map((x) => x.key)).toEqual(['login_mode', 'app_key', 'cookie'])
    expect(fieldVisible(f({ key: 'x', show_if: { flag: true } }), { flag: 'true' })).toBe(true)
  })

  it('初始值：默认值、bool 为 false、密钥字段一律留空', () => {
    expect(initialValues(s3)).toEqual({ preset: 'aws', endpoint: '', bucket: '', ak: '', sk: '', part: 16, path_style: false })
    const v = initialValues(s3, { preset: 'custom', endpoint: 'https://s3.x', sk: { set: true }, part: 32 })
    expect(v.sk).toBe('')
    expect(v.endpoint).toBe('https://s3.x')
    expect(v.part).toBe(32)
    expect(isSecretSet({ set: true })).toBe(true)
    expect(isSecretSet('x')).toBe(false)
  })

  it('新建：校验必填与数字，提交全部可见字段', () => {
    const { config, errors } = buildConfig(s3, { preset: 'aws', bucket: ' b ', ak: 'AK', sk: '', part: 'x', path_style: false }, { mode: 'create' })
    expect(errors).toEqual({ sk: 'required', part: 'number' })
    expect(config).toEqual({ preset: 'aws', bucket: 'b', ak: 'AK', path_style: false })
    const ok = buildConfig(s3, { ...initialValues(s3), bucket: 'b', ak: 'AK', sk: ' s3cret ' }, { mode: 'create' })
    expect(ok.errors).toEqual({})
    expect(ok.config.sk).toBe(' s3cret ') // 密钥不去空白
    expect(ok.config.part).toBe(16)
    expect('endpoint' in ok.config).toBe(false) // 不可见字段不提交
  })

  it('编辑：只提交改动；密钥留空表示保持原值', () => {
    const original = { preset: 'aws', bucket: 'b', ak: 'AK', sk: { set: true }, part: 16, path_style: false }
    const values = initialValues(s3, original)
    let r = buildConfig(s3, values, { mode: 'edit', original })
    expect(r).toEqual({ config: {}, errors: {} })
    r = buildConfig(s3, { ...values, ak: 'AK2' }, { mode: 'edit', original })
    expect(r).toEqual({ config: { ak: 'AK2' }, errors: {} })
    r = buildConfig(s3, { ...values, sk: 'new' }, { mode: 'edit', original })
    expect(r.config).toEqual({ sk: 'new' })
  })

  it('编辑：改了端点类字段必须重新填写已设置的密钥', () => {
    const original = { preset: 'aws', bucket: 'b', ak: 'AK', sk: { set: true } }
    const values = { ...initialValues(s3, original), bucket: 'other' }
    expect(endpointChanged(s3, values, original)).toBe(true)
    expect(buildConfig(s3, values, { mode: 'edit', original }).errors).toEqual({ sk: 'reenter' })
    expect(buildConfig(s3, { ...values, sk: 'again' }, { mode: 'edit', original })).toEqual({ config: { bucket: 'other', sk: 'again' }, errors: {} })
  })

  it('交互授权字段（from_auth）不要求手填，也不进授权前的预填', () => {
    const v = initialValues(baidu)
    expect(buildConfig(baidu, v, { mode: 'create' })).toEqual({ config: { login_mode: 'web_qrcode' }, errors: {} })
    expect(authPrefill(baidu, { ...v, cookie: 'x' })).toEqual({ login_mode: 'web_qrcode' })
    expect(buildConfig(baidu, { login_mode: 'openapi_device' }, { mode: 'create' }).errors).toEqual({ app_key: 'required' })
  })

  it('是否需要交互授权取决于登录方式', () => {
    const auth = { modes: ['web_qrcode'], mode_field: 'login_mode' }
    expect(needsInteractiveAuth(auth, baidu, {})).toBe(true)
    expect(needsInteractiveAuth(auth, baidu, { login_mode: 'openapi_device' })).toBe(false)
    expect(needsInteractiveAuth({ modes: ['qr'] }, [], {})).toBe(true)
    expect(needsInteractiveAuth(null, s3, {})).toBe(false)
  })

  it('存储名规则', () => {
    for (const ok of ['oss-prod', '百度网盘', 'a.b_c', 'X']) expect(validStorageName(ok)).toBe(true)
    for (const bad of ['', 'a/b', 'a b', '..', 'x'.repeat(65), 'a\\b']) expect(validStorageName(bad)).toBe(false)
  })
})

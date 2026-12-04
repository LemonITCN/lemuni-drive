import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref } from 'vue'
import { createPinia } from 'pinia'
import DriverForm from './DriverForm.vue'
import GrantsEditor from './GrantsEditor.vue'
import { i18n, setLocale } from '@/i18n'
import type { Field, PathGrant } from '@/api/types'
import { initialValues } from '@/lib/driverForm'

const fields: Field[] = [
  { key: 'login_mode', label: '登录方式', label_en: 'Mode', type: 'select', default: 'web', options: [{ value: 'web', label: '扫码', label_en: 'QR' }, { value: 'api', label: '开放平台', label_en: 'API' }] },
  { key: 'app_key', label: 'AppKey', label_en: 'AppKey', type: 'text', required: true, show_if: { login_mode: 'api' } },
  { key: 'secret', label: '密钥', label_en: 'Secret', type: 'password', secret: true, required: true, help: '只写不读', help_en: 'Write only' },
  { key: 'cookie', label: 'Cookie', label_en: 'Cookie', type: 'password', secret: true, from_auth: true },
  { key: 'private_key', label: '私钥', label_en: 'Private key', type: 'textarea', secret: true },
  { key: 'port', label: '端口', label_en: 'Port', type: 'number', default: 22, advanced: true },
  { key: 'tls', label: 'TLS', label_en: 'TLS', type: 'bool', advanced: true },
]

function mountForm(original?: Record<string, unknown>, errors?: Record<string, string>) {
  const values = ref(initialValues(fields, original))
  const Host = defineComponent({
    setup: () => () => h(DriverForm, { fields, original, errors: errors as any, modelValue: values.value, 'onUpdate:modelValue': (v: any) => (values.value = v) }),
  })
  const w = mount(Host, { global: { plugins: [i18n, createPinia()] }, attachTo: document.body })
  return { w, values }
}

describe('DriverForm 动态渲染', () => {
  it('按 Field 渲染：show_if 隐藏、from_auth 不显示、高级项折叠', async () => {
    setLocale('zh-CN')
    const { w, values } = mountForm()
    const keys = () => w.findAll('[data-field]').map((x) => x.attributes('data-field'))
    expect(keys()).toEqual(['login_mode', 'secret', 'private_key', 'port', 'tls'])
    expect(w.find('details [data-field="port"]').exists()).toBe(true)
    expect(w.find('[data-field="secret"] input').attributes('type')).toBe('password')
    expect(w.find('[data-field="private_key"] textarea').exists()).toBe(true)
    expect(w.find('[data-field="secret"] .req').exists()).toBe(true)

    await w.find('[data-field="login_mode"] select').setValue('api')
    await nextTick()
    expect(values.value.login_mode).toBe('api')
    expect(keys()).toContain('app_key')

    await w.find('[data-field="app_key"] input').setValue('AK-1')
    expect(values.value.app_key).toBe('AK-1')
    w.unmount()
  })

  it('密钥字段已设置时显示「已设置」且不回显', () => {
    setLocale('zh-CN')
    const { w } = mountForm({ login_mode: 'web', secret: { set: true } })
    const f = w.find('[data-field="secret"]')
    expect(f.text()).toContain('已设置')
    expect((f.find('input').element as HTMLInputElement).value).toBe('')
    expect(f.find('input').attributes('placeholder')).toContain('留空保持不变')
    expect(f.find('.req').exists()).toBe(false)
    w.unmount()
  })

  it('显示逐字段错误与英文标签', async () => {
    setLocale('en')
    const { w } = mountForm(undefined, { secret: 'required' })
    expect(w.find('[data-field="secret"] .ferr').text()).toBe('Required')
    expect(w.find('[data-field="login_mode"] label').text()).toContain('Mode')
    expect(w.find('[data-field="login_mode"] select').text()).toContain('QR')
    setLocale('zh-CN')
    w.unmount()
  })
})

describe('GrantsEditor 权限表单', () => {
  function mountGrants(initial: PathGrant[], host = false) {
    const grants = ref<PathGrant[]>(initial)
    const Host = defineComponent({
      setup: () => () => h(GrantsEditor, { host, modelValue: grants.value, 'onUpdate:modelValue': (v: PathGrant[]) => (grants.value = v) }),
    })
    return { w: mount(Host, { global: { plugins: [i18n, createPinia()] }, attachTo: document.body }), grants }
  }

  it('增删改与权限选项', async () => {
    setLocale('zh-CN')
    const { w, grants } = mountGrants([{ path: '/', perm: 'read' }])
    expect(w.findAll('[data-row]').length).toBe(1)
    expect(w.findAll('[data-row="0"] option').map((o) => o.attributes('value'))).toEqual(['read', 'write', 'delete', 'manage'])
    await w.find('.addbtn').trigger('click')
    expect(grants.value.length).toBe(2)
    await w.find('[data-row="1"] input').setValue('/oss/releases')
    await w.find('[data-row="1"] select').setValue('delete')
    expect(grants.value[1]).toEqual({ path: '/oss/releases', perm: 'delete' })
    await w.find('[data-row="0"] button[aria-label="删除"]').trigger('click')
    expect(grants.value).toEqual([{ path: '/oss/releases', perm: 'delete' }])
    w.unmount()
  })

  it('标出不合法与重复的路径', async () => {
    setLocale('zh-CN')
    const { w } = mountGrants([{ path: '/a', perm: 'read' }, { path: '/A/', perm: 'write' }, { path: '/x/../y', perm: 'read' }])
    const probs = w.findAll('.prob').map((p) => p.text())
    expect(probs).toEqual(['路径重复', '路径不正确'])
    w.unmount()
  })

  it('本机路径只允许只读与读写，必须是绝对路径', async () => {
    setLocale('zh-CN')
    const { w } = mountGrants([{ path: 'relative/dir', perm: 'read' }], true)
    expect(w.findAll('[data-row="0"] option').map((o) => o.attributes('value'))).toEqual(['read', 'write'])
    expect(w.find('.prob').text()).toBe('必须是绝对路径')
    w.unmount()
  })
})

import QrCode from './QrCode.vue'
describe('QrCode', () => {
  it('本地画成 SVG，不生成 data: 图片', () => {
    const w = mount(QrCode, { props: { content: 'otpauth://totp/LemuniDrive:admin?secret=ABC' } })
    expect(w.find('svg path').attributes('d')).toMatch(/^M\d+ \d+h1v1h-1z/)
    expect(w.find('img').exists()).toBe(false)
  })
  it('服务端图片只接受 data:image base64', () => {
    expect(mount(QrCode, { props: { image: 'data:image/png;base64,iVBORw0KGgo=' } }).find('img').exists()).toBe(true)
    expect(mount(QrCode, { props: { image: 'https://evil.example/x.png', content: 'x' } }).find('img').exists()).toBe(false)
  })
})

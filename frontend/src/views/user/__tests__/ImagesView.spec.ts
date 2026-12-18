import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ImagesView from '../ImagesView.vue'
const { list, listImageModels, generateImages } = vi.hoisted(() => ({ list: vi.fn(), listImageModels: vi.fn(), generateImages: vi.fn() }))
vi.mock('@/api/keys', () => ({ default: { list } }))
vi.mock('@/api/images', () => ({ listImageModels, generateImages }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: { id: 1 } }) }))
const key = { id: 1, name: 'Studio', key: 'secret', status: 'active', group: { name: 'Images', platform: 'openai', status: 'active', allow_image_generation: true } }
function render() {
  return mount(ImagesView, {
    attachTo: document.body,
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        RouterLink: { template: '<a><slot /></a>' },
      },
    },
  })
}

const MIB = 1024 * 1024
const createObjectURL = vi.fn()
const revokeObjectURL = vi.fn()

function imageFile(name: string, type = 'image/png', size = MIB) {
  const file = new File(['test image'], name, { type })
  Object.defineProperty(file, 'size', { value: size })
  return file
}

async function renderEditor() {
  const wrapper = render()
  await flushPromises()
  await wrapper.get('[data-testid="edit-mode"]').trigger('click')
  await wrapper.get('textarea').setValue('Change the background')
  const references = wrapper.get<HTMLInputElement>('input[type="file"][multiple]')
  const mask = wrapper.get<HTMLInputElement>('input[type="file"]:not([multiple])')
  async function choose(input: typeof references, files: File[]) {
    Object.defineProperty(input.element, 'files', { value: files, configurable: true })
    await input.trigger('change')
  }
  return {
    wrapper, references, mask,
    add: (...files: File[]) => choose(references, files),
    setMask: (file: File) => choose(mask, [file]),
    remove: (position: number) => wrapper.get(`button[aria-label^="移除第 ${position} 张"]`).trigger('click'),
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  let nextId = 0
  createObjectURL.mockImplementation(() => `blob:upload-${++nextId}`)
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = createObjectURL
    static revokeObjectURL = revokeObjectURL
  })
  list.mockResolvedValue({ items: [key], pages: 1 })
  listImageModels.mockResolvedValue(['gpt-image-1'])
  generateImages.mockResolvedValue([{ url: 'data:image/png;base64,aGVsbG8=' }])
})
afterEach(() => vi.unstubAllGlobals())

describe('image workspace', () => {
  it('blocks users without a usable image group key', async () => {
    list.mockResolvedValue({ items: [{ ...key, group: { ...key.group, allow_image_generation: false } }], pages: 1 })
    const wrapper = render(); await flushPromises()
    expect(wrapper.text()).toContain('没有可用的生图密钥')
    expect(wrapper.get('[data-testid="submit"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
  it('uses the selected key, prevents duplicate submission, and displays results', async () => {
    let finish!: (images: unknown) => void
    generateImages.mockReturnValue(new Promise(resolve => { finish = resolve }))
    const wrapper = render(); await flushPromises()
    await wrapper.get('textarea').setValue('A cat')
    await wrapper.get('form').trigger('submit')
    expect(generateImages).toHaveBeenCalledTimes(1)
    expect(generateImages.mock.calls[0][0]).toBe('secret')
    expect(wrapper.get('[data-testid="submit"]').attributes('disabled')).toBeDefined()
    finish([{ url: 'data:image/png;base64,aGVsbG8=' }]); await flushPromises()
    expect(wrapper.find('[data-testid="result-image"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('secret')
    wrapper.unmount()
  })
  it('requires a source image in edit mode', async () => {
    const wrapper = render(); await flushPromises()
    await wrapper.get('[data-testid="edit-mode"]').trigger('click')
    await wrapper.get('textarea').setValue('Change the background')
    expect(wrapper.get('[data-testid="submit"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
  it('submits all displayed references in order across multiple selections and edits', async () => {
    const { wrapper, add, setMask, mask, remove } = await renderEditor()
    const first = imageFile('same.png')
    const second = imageFile('second.jpg', 'image/jpeg')
    const third = imageFile('third.webp', 'image/webp')
    const last = imageFile('same.png')
    const overlay = imageFile('mask.png')
    expect(mask.element.disabled).toBe(true)
    await add(first, second)
    await setMask(overlay)
    await add(third, last)
    await remove(2)
    expect(wrapper.findAll('ol img').map(img => img.attributes('src'))).toEqual([
      'blob:upload-1', 'blob:upload-4', 'blob:upload-5',
    ])
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:upload-2')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    const request = generateImages.mock.calls[0][1]
    expect(request.images).toHaveLength(3)
    expect(request.images[0]).toBe(first)
    expect(request.images[1]).toBe(third)
    expect(request.images[2]).toBe(last)
    expect(request.mask).toBe(overlay)
    await remove(1)
    expect(wrapper.find('[aria-label="移除蒙版"]').exists()).toBe(false)
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:upload-3')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(generateImages.mock.calls[1][1].mask).toBeUndefined()
    expect(generateImages.mock.calls[1][1].images[0]).toBe(third)
    wrapper.unmount()
    expect(revokeObjectURL.mock.calls.flat().sort()).toEqual(createObjectURL.mock.results.map(result => result.value))
  })
  it('rejects invalid batches without changing previous files and allows reselection up to 16', async () => {
    const { wrapper, add, references, remove } = await renderEditor()
    const first = imageFile('first.png')
    await add(first)
    await add(imageFile('second.png'), imageFile('bad.gif', 'image/gif'))
    expect(wrapper.get('[role="alert"]').text()).toContain('bad.gif')
    await add(imageFile('big.png', 'image/png', 20 * MIB + 1))
    expect(wrapper.get('[role="alert"]').text()).toContain('20 MiB')
    const more = Array.from({ length: 16 }, (_, i) => imageFile(`${i}.png`))
    await add(...more)
    expect(wrapper.get('[role="alert"]').text()).toContain('还可添加 15 张')
    expect(createObjectURL).toHaveBeenCalledTimes(1)
    await add(...more.slice(0, 15))
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(references.element.disabled).toBe(true)
    expect(document.activeElement).toBe(wrapper.get('ol button').element)
    await remove(1)
    await flushPromises()
    expect(references.element.disabled).toBe(false)
    expect(document.activeElement).toBe(references.element)
    await add(first)
    expect(wrapper.findAll('ol img')).toHaveLength(16)
    expect(wrapper.get('ol li:last-child').text()).toContain('first.png')
    wrapper.unmount()
  })
  it('counts the current mask once toward 90 MiB and retains it on failed replacements', async () => {
    const { wrapper, add, setMask } = await renderEditor()
    const fullSize = (name: string) => imageFile(name, 'image/png', 20 * MIB)
    await add(fullSize('1'), fullSize('2'), fullSize('3'), fullSize('4'))
    await setMask(imageFile('mask1.png', 'image/png', 8 * MIB))
    const replacement = imageFile('mask2.png', 'image/png', 10 * MIB)
    await setMask(replacement)
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:upload-5')
    await setMask(imageFile('bad.jpg', 'image/jpeg'))
    expect(wrapper.get('[role="alert"]').text()).toContain('PNG 蒙版')
    await setMask(imageFile('large.png', 'image/png', 10 * MIB + 1))
    expect(wrapper.get('[role="alert"]').text()).toContain('90 MiB')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(generateImages.mock.calls[0][1].mask).toBe(replacement)
    await setMask(replacement)
    await add(imageFile('extra.png', 'image/png', 1))
    expect(wrapper.get('[role="alert"]').text()).toContain('90 MiB')
    expect(wrapper.findAll('ol img')).toHaveLength(4)
    await wrapper.get('[aria-label="移除蒙版"]').trigger('click')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    await add(imageFile('extra.png'))
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.findAll('ol img')).toHaveLength(5)
    wrapper.unmount()
  })
  it('restores keyboard focus after Escape, mask removal and removing the last reference', async () => {
    const { wrapper, add, setMask, mask, references, remove } = await renderEditor()
    await add(imageFile('bird.png'))
    await setMask(imageFile('mask.png'))
    const button = wrapper.get<HTMLButtonElement>('button[aria-label^="预览第 1 张"]')
    button.element.focus()
    await button.trigger('click')
    await flushPromises()
    const dialog = document.querySelector('[role="dialog"]')
    expect(dialog?.querySelector('img')?.getAttribute('src')).toBe('blob:upload-1')
    expect(dialog?.contains(document.activeElement)).toBe(true)
    const tab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
    document.activeElement?.dispatchEvent(tab)
    expect(tab.defaultPrevented).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await vi.waitFor(() => expect(document.querySelector('[role="dialog"]')).toBeNull())
    expect(document.activeElement).toBe(button.element)
    await wrapper.get('[aria-label="移除蒙版"]').trigger('click')
    expect(document.activeElement).toBe(mask.element)
    await remove(1)
    await flushPromises()
    expect(document.activeElement).toBe(references.element)
    expect(mask.element.disabled).toBe(true)
    expect(wrapper.get('[data-testid="submit"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
  it('keeps the edit draft local to edit mode and releases its URLs when leaving in text mode', async () => {
    const { wrapper, add, setMask } = await renderEditor()
    await add(imageFile('source.png'))
    await setMask(imageFile('mask.png'))
    await wrapper.get('button[aria-pressed="false"]').trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(generateImages.mock.calls[0][1].images).toBeUndefined()
    expect(generateImages.mock.calls[0][1].mask).toBeUndefined()
    wrapper.unmount()
    expect(revokeObjectURL).toHaveBeenCalledTimes(2)
  })
  it('shows a gateway failure without automatically reissuing the request', async () => {
    generateImages.mockRejectedValue(new Error('quota exceeded'))
    const wrapper = render(); await flushPromises()
    await wrapper.get('textarea').setValue('A cat')
    await wrapper.get('form').trigger('submit'); await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('quota exceeded')
    expect(generateImages).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})

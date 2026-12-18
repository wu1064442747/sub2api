<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useEventListener } from '@vueuse/core'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import keysAPI from '@/api/keys'
import { generateImages, listImageModels, type GeneratedImage } from '@/api/images'
import type { ApiKey } from '@/types'

const keys = ref<ApiKey[]>([])
const keyId = ref<number>()
const selectedKey = computed(() => keys.value.find(key => key.id === keyId.value))
const models = ref<string[]>([])
const model = ref('')
const mode = ref<'generate' | 'edit'>('generate')
const prompt = ref('')
const size = ref('auto')
const quality = ref('auto')

const MIB = 1024 * 1024
const MAX_REFERENCES = 16
const MAX_FILE_MIB = 20
const MAX_TOTAL_MIB = 90
const referenceTypes = ['image/png', 'image/jpeg', 'image/webp']
type Upload = { file: File; url: string }
const references = ref<Upload[]>([])
const mask = ref<Upload>()
const preview = ref<Upload>()
const referenceInput = ref<HTMLInputElement>()
const referenceList = ref<HTMLOListElement>()
const previewFigure = ref<HTMLElement>()
const maskInput = ref<HTMLInputElement>()
const referenceError = ref('')
const maskError = ref('')
const referenceBytes = computed(() => references.value.reduce((sum, item) => sum + item.file.size, 0))
const totalBytes = computed(() => referenceBytes.value + (mask.value?.file.size ?? 0))

const loadingKeys = ref(true)
const loadingModels = ref(false)
const modelsReady = ref(false)
const busy = ref(false)
const error = ref('')
const elapsed = ref(0)
const history = ref<{ id: number; prompt: string; model: string; images: GeneratedImage[] }[]>([])
let modelController: AbortController | undefined
let generationController: AbortController | undefined
let timer: ReturnType<typeof setInterval> | undefined
let disposed = false
const canSubmit = computed(() => !!selectedKey.value && modelsReady.value && !!prompt.value.trim() && !busy.value && (mode.value === 'generate' || references.value.length > 0))

function message(cause: unknown) { return cause instanceof Error ? cause.message : '请求失败，请稍后重试。' }
async function loadKeys() {
  loadingKeys.value = true
  error.value = ''
  try {
    const all: ApiKey[] = []
    let page = 1
    while (true) {
      const response = await keysAPI.list(page, 100, { status: 'active' })
      all.push(...response.items)
      if (page >= response.pages) break
      page++
    }
    if (disposed) return
    keys.value = all.filter(key => key.status === 'active' && (!key.expires_at || Date.parse(key.expires_at) > Date.now()) && key.group?.platform === 'openai' && key.group.status === 'active' && key.group.allow_image_generation)
    keyId.value = keys.value[0]?.id
  } catch (cause) { if (!disposed) error.value = message(cause) }
  finally { loadingKeys.value = false }
}
watch(keyId, async () => {
  modelController?.abort()
  const controller = new AbortController()
  modelController = controller
  model.value = ''
  models.value = []
  modelsReady.value = false
  loadingModels.value = false
  if (!selectedKey.value) return
  loadingModels.value = true
  error.value = ''
  try {
    const available = await listImageModels(selectedKey.value.key, controller.signal)
    if (controller.signal.aborted || disposed) return
    models.value = available
    modelsReady.value = true
  } catch (cause) { if (!controller.signal.aborted && !disposed) error.value = message(cause) }
  finally { if (!controller.signal.aborted) loadingModels.value = false }
})

function takeFiles(event: Event) {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files ?? [])
  input.value = ''
  return files
}

function createUpload(file: File): Upload {
  return { file, url: URL.createObjectURL(file) }
}

// The close button is the only control in this preview.
useEventListener(() => previewFigure.value?.closest<HTMLElement>('[role="dialog"]'), 'keydown', event => {
  if (event.key === 'Tab') event.preventDefault()
})

async function selectReferences(event: Event) {
  const files = takeFiles(event)
  if (!files.length) return
  const remaining = MAX_REFERENCES - references.value.length
  if (files.length > remaining) {
    referenceError.value = `本次未添加。最多选择 ${MAX_REFERENCES} 张参考图，还可添加 ${remaining} 张。`
    return
  }
  // Validate the whole selection before appending so a skipped first file cannot change the mask target.
  let bytes = totalBytes.value
  for (const file of files) {
    if (!referenceTypes.includes(file.type) || file.size > MAX_FILE_MIB * MIB) {
      referenceError.value = `本次未添加。请将「${file.name}」换成不超过 ${MAX_FILE_MIB} MiB 的 PNG、JPEG 或 WebP 图片。`
      return
    }
    bytes += file.size
  }
  if (bytes > MAX_TOTAL_MIB * MIB) {
    referenceError.value = `本次未添加。参考图与蒙版合计不能超过 ${MAX_TOTAL_MIB} MiB，请减少图片或压缩后重选。`
    return
  }
  referenceError.value = ''
  references.value.push(...files.map(createUpload))
  if (references.value.length === MAX_REFERENCES) {
    await nextTick()
    referenceList.value?.querySelector('button')?.focus()
  }
}

function selectMask(event: Event) {
  const [file] = takeFiles(event)
  if (!file || !references.value.length) return
  if (file.type !== 'image/png' || file.size > MAX_FILE_MIB * MIB) {
    maskError.value = `请上传不超过 ${MAX_FILE_MIB} MiB 的 PNG 蒙版。`
    return
  }
  if (referenceBytes.value + file.size > MAX_TOTAL_MIB * MIB) {
    maskError.value = `参考图与蒙版合计不能超过 ${MAX_TOTAL_MIB} MiB，请压缩蒙版或移除参考图。`
    return
  }
  const replacement = createUpload(file)
  clearMask()
  mask.value = replacement
}

function clearMask() {
  if (mask.value) URL.revokeObjectURL(mask.value.url)
  mask.value = undefined
  maskError.value = ''
  referenceError.value = ''
}

function removeMask() {
  clearMask()
  maskInput.value?.focus()
}

async function removeReference(index: number) {
  const [removed] = references.value.splice(index, 1)
  URL.revokeObjectURL(removed.url)
  referenceError.value = ''
  maskError.value = ''
  if (index === 0) clearMask()
  await nextTick()
  referenceInput.value?.focus()
}

async function submit() {
  if (!canSubmit.value || !selectedKey.value) return
  busy.value = true
  error.value = ''
  elapsed.value = 0
  const request = {
    prompt: prompt.value,
    model: model.value,
    size: size.value,
    quality: quality.value,
    images: mode.value === 'edit' ? references.value.map(item => item.file) : undefined,
    mask: mode.value === 'edit' ? mask.value?.file : undefined,
  }
  generationController = new AbortController()
  timer = setInterval(() => { elapsed.value++ }, 1000)
  try {
    const images = await generateImages(selectedKey.value.key, request, generationController.signal)
    if (disposed) return
    history.value.unshift({ id: Date.now(), prompt: request.prompt, model: request.model || '自动', images })
    history.value = history.value.slice(0, 10)
  } catch (cause) {
    if (!disposed) error.value = `${message(cause)} 若请求超时或连接中断，请先查看用量记录；重新提交可能再次计费。`
  } finally {
    busy.value = false
    if (timer) clearInterval(timer)
  }
}
async function download(image: GeneratedImage, id: number) {
  try {
    const response = await fetch(image.url, { credentials: 'omit', referrerPolicy: 'no-referrer' })
    if (!response.ok) throw new Error(`下载失败（HTTP ${response.status}）`)
    const blob = await response.blob()
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `sub2api-${id}.${blob.type.includes('jpeg') ? 'jpg' : blob.type.includes('webp') ? 'webp' : 'png'}`
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch (cause) { error.value = `${message(cause)} 可点击“打开原图”后保存。` }
}
onMounted(loadKeys)
onBeforeUnmount(() => {
  disposed = true
  modelController?.abort()
  generationController?.abort()
  if (timer) clearInterval(timer)
  for (const item of references.value) URL.revokeObjectURL(item.url)
  clearMask()
})
</script>

<template>
  <AppLayout>
    <div class="image-workspace">
      <header class="mb-6">
        <h1 class="text-2xl font-semibold text-gray-900 dark:text-white">图片工作室</h1>
        <p class="mt-2 text-sm text-gray-500 dark:text-gray-400">用文字创造图片，或上传图片进行编辑。使用所选密钥的分组权限与计费规则。</p>
      </header>
      <div v-if="error" role="alert" class="mb-4 rounded-xl border border-red-200 bg-red-50 p-4 text-sm text-red-800 dark:border-red-900 dark:bg-red-950 dark:text-red-200">{{ error }}</div>
      <div v-if="loadingKeys" role="status" class="mb-4">正在加载可用密钥…</div>
      <div v-else-if="!keys.length" class="mb-4 rounded-xl border border-amber-200 bg-amber-50 p-4 text-sm text-amber-900">
        没有可用的生图密钥。请在 <RouterLink to="/keys" class="underline">API 密钥</RouterLink> 中创建或启用属于允许生图的 OpenAI 分组的密钥。
        <button type="button" class="ml-2 underline" @click="loadKeys">重新加载</button>
      </div>
      <div class="grid gap-6 lg:grid-cols-[minmax(300px,380px)_1fr]">
        <form class="studio-panel min-w-0 self-start" @submit.prevent="submit">
          <fieldset :disabled="busy" class="min-w-0 space-y-5">
            <legend class="sr-only">图片生成参数</legend>
            <div class="flex rounded-lg bg-gray-100 p-1 dark:bg-gray-800" role="group" aria-label="生成模式">
              <button type="button" :aria-pressed="mode === 'generate'" class="mode-button" :class="{ selected: mode === 'generate' }" @click="mode = 'generate'">文字生图</button>
              <button type="button" data-testid="edit-mode" :aria-pressed="mode === 'edit'" class="mode-button" :class="{ selected: mode === 'edit' }" @click="mode = 'edit'">图片编辑</button>
            </div>
            <label class="studio-label">使用密钥
              <select v-model="keyId" class="studio-input" :disabled="loadingKeys || !keys.length">
                <option v-for="key in keys" :key="key.id" :value="key.id">{{ key.name }} · {{ key.group?.name }}</option>
              </select>
            </label>
            <label class="studio-label">模型
              <select v-model="model" class="studio-input" :disabled="loadingModels || !modelsReady">
                <option value="">自动（由网关选择）</option>
                <option v-for="name in models" :key="name" :value="name">{{ name }}</option>
              </select>
              <span v-if="loadingModels" class="text-xs text-gray-500" role="status">正在读取分组模型…</span>
            </label>
            <div v-if="mode === 'edit'" class="space-y-4">
              <div class="studio-label">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <span>参考图</span>
                  <span class="upload-hint tabular-nums" role="status">已选 {{ references.length }} / {{ MAX_REFERENCES }} 张</span>
                </div>
                <label class="upload-picker">
                  <Icon name="upload" size="sm" aria-hidden="true" />
                  {{ references.length === MAX_REFERENCES ? '已达上限，移除后可添加' : references.length ? '继续添加参考图' : '选择参考图（可多选）' }}
                  <input
                    ref="referenceInput"
                    type="file"
                    multiple
                    :accept="referenceTypes.join(',')"
                    :disabled="references.length >= MAX_REFERENCES"
                    aria-describedby="references-hint"
                    class="sr-only"
                    @change="selectReferences"
                  />
                </label>
                <p id="references-hint" class="upload-hint">
                  PNG、JPEG 或 WebP，每张最多 {{ MAX_FILE_MIB }} MiB。<br />
                  含蒙版 {{ (totalBytes / MIB).toFixed(2) }} / {{ MAX_TOTAL_MIB }} MiB，按列表顺序提交。
                </p>
                <p v-if="referenceError" role="alert" class="upload-error">{{ referenceError }}</p>
                <ol v-if="references.length" ref="referenceList" aria-label="参考图提交顺序" class="max-h-72 divide-y divide-gray-200 overflow-y-auto dark:divide-gray-700">
                  <li v-for="(item, index) in references" :key="item.url" class="flex items-center gap-2 py-1.5">
                    <button
                      type="button"
                      class="upload-preview"
                      :aria-label="`预览第 ${index + 1} 张参考图 ${item.file.name}`"
                      @click="preview = item"
                    >
                      <img :src="item.url" alt="" class="upload-thumbnail" />
                      <span class="min-w-0">
                        <span class="block truncate">{{ item.file.name }}</span>
                        <span class="upload-hint">
                          第 {{ index + 1 }} 张<span class="ml-3">{{ (item.file.size / MIB).toFixed(2) }} MiB</span>
                        </span>
                      </span>
                    </button>
                    <button
                      type="button"
                      class="remove-upload"
                      :aria-label="`移除第 ${index + 1} 张参考图 ${item.file.name}${index === 0 && mask ? '及蒙版' : ''}`"
                      @click="removeReference(index)"
                    >移除</button>
                  </li>
                </ol>
              </div>
              <div class="studio-label">
                <span>蒙版（可选）</span>
                <label class="upload-picker">
                  <Icon name="upload" size="sm" aria-hidden="true" />
                  {{ mask ? '更换 PNG 蒙版' : '选择 PNG 蒙版' }}
                  <input
                    ref="maskInput"
                    type="file"
                    accept="image/png"
                    :disabled="!references.length"
                    aria-describedby="mask-hint"
                    class="sr-only"
                    @change="selectMask"
                  />
                </label>
                <p id="mask-hint" class="upload-hint">
                  蒙版仅用于第 1 张参考图，需与它同尺寸，最多 {{ MAX_FILE_MIB }} MiB。透明区域为编辑范围。需原生图片账号支持。
                </p>
                <p v-if="maskError" role="alert" class="upload-error">{{ maskError }}</p>
                <div v-if="mask" class="flex items-center gap-2">
                  <button type="button" class="upload-preview" :aria-label="`预览蒙版 ${mask.file.name}`" @click="preview = mask">
                    <img :src="mask.url" alt="编辑蒙版" class="upload-thumbnail" />
                    <span class="min-w-0">
                      <span class="block truncate">{{ mask.file.name }}</span>
                      <span class="upload-hint">随第 1 张一起移除</span>
                    </span>
                  </button>
                  <button type="button" class="remove-upload" aria-label="移除蒙版" @click="removeMask">移除</button>
                </div>
              </div>
            </div>
            <label class="studio-label">{{ mode === 'edit' ? '描述你想修改的内容' : '描述你想生成的图片' }}
              <textarea v-model="prompt" required rows="5" class="studio-input resize-y" placeholder="例如：一只坐在窗边的橘猫，温暖的午后阳光，水彩风格" />
            </label>
            <div class="grid grid-cols-2 gap-3">
              <label class="studio-label">尺寸
                <select v-model="size" class="studio-input">
                  <option value="auto">自动</option><option value="1024x1024">正方形 1024 × 1024</option><option value="1536x1024">横向 1536 × 1024</option><option value="1024x1536">竖向 1024 × 1536</option>
                </select>
              </label>
              <label class="studio-label">质量
                <select v-model="quality" class="studio-input"><option value="auto">自动</option><option value="low">低</option><option value="medium">中</option><option value="high">高</option></select>
              </label>
            </div>
            <p class="text-xs leading-relaxed text-gray-500">指定模型、尺寸或质量需要原生图片账号。默认“自动”兼容基础图片桥接。每次提交生成 1 张图片。</p>
            <button data-testid="submit" type="submit" :disabled="!canSubmit" class="w-full rounded-xl bg-primary-600 px-4 py-3 font-medium text-white hover:bg-primary-700 disabled:cursor-not-allowed disabled:opacity-50">{{ busy ? `正在生成 · ${elapsed} 秒` : mode === 'edit' ? '编辑图片' : '生成图片' }}</button>
          </fieldset>
          <p v-if="busy" role="status" aria-live="polite" class="mt-3 text-sm text-gray-500">正在等待图片服务返回，请保持页面打开。离开页面不会保证取消上游生成或计费。</p>
        </form>
        <section class="min-w-0" aria-label="图片结果">
          <div class="mb-4 flex items-center justify-between">
            <h2 class="font-semibold text-gray-900 dark:text-white">本次会话的作品</h2>
            <RouterLink to="/usage" class="text-sm text-primary-600">查看用量记录 →</RouterLink>
          </div>
          <p class="mb-4 text-xs text-gray-500">最多保留最近 10 次结果，离开或刷新页面后清空。请及时下载需要保留的图片。</p>
          <div v-if="!history.length" class="studio-panel flex min-h-[420px] flex-col items-center justify-center border-dashed text-center">
            <span class="mb-4 text-5xl text-gray-300" aria-hidden="true">▧</span>
            <h3 class="font-medium text-gray-800 dark:text-gray-200">{{ busy ? '图片正在创作中' : '从一个想法开始' }}</h3>
            <p class="mt-2 text-sm text-gray-500">{{ busy ? '生成完成后会在这里显示。' : '输入描述，或上传图片开启编辑。' }}</p>
          </div>
          <article v-for="entry in history" :key="entry.id" class="studio-panel mb-5">
            <div class="mb-4 flex items-start justify-between gap-3">
              <div class="min-w-0"><p class="whitespace-pre-wrap break-words text-sm text-gray-800 dark:text-gray-200">{{ entry.prompt }}</p><p class="mt-1 text-xs text-gray-500">{{ entry.model }} · {{ new Date(entry.id).toLocaleTimeString() }}</p></div>
              <button type="button" :disabled="busy" class="shrink-0 text-sm text-primary-600" @click="prompt = entry.prompt">复用描述</button>
            </div>
            <div v-for="(image, index) in entry.images" :key="index">
              <img data-testid="result-image" :src="image.url" :alt="entry.prompt" referrerpolicy="no-referrer" class="mx-auto max-h-[640px] w-full rounded-lg object-contain" />
              <p v-if="image.revisedPrompt" class="mt-2 text-xs text-gray-500">{{ image.revisedPrompt }}</p>
              <div class="mt-4 flex gap-4 text-sm text-primary-600">
                <button type="button" @click="download(image, entry.id)">下载图片</button>
                <a :href="image.url" target="_blank" rel="noopener noreferrer">打开原图</a>
              </div>
            </div>
          </article>
        </section>
      </div>
    </div>
    <BaseDialog :show="!!preview" title="图片预览" width="wide" close-on-click-outside @close="preview = undefined">
      <figure v-if="preview" ref="previewFigure">
        <img :src="preview.url" :alt="preview.file.name" class="mx-auto max-h-[70vh] rounded-lg object-contain" />
        <figcaption class="mt-2 break-all text-center text-sm">{{ preview.file.name }}</figcaption>
      </figure>
    </BaseDialog>
  </AppLayout>
</template>

<style scoped>
.studio-panel { @apply rounded-2xl border border-gray-200 bg-white p-5 dark:border-gray-700 dark:bg-gray-900; }
.studio-label { @apply flex flex-col gap-2 text-sm font-medium text-gray-700 dark:text-gray-200; }
.studio-input { @apply w-full rounded-lg border border-gray-300 bg-white px-3 py-2 text-sm font-normal text-gray-900 focus:border-primary-500 focus:outline-none focus:ring-2 focus:ring-primary-500/20 disabled:opacity-50 dark:border-gray-600 dark:bg-gray-800 dark:text-white; }
.mode-button { @apply flex-1 rounded-md px-3 py-2 text-sm text-gray-500; }
.mode-button.selected { @apply bg-white font-medium text-primary-600 shadow-sm dark:bg-gray-700 dark:text-primary-400; }
.upload-picker { @apply relative flex min-h-11 cursor-pointer items-center justify-center gap-2 rounded-lg border border-gray-300 px-3 py-2 hover:bg-gray-50 dark:border-gray-600 dark:bg-gray-800 dark:hover:bg-gray-700; }
.upload-picker:has(:disabled) { @apply cursor-not-allowed opacity-50; }
.upload-hint { @apply text-xs font-normal leading-relaxed text-gray-600 dark:text-gray-400; }
.upload-error { @apply break-words text-sm font-normal text-red-700 dark:text-red-300; }
.upload-preview { @apply flex min-w-0 flex-1 cursor-zoom-in items-center gap-3 rounded-lg text-left font-normal hover:bg-gray-50 dark:hover:bg-gray-800; }
.upload-thumbnail { @apply h-14 w-14 shrink-0 rounded-lg bg-gray-50 object-contain dark:bg-gray-800; }
.remove-upload { @apply min-h-11 min-w-11 shrink-0 rounded-lg font-normal text-red-700 hover:bg-red-50 dark:text-red-400 dark:hover:bg-red-950; }
.upload-picker:focus-within, .upload-preview:focus-visible, .remove-upload:focus-visible { @apply outline outline-2 -outline-offset-2 outline-primary-700 dark:outline-primary-400; }
</style>

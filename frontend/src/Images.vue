<script setup lang="ts">
import { computed, ref } from 'vue'
import { Check, ChevronRight, Download, Image as ImageIcon, Search, X } from 'lucide-vue-next'
import { Popup, PullRefresh } from 'vant'
import { size, useStore, type ImageOptions, type Video } from './store'
import ListPager from './ListPager.vue'
import { useMediaLibrary } from './mediaLibrary'

const s = useStore()
const data = computed(() => s.state!)
const search = ref('')
const edit = ref(false)
const pull = ref(false)
const preview = ref<Video>()
const previewFailed = ref(false)
const options = ref<Omit<ImageOptions, 'MaxEdge'>>({ Format: 'jpeg', Quality: 85 })
const { list, loading, error, retry, goTo, selected, chosen, choosingAll, toggle, toggleAll,
  allSelected } = useMediaLibrary('images', computed(() => ({ q: search.value })))

const edgeLimit = 65500
const edgeChoice = ref<'original' | 'manual' | number>('original')
const manualEdge = ref<number | ''>('')
const pixels = new Intl.NumberFormat('zh-CN')
const originalEdges = computed(() => {
  let smallest = Infinity
  let largest = 0
  for (const image of chosen.value) {
    const edge = Math.max(image.Width, image.Height)
    smallest = Math.min(smallest, edge)
    largest = Math.max(largest, edge)
  }
  return { smallest, largest }
})
const mixedSizes = computed(() => chosen.value.length > 1 && originalEdges.value.smallest !== originalEdges.value.largest)
const edgePresets = computed(() => {
  const { largest } = originalEdges.value
  const edges = [0.75, 0.5, 0.25].map((scale) => Math.min(edgeLimit, Math.floor(largest * scale)))
  return [...new Set(edges)].filter((edge) => edge > 0 && edge < largest)
})
const activeEdge = computed(() => {
  const choice = edgeChoice.value
  return typeof choice === 'number' && !edgePresets.value.includes(choice) ? 'original' : choice
})
const originalTooLarge = computed(() => options.value.Format === 'jpeg' &&
  activeEdge.value === 'original' && originalEdges.value.largest > edgeLimit)

function open(img: Video) {
  previewFailed.value = false
  preview.value = img
}
async function refresh() {
  await s.post('scan')
  pull.value = false
}
async function start() {
  if (!chosen.value.length || s.busy || originalTooLarge.value) return
  const choice = activeEdge.value
  const edge = choice === 'original' ? 0 : choice === 'manual' ? manualEdge.value : choice
  if (typeof edge !== 'number' || !Number.isInteger(edge) || edge < 0 || edge > edgeLimit ||
    (choice === 'manual' && edge === 0)) return
  const ids = new Set(chosen.value.map((v) => v.ID))
  const existing = new Set(s.jobs.map((j) => j.ID))
  const image: ImageOptions = { ...options.value, MaxEdge: edge }
  if (await s.post('images/jobs', { IDs: [...ids], Image: image }, '已提交图片压缩')) {
    edit.value = false
    selected.clear()
    s.showSubmittedTasks((j) => !!j.Image && !existing.has(j.ID) && ids.has(j.Source.ID))
  }
}
</script>

<template>
  <PullRefresh v-model="pull" @refresh="refresh" pulling-text="下拉扫描" loosing-text="松开扫描" loading-text="扫描中">
    <div class="field">
      <Search /><input v-model="search" placeholder="搜索图片或路径" aria-label="搜索图片" />
      <button v-if="search" aria-label="清除搜索" @click="search = ''"><X /></button>
    </div>
    <div class="row">
      <h3>图片文件 <small v-if="list">{{ list.total }}</small></h3>
      <button v-if="list?.total" class="link" :disabled="loading || choosingAll" @click="toggleAll">{{ choosingAll ? '正在选择…' : allSelected ? '取消全选' : '全选' }}</button>
    </div>
    <p v-if="!list && loading" role="status">正在加载图片…</p>
    <div v-if="error" class="row warn" role="alert">{{ error }}<button class="link" @click="retry++">重试</button></div>
    <div v-if="list && !list.total" class="empty card">
      <ImageIcon />
      <h3>{{ data.scanning ? '扫描中…' : search ? '暂无匹配图片' : '暂无待压缩图片' }}</h3>
      <template v-if="!search">
        <p>支持静态 HEIC/HEIF、JPEG、PNG 和 WebP<span v-if="data.config.ImageThreshold"> · 大于 {{ size(data.config.ImageThreshold * 1e6) }}</span></p>
        <p class="path">{{ data.config.Sources.join('、') }}</p>
        <button class="secondary" @click="s.navigate(3)">监控设置<ChevronRight /></button>
      </template>
    </div>
    <div class="grid gap-3 lg:grid-cols-2">
      <article v-for="img in list?.items" :key="img.ID" class="card file" :class="{ picked: selected.has(img.ID) }">
        <button type="button" class="thumbnail" :aria-label="'预览 ' + img.Name" @click="open(img)">
          <ImageIcon />
          <img loading="lazy" decoding="async" :src="'/api/media/' + img.ID + '/thumb'" alt=""
            @error="($event.target as HTMLImageElement).hidden = true" />
        </button>
        <button type="button" class="filemain" @click="toggle(img)" :aria-pressed="selected.has(img.ID)">
          <div class="min-w-0">
            <h3 class="truncate">{{ img.Name }}</h3>
            <strong>{{ size(img.Size) }}</strong>
            <p class="truncate">{{ img.Width }}×{{ img.Height }} · {{ img.Codec }}</p>
          </div>
          <span class="check"><Check v-if="selected.has(img.ID)" :size="15" /></span>
        </button>
      </article>
    </div>
    <ListPager v-if="list" :page="list.page" :pages="list.pages" :loading="loading" @change="goTo" />
  </PullRefresh>
  <div v-if="chosen.length" class="bar library-actions">
    <strong>已选 {{ chosen.length }} 个</strong>
    <button class="link" @click="selected.clear()">清空</button>
    <button class="primary ml-auto" @click="edit = true">配置压缩<ChevronRight /></button>
  </div>
  <Popup v-model:show="edit" round closeable position="bottom">
    <form class="panel" @submit.prevent="start">
      <h2>图片压缩设置</h2>
      <label class="row">输出格式<select v-model="options.Format">
        <option value="jpeg">JPEG</option>
        <option value="png">PNG</option>
      </select></label>
      <label v-if="options.Format === 'jpeg'" class="row">画质 (1–100)<input v-model.number="options.Quality" type="number" min="1" max="100" required /></label>
      <fieldset v-if="chosen.length" class="image-edge-options">
        <legend>输出最长边</legend>
        <p class="image-edge-source">
          原图最长边 <strong><template v-if="mixedSizes">{{ pixels.format(originalEdges.smallest) }}–</template>{{ pixels.format(originalEdges.largest) }} 像素</strong>
        </p>
        <div class="image-edge-choices">
          <button type="button" class="secondary" :aria-pressed="activeEdge === 'original'" @click="edgeChoice = 'original'">
            保留原尺寸
          </button>
          <button v-for="edge in edgePresets" :key="edge" type="button" class="secondary"
            :aria-pressed="activeEdge === edge" @click="edgeChoice = edge">{{ pixels.format(edge) }} px</button>
          <button type="button" class="secondary" :aria-pressed="activeEdge === 'manual'" @click="edgeChoice = 'manual'">
            手动指定
          </button>
        </div>
        <label v-if="activeEdge === 'manual'" class="row">
          自定义最长边 (像素)
          <input v-model.number="manualEdge" type="number" inputmode="numeric" min="1" :max="edgeLimit" placeholder="输入像素" required />
        </label>
        <p v-if="mixedSizes" class="mt-2">候选值按本批最大原图计算，小于所选上限的图片保留原尺寸。</p>
        <p v-if="originalTooLarge" class="warn">JPEG 的最长边上限为 {{ pixels.format(edgeLimit) }} 像素，请设置最长边或选择 PNG。</p>
      </fieldset>
      <p class="mt-2">{{ options.Format === 'png' ? 'PNG 保留透明区域。' : 'JPEG 中的透明区域会填白。' }}</p>
      <button class="primary w-full mt-3" :disabled="s.busy || !chosen.length || originalTooLarge">开始压缩 {{ chosen.length }} 张图片</button>
    </form>
  </Popup>
  <Popup :show="!!preview" position="bottom" round closeable @close="preview = undefined">
    <div v-if="preview" class="panel">
      <h2 class="path">{{ preview.Name }}</h2>
      <img v-if="!previewFailed" class="image-preview" :src="'/api/media/' + preview.ID + '/source'" :alt="preview.Name" @error="previewFailed = true" />
      <p v-else class="warn">图片无法预览，请检查源文件是否已变动。</p>
      <p class="path">{{ preview.Path }}</p>
      <a class="link" :href="'/api/media/' + preview.ID + '/source?download=1'" download><Download />下载原图</a>
    </div>
  </Popup>
</template>

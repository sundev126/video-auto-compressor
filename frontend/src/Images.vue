<script setup lang="ts">
import { computed, ref } from 'vue'
import { Check, ChevronRight, Download, Image as ImageIcon, Search, X } from 'lucide-vue-next'
import { Popup, PullRefresh } from 'vant'
import { size, useStore, type ImageOptions, type Video } from './store'

const s = useStore()
const data = computed(() => s.state!)
const selected = ref(new Set<string>())
const search = ref('')
const edit = ref(false)
const pull = ref(false)
const preview = ref<Video>()
const previewFailed = ref(false)
const options = ref<ImageOptions>({ Format: 'jpeg', Quality: 85, MaxEdge: 0 })
const list = computed(() => data.value.images.filter((v) => v.Path.toLowerCase().includes(search.value.trim().toLowerCase())))
const chosen = computed(() => data.value.images.filter((v) => selected.value.has(v.ID)))
const allSelected = computed(() => list.value.length > 0 && list.value.every((v) => selected.value.has(v.ID)))

function toggle(id: string) {
  if (selected.value.has(id)) selected.value.delete(id)
  else selected.value.add(id)
}
function toggleAll() {
  const clear = allSelected.value
  for (const img of list.value) {
    if (clear) selected.value.delete(img.ID)
    else selected.value.add(img.ID)
  }
}
function open(img: Video) {
  previewFailed.value = false
  preview.value = img
}
async function refresh() {
  await s.post('scan')
  pull.value = false
}
async function start() {
  if (!chosen.value.length || s.busy) return
  const ids = new Set(chosen.value.map((v) => v.ID))
  const existing = new Set(s.jobs.map((j) => j.ID))
  if (await s.post('images/jobs', { IDs: [...ids], Image: options.value }, '已提交图片压缩')) {
    edit.value = false
    selected.value.clear()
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
      <h3>图片文件 <small>{{ list.length }}</small></h3>
      <button v-if="list.length" class="link" @click="toggleAll">{{ allSelected ? '取消全选' : '全选' }}</button>
    </div>
    <div v-if="!list.length" class="empty card">
      <ImageIcon />
      <h3>{{ data.scanning ? '扫描中…' : search ? '暂无匹配图片' : '暂无待压缩图片' }}</h3>
      <template v-if="!search">
        <p>支持静态 HEIC/HEIF、JPEG、PNG 和 WebP<span v-if="data.config.ImageThreshold"> · 大于 {{ size(data.config.ImageThreshold * 1e6) }}</span></p>
        <p class="path">{{ data.config.Sources.join('、') }}</p>
        <button class="secondary" @click="s.navigate(3)">监控设置<ChevronRight /></button>
      </template>
    </div>
    <div class="grid gap-3 lg:grid-cols-2">
      <article v-for="img in list" :key="img.ID" class="card file" :class="{ picked: selected.has(img.ID) }">
        <button type="button" class="thumbnail" :aria-label="'预览 ' + img.Name" @click="open(img)">
          <ImageIcon />
          <img loading="lazy" :src="'/api/media/' + img.ID + '/thumb'" alt=""
            @error="($event.target as HTMLImageElement).hidden = true" />
        </button>
        <button type="button" class="filemain" @click="toggle(img.ID)" :aria-pressed="selected.has(img.ID)">
          <div class="min-w-0">
            <h3 class="truncate">{{ img.Name }}</h3>
            <strong>{{ size(img.Size) }}</strong>
            <p class="truncate">{{ img.Width }}×{{ img.Height }} · {{ img.Codec }}</p>
          </div>
          <span class="check"><Check v-if="selected.has(img.ID)" :size="15" /></span>
        </button>
      </article>
    </div>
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
      <label class="row">最长边 (像素)<input v-model.number="options.MaxEdge" type="number" min="0" max="65500" required /></label>
      <p>最长边填 0 保留原尺寸。{{ options.Format === 'png' ? 'PNG 保留透明区域。' : 'JPEG 中的透明区域会填白。' }}</p>
      <button class="primary w-full mt-3" :disabled="s.busy || !chosen.length">开始压缩 {{ chosen.length }} 张图片</button>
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

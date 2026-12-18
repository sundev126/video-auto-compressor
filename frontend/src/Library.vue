<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  Search,
  SlidersHorizontal,
  Check,
  ChevronRight,
  FolderOpen,
  MoreHorizontal,
  Play,
  Trash2,
  X,
} from 'lucide-vue-next'
import { Popup, PullRefresh } from 'vant'
import { useStore, ask, size, duration, change, type Video } from './store'
import OptionsPanel from './OptionsPanel.vue'
import LibraryPreview from './LibraryPreview.vue'
import ListPager from './ListPager.vue'
import { useMediaLibrary } from './mediaLibrary'
const s = useStore()
const data = computed(() => s.state!)
const search = ref(''),
  sorting = ref('Size'),
  codec = ref(''),
  folder = ref(''),
  ignored = ref(false),
  filters = ref(false),
  edit = ref(false),
  detail = ref<Video>(),
  preview = ref<Video>(),
  pull = ref(false)
const { list, lastSummary: summary, loading, error, retry, goTo, selected, chosen, choosingAll,
  toggle, toggleAll, allSelected } = useMediaLibrary('videos', computed(() => ({
  q: search.value, sort: sorting.value, codec: codec.value, folder: folder.value, ignored: ignored.value,
})))
function select(v: Video) {
  if (ignored.value) detail.value = v
  else toggle(v)
}
async function refresh() {
  await s.post('scan')
  pull.value = false
}
async function toggleIgnore(v: Video) {
  if (await s.post('ignore/' + v.ID)) detail.value = undefined
}
async function deleteVideos(videos: Video[]) {
  if (s.busy || data.value.readonly || !videos.length) return
  const ids = new Set(videos.map((v) => v.ID))
  const description = videos.length === 1 ? videos[0].Name : '选中的 ' + videos.length + ' 个视频'
  if (!(await ask(
    '删除视频并保留备份？',
    '将从源目录移除 ' + description + '。原片会备份到 ' + data.value.out +
      '/.vac-backup，保留 ' + data.value.config.BackupDays + ' 天。可在任务 → 已完成中恢复。',
    '删除并备份',
  ))) return
  const existing = new Set(s.jobs.map((j) => j.ID))
  if (await s.post('videos/delete', { IDs: [...ids], Confirm: true }, '已提交删除')) {
    for (const id of ids) selected.delete(id)
    detail.value = undefined
    s.showSubmittedTasks((j) => !existing.has(j.ID) && !!j.SourceDeletion && ids.has(j.Source.ID))
  }
}
async function permanentlyDeleteVideo(video: Video) {
  if (s.busy || data.value.readonly) return
  if (!(await ask(
    '永久删除视频？',
    '将直接删除 ' + video.Name + '（' + size(video.Size) + '）。不会创建备份，删除后无法在 VAC 恢复。',
    '永久删除',
    '#b42318',
  ))) return
  const existing = new Set(s.jobs.map((j) => j.ID))
  if (await s.post('videos/delete-permanently', { ID: video.ID, Confirm: true }, '已提交直接删除')) {
    selected.delete(video.ID)
    detail.value = undefined
    s.showSubmittedTasks((j) => !existing.has(j.ID) && !!j.PermanentDeletion && j.Source.ID === video.ID)
  }
}
</script>
<template>
  <PullRefresh
    v-model="pull"
    @refresh="refresh"
    pulling-text="下拉扫描"
    loosing-text="松开扫描"
    loading-text="扫描中"
  >
    <div class="overview">
      <div>
        <span>待压缩视频</span><strong>{{ summary?.count ?? 0 }} <small>个</small></strong>
      </div>
      <div>
        <span>文件总大小</span><strong>{{ size(summary?.bytes ?? 0) }}</strong>
      </div>
      <div v-if="summary?.bytes && summary.estimate !== null" class="summary">
        默认参数预计{{ change(summary.bytes, summary.estimate) }} · {{ size(summary.estimate) }}
      </div>
      <div v-else class="summary">
        监控 {{ data.config.Sources.length }} 个目录 · 大于 {{ size(data.config.Threshold * 1e6) }}
      </div>
      <img src="/film.svg" alt="" />
    </div>
    <div class="flex gap-2 mt-5">
      <div class="field grow">
        <Search /><input placeholder="搜索视频或路径" v-model="search" aria-label="搜索视频" /><button
          v-if="search"
          aria-label="清除搜索"
          @click="search = ''"
        >
          <X />
        </button>
      </div>
      <button class="secondary" @click="filters = true"><SlidersHorizontal />筛选</button>
    </div>
    <div class="row">
      <h3>
        {{ ignored ? '已忽略' : '视频文件' }} <small v-if="list">{{ list.total }}</small>
      </h3>
      <button v-if="list?.total && !ignored" class="link" :disabled="loading || choosingAll" @click="toggleAll">
        {{ choosingAll ? '正在选择…' : allSelected ? '取消全选' : '全选' }}</button
      ><button v-if="ignored" class="link" @click="ignored = false">返回列表</button>
    </div>
    <p v-if="!list && loading" role="status">正在加载视频…</p>
    <div v-if="error" class="row warn" role="alert">{{ error }}<button class="link" @click="retry++">重试</button></div>
    <div v-if="list && !list.total" class="empty card">
      <FolderOpen />
      <h3>{{ data.scanning ? '扫描中…' : summary?.count || ignored ? '暂无匹配视频' : '暂无待压缩视频' }}</h3>
      <p v-if="!summary?.count && !ignored">正在查找大于 {{ size(data.config.Threshold * 1e6) }} 的视频</p>
      <p class="path">{{ data.config.Sources.join('、') }}</p>
      <button class="secondary" @click="s.navigate(3)">监控设置<ChevronRight /></button>
    </div>
    <div class="grid gap-3 lg:grid-cols-2">
      <article v-for="v in list?.items" :key="v.ID" class="card file" :class="{ picked: selected.has(v.ID) }">
        <button type="button" class="thumbnail" :aria-label="'预览 ' + v.Name" @click="preview = v">
          <img
            loading="lazy"
            decoding="async"
            :src="'/api/media/' + v.ID + '/thumb'"
            alt=""
            @error="($event.target as HTMLElement).hidden = true"
          />
          <span class="thumbnail-play" aria-hidden="true"><Play /></span>
          <small aria-hidden="true">{{ duration(v.Duration) }}</small>
        </button>
        <button type="button" class="filemain" @click="select(v)" :aria-pressed="selected.has(v.ID)">
          <div class="min-w-0">
            <h3 class="truncate">{{ v.Name }}</h3>
            <strong>{{ size(v.Size) }}</strong>
            <p class="truncate">{{ v.Width }}×{{ v.Height }} · {{ v.Codec }}</p>
          </div>
          <span v-if="!ignored" class="check"><Check v-if="selected.has(v.ID)" :size="15" /></span>
        </button>
        <button class="icon more" aria-label="文件详情" @click="detail = v"><MoreHorizontal /></button>
      </article>
    </div>
    <ListPager v-if="list" :page="list.page" :pages="list.pages" :loading="loading" @change="goTo" />
  </PullRefresh>
  <div v-if="chosen.length" class="bar library-actions">
    <div class="flex items-center gap-2">
      <strong>已选 {{ chosen.length }} 个</strong>
      <button class="link" @click="selected.clear()">清空</button>
    </div>
    <div class="flex items-center gap-2 ml-auto">
      <button class="link error" :disabled="s.busy || data.readonly" @click="deleteVideos(chosen)">删除并备份</button>
      <button class="primary" @click="edit = true">配置压缩<ChevronRight /></button>
    </div>
  </div>
  <Popup v-model:show="filters" position="bottom" round closeable
    ><div class="panel">
      <h2>筛选与排序</h2>
      <label class="row"
        >文件状态<select v-model="ignored">
          <option :value="false">待压缩</option>
          <option :value="true">已忽略</option>
        </select></label
      >
      <label class="row"
        >排序<select v-model="sorting">
          <option
            v-for="(n, k) in {
              Size: '大小',
              Duration: '时长',
              Bitrate: '码率',
              Height: '分辨率',
              Modified: '修改时间',
            }"
            :value="k"
          >
            {{ n }}从高到低
          </option>
        </select></label
      >
      <label class="row"
        >视频编码<select v-model="codec">
          <option value="">全部</option>
          <option v-for="c in summary?.codecs">{{ c }}</option>
        </select></label
      >
      <label class="row"
        >监控目录<select v-model="folder">
          <option value="">全部</option>
          <option v-for="f in data.config.Sources">{{ f }}</option>
        </select></label
      >
      <button class="primary w-full mt-3" @click="filters = false">完成</button>
    </div></Popup
  >
  <Popup :show="!!detail" @close="detail = undefined" round closeable position="bottom"
    ><div v-if="detail" class="panel">
      <h2>文件详情</h2>
      <p class="path">{{ detail.Path }}</p>
      <div class="row">
        {{ detail.Codec }} · {{ detail.Bitrate }} kbps · {{ detail.Audio }} 音轨 · {{ detail.Subs }} 字幕
      </div>
      <button
        class="secondary w-full"
        @click="toggleIgnore(detail)"
      >
        {{ ignored ? '恢复显示' : '忽略此视频' }}
      </button>
      <button
        class="link error w-full mt-2"
        :disabled="s.busy || data.readonly"
        @click="deleteVideos([detail])"
      ><Trash2 />{{ data.readonly ? '源目录只读' : '删除并备份' }}</button>
      <button
        type="button"
        class="link error w-full"
        :disabled="s.busy || data.readonly"
        @click="permanentlyDeleteVideo(detail)"
      ><Trash2 />直接删除</button>
    </div></Popup
  >
  <LibraryPreview v-if="preview" :video="preview" @close="preview = undefined" />
  <OptionsPanel v-if="edit && chosen.length" :videos="chosen" @close="edit = false" />
</template>

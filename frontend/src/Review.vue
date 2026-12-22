<script setup lang="ts">
import { computed, ref } from 'vue'
import { PlaySquare, ChevronRight, Download, Image as ImageIcon } from 'lucide-vue-next'
import { ActionSheet, Popup, showToast, type ActionSheetAction } from 'vant'
import { ask, useStore, size, change, duration, type Job } from './store'
import ListPager from './ListPager.vue'
import { useListPage } from './listPage'
const s = useStore()
const { visible, page, pages, goTo } = useListPage(computed(() => s.review))
const current = ref(''),
  kind = ref('result'),
  player = ref<HTMLVideoElement>(),
  time = ref(0),
  unplayable = ref(false)
const item = computed(() => s.review.find((j) => j.ID === current.value))
const url = computed(() => '/api/media/' + current.value + '/' + kind.value)
let listScrollTop = 0
const selected = ref(new Set<string>())
const chosen = computed(() => s.review.filter((job) => selected.value.has(job.ID)))
const pageSelected = computed(() => visible.value.length > 0 &&
  visible.value.every((job) => selected.value.has(job.ID)))
const batchOpen = ref(false)
const batchErrors = ref<{ id: string; name: string; reason: string }[]>([])
const batchActions = computed(() => [
  { code: 'replace', name: '替换源文件', description: '使用压缩结果替换，并保留源文件备份。更换格式时扩展名随结果变更。', replacement: true },
  { code: 'replace-permanently', name: '替换并删除源文件', description: '更换格式时扩展名随结果变更。替换成功后将永久删除源文件，无法通过 VAC 恢复。', replacement: true, color: '#b42318' },
  { code: 'dismiss', name: '保留压缩结果', description: '保留输出文件，原文件可重新压缩。' },
  { code: 'delete', name: '删除压缩结果', description: '永久删除这些输出文件，保留原文件。', color: '#b42318' },
].map((action) => ({ ...action, disabled: s.busy || (action.replacement && !!s.state?.readonly) })))
const comparison = computed(() => {
  const j = item.value
  if (!j) return []
  const bytes = ['大小', size(j.Source.Size), size(j.Result.Size)]
  const codec = ['编码', j.Source.Codec, j.Result.Codec]
  const dimensions = [j.Image ? '尺寸' : '画面', j.Source.Width + '×' + j.Source.Height, j.Result.Width + '×' + j.Result.Height]
  return j.Image ? [bytes, codec, dimensions] : [bytes,
    ['时长', duration(j.Source.Duration), duration(j.Result.Duration)],
    codec, dimensions,
    ['码率', j.Source.Bitrate + ' kbps', j.Result.Bitrate + ' kbps'],
    ['音轨 / 字幕', j.Source.Audio + ' / ' + j.Source.Subs, j.Result.Audio + ' / ' + j.Result.Subs],
  ]
})

function toggleSelected(id: string) {
  if (selected.value.has(id)) selected.value.delete(id)
  else selected.value.add(id)
}
function togglePage() {
  const deselect = pageSelected.value
  for (const job of visible.value) {
    if (deselect) selected.value.delete(job.ID)
    else selected.value.add(job.ID)
  }
}
async function submitBatch(_: ActionSheetAction, index: number) {
  const action = batchActions.value[index]
  const jobs = chosen.value
  if (!action || action.disabled || !jobs.length) return
  const larger = action.replacement ? jobs.filter((job) => job.Result.Size > job.Source.Size).length : 0
  if (larger && !(await ask('有文件变大了', larger + ' 个压缩结果比源文件大，仍要替换吗？', '仍然继续'))) return
  if (!(await ask('批量' + action.name + '？', '将对已选的 ' + jobs.length + ' 个文件执行操作。' +
    action.description, '确认' + action.name, action.color))) return
  await s.post<{ accepted: string[]; rejected: Record<string, string> }>(
    'jobs/review',
    { IDs: jobs.map((job) => job.ID), Action: action.code, Confirm: true, AllowLarger: larger > 0 },
    '',
    ({ accepted, rejected }) => {
      for (const id of accepted) selected.value.delete(id)
      batchErrors.value = jobs.flatMap((job) => rejected[job.ID]
        ? [{ id: job.ID, name: job.Source.Path, reason: rejected[job.ID] }]
        : [])
      showToast('已提交 ' + accepted.length + ' 个' + (batchErrors.value.length
        ? '，' + batchErrors.value.length + ' 个未提交。可在列表顶部查看原因。'
        : ''))
    },
  )
}
function open(j: Job) {
  listScrollTop = window.scrollY
  current.value = j.ID
  kind.value = 'result'
  time.value = 0
  unplayable.value = false
}
function toggle(k: string) {
  if (k !== kind.value) {
    time.value = player.value?.currentTime || 0
    kind.value = k
    unplayable.value = false
  }
}
function seek() {
  if (player.value) player.value.currentTime = Math.min(time.value, player.value.duration)
}
function restoreListScroll() {
  if (s.page === 2) window.scrollTo({ top: listScrollTop, behavior: 'instant' })
}
async function replace(j: Job, discardOriginal = false) {
  if (s.busy || s.state?.readonly) return
  const larger = j.Result.Size > j.Source.Size
  if (
    larger &&
    !(await ask(
      '文件变大了',
      change(j.Source.Size, j.Result.Size) + '，替换将占用更多存储空间。',
      '仍然继续',
    ))
  )
    return
  const original = j.Image ? '原图' : '原片'
  const resultExtension = j.Result.Name.slice(j.Result.Name.lastIndexOf('.'))
  const extensionNote = !j.Image || j.Source.Codec !== j.Result.Codec
    ? '，扩展名为 ' + resultExtension : ''
  const message = '将替换 ' + j.Source.Path + extensionNote + '。'
  const confirmed = discardOriginal
    ? await ask(
        '替换并删除源文件？',
        message + '替换成功后将永久删除' + original + '，无法通过 VAC 恢复。',
        '确认替换并删除',
        '#b42318',
      )
    : await ask(
        j.Image ? '确认已检查压缩图片？' : '确认已检查画面和声音？',
        message + original + '备份保存到 ' +
        s.state!.out +
        '/.vac-backup，保留 ' +
        s.state!.config.BackupDays +
        ' 天。',
        '确认替换',
      )
  if (!confirmed) return
  const action = discardOriginal ? 'replace-permanently' : 'replace'
  if (
    await s.post(
      'job/' + j.ID + '/' + action,
      { Confirm: true, AllowLarger: larger },
      '已提交替换',
    ) &&
    !s.review.some((task) => task.ID === j.ID)
  ) {
    current.value = ''
  }
}
async function dismiss(j: Job) {
  if (
    (await ask(
      '保留这份输出？',
      j.Image ? '原图会回到图片库，可以重新压缩。已保留的输出文件需要自行管理。' :
        '原片会回到视频库，可以重新压缩。已保留的输出文件需要自行管理。',
      '保留并返回',
    )) &&
    (await s.post('job/' + j.ID + '/dismiss', { Confirm: true }))
  ) {
    current.value = ''
    s.navigate(j.Image ? 4 : 0)
  }
}
async function remove(j: Job) {
  if (
    (await ask('删除压缩结果？', j.Image ? '仅删除输出图片，保留原图。可回图片库调整参数重新压缩。' :
      '仅删除输出文件，保留原片。可回视频库调整参数重新压缩。', '删除结果')) &&
    (await s.post('job/' + j.ID + '/delete', { Confirm: true }))
  ) {
    current.value = ''
    s.navigate(j.Image ? 4 : 0)
  }
}
</script>
<template>
  <div v-if="!s.review.length" class="card empty">
    <PlaySquare />
    <h3>暂无待验收文件</h3>
    <p>压缩并校验完成后，结果会显示在这里。</p>
    <button class="secondary" @click="s.navigate(1)">查看任务</button>
  </div>
  <div v-if="visible.length" class="flex justify-end">
    <button type="button" class="link" :disabled="s.busy" @click="togglePage">
      {{ pageSelected ? '取消本页全选' : '全选本页' }}
    </button>
  </div>
  <details v-if="batchErrors.length" class="card blockcard">
    <summary>{{ batchErrors.length }} 个文件未提交</summary>
    <p v-for="error in batchErrors" :key="error.id" class="path">{{ error.name }} · {{ error.reason }}</p>
  </details>
  <article v-for="j in visible" :key="j.ID" class="card mb-3 flex items-center">
    <label class="grid h-11 w-11 shrink-0 place-items-center">
      <input
        type="checkbox"
        class="size-5 accent-blue-600"
        :aria-label="'选择 ' + j.Source.Name"
        :checked="selected.has(j.ID)"
        :disabled="s.busy"
        @change="toggleSelected(j.ID)"
      />
    </label>
    <button type="button" class="flex min-w-0 grow items-center gap-3 py-4 pr-4 text-left" @click="open(j)">
      <component :is="j.Image ? ImageIcon : PlaySquare" class="blue" />
      <div class="min-w-0">
        <h3 class="truncate">{{ j.Source.Name }}</h3>
        <p>{{ size(j.Source.Size) }} → {{ size(j.Result.Size) }}</p>
        <strong :class="j.Result.Size > j.Source.Size ? 'error' : 'green'">{{
          change(j.Source.Size, j.Result.Size)
        }}</strong>
      </div>
      <ChevronRight class="ml-auto" />
    </button>
  </article>
  <ListPager :page="page" :pages="pages" @change="goTo" />
  <div v-if="chosen.length" class="bar library-actions">
    <strong>已选 {{ chosen.length }} 个</strong>
    <button type="button" class="link" :disabled="s.busy" @click="selected.clear()">清空</button>
    <button type="button" class="primary ml-auto" :disabled="s.busy" @click="batchOpen = true">批量操作</button>
  </div>
  <ActionSheet v-model:show="batchOpen" :actions="batchActions" close-on-click-action cancel-text="取消" @select="submitBatch" />
  <Popup :show="!!item" position="bottom" round closeable @close="current = ''" @closed="restoreListScroll">
    <div v-if="item" class="panel">
      <h2>{{ item.Image ? '验收图片' : '验收视频' }}</h2>
      <p class="path">{{ item.Result.Path }}</p>
      <div class="segment">
        <button :class="{ on: kind === 'source' }" @click="toggle('source')">{{ item.Image ? '原始图片' : '原始视频' }}</button>
        <button :class="{ on: kind === 'result' }" @click="toggle('result')">{{ item.Image ? '压缩图片' : '压缩视频' }}</button>
      </div>
      <img v-if="item.Image" :key="url" class="image-preview" :src="url"
        :alt="kind === 'source' ? '原始图片预览' : '压缩图片预览'" @error="unplayable = true" />
      <video
        v-else
        ref="player"
        class="w-full rounded-xl bg-black aspect-video"
        controls
        playsinline
        preload="metadata"
        :src="url"
        @loadedmetadata="seek"
        @error="unplayable = true"
      ></video>
      <p class="warn" v-if="unplayable">{{ item.Image ? '图片无法预览' : '浏览器无法播放' }}或文件已变动，请检查文件并下载验证。</p>
      <a class="link" :href="url + '?download=1'" download><Download />{{ item.Image ? '下载当前图片' : '下载当前视频' }}</a>
      <div class="compare">
        <b>参数</b><b>{{ item.Image ? '原图' : '原片' }}</b><b>{{ item.Image ? '压缩图' : '成片' }}</b>
        <template v-for="[name, a, b] in comparison" :key="name">
          <span>{{ name }}</span><span>{{ a }}</span
          ><span>{{ b }}</span></template
        >
      </div>
      <p :class="item.Result.Size > item.Source.Size ? 'warn' : 'green mt-3'">
        {{ change(item.Source.Size, item.Result.Size) }} ·
        {{ size(Math.abs(item.Source.Size - item.Result.Size)) }}
      </p>
      <p class="warn" v-if="item.Log">{{ item.Log }}</p>
      <div class="row">
        <button class="link" @click="dismiss(item)">保留结果并返回</button
        ><button class="link error" @click="remove(item)">删除压缩结果</button>
      </div>
      <button class="primary w-full" :disabled="s.busy || s.state!.readonly" @click="replace(item)">
        {{ s.state!.readonly ? '源目录只读' : '替换源文件' }}
      </button>
      <button
        type="button"
        class="link error w-full mt-2"
        :disabled="s.busy || s.state!.readonly"
        @click="replace(item, true)"
      >
        替换并删除源文件
      </button>
    </div></Popup
  >
</template>

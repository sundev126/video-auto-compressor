<script setup lang="ts">
import { computed, ref } from 'vue'
import { PlaySquare, ChevronRight, Download } from 'lucide-vue-next'
import { Popup } from 'vant'
import { ask, useStore, size, change, duration, type Job } from './store'
const s = useStore()
const current = ref(''),
  kind = ref('result'),
  player = ref<HTMLVideoElement>(),
  time = ref(0),
  unplayable = ref(false)
const item = computed(() => s.review.find((j) => j.ID === current.value))
const url = computed(() => '/api/media/' + current.value + '/' + kind.value)
let listScrollTop = 0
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
  const message = '将替换 ' + j.Source.Path + '，扩展名为 .' + j.Options.Format + '。'
  const confirmed = discardOriginal
    ? await ask(
        '替换并删除源文件？',
        message + '替换成功后将永久删除原片，无法通过 VAC 恢复。',
        '确认替换并删除',
        '#b42318',
      )
    : await ask(
        '确认已检查画面和声音？',
        message + '原片备份保存到 ' +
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
      '原片会回到视频库，可以重新压缩。已保留的输出文件需要自行管理。',
      '保留并返回',
    )) &&
    (await s.post('job/' + j.ID + '/dismiss', { Confirm: true }))
  ) {
    current.value = ''
    s.navigate(0)
  }
}
async function remove(j: Job) {
  if (
    (await ask('删除压缩结果？', '仅删除输出文件，保留原片。可回视频库调整参数重新压缩。', '删除结果')) &&
    (await s.post('job/' + j.ID + '/delete', { Confirm: true }))
  ) {
    current.value = ''
    s.navigate(0)
  }
}
</script>
<template>
  <div v-if="!s.review.length" class="card empty">
    <PlaySquare />
    <h3>暂无待验收视频</h3>
    <p>压缩并校验完成后，视频会显示在这里。</p>
    <button class="secondary" @click="s.navigate(1)">查看任务</button>
  </div>
  <button
    v-for="j in s.review"
    :key="j.ID"
    class="card flex w-full text-left items-center gap-3 mb-3 p-4"
    @click="open(j)"
  >
    <PlaySquare class="blue" />
    <div class="min-w-0">
      <h3 class="truncate">{{ j.Source.Name }}</h3>
      <p>{{ size(j.Source.Size) }} → {{ size(j.Result.Size) }}</p>
      <strong :class="j.Result.Size > j.Source.Size ? 'error' : 'green'">{{
        change(j.Source.Size, j.Result.Size)
      }}</strong>
    </div>
    <ChevronRight class="ml-auto" />
  </button>
  <Popup :show="!!item" position="bottom" round closeable @close="current = ''" @closed="restoreListScroll">
    <div v-if="item" class="panel">
      <h2>验收视频</h2>
      <p class="path">{{ item.Result.Path }}</p>
      <div class="segment">
        <button :class="{ on: kind === 'source' }" @click="toggle('source')">原始视频</button
        ><button :class="{ on: kind === 'result' }" @click="toggle('result')">压缩视频</button>
      </div>
      <video
        ref="player"
        class="w-full rounded-xl bg-black aspect-video"
        controls
        playsinline
        preload="metadata"
        :src="url"
        @loadedmetadata="seek"
        @error="unplayable = true"
      ></video>
      <p class="warn" v-if="unplayable">浏览器无法播放或文件已变动，请检查文件并下载验证。</p>
      <a class="link" :href="url + '?download=1'" download><Download />下载当前视频</a>
      <div class="compare">
        <b>参数</b><b>原片</b><b>成片</b>
        <template
          v-for="[name, a, b] in [
            ['大小', size(item.Source.Size), size(item.Result.Size)],
            ['时长', duration(item.Source.Duration), duration(item.Result.Duration)],
            ['编码', item.Source.Codec, item.Result.Codec],
            [
              '画面',
              item.Source.Width + '×' + item.Source.Height,
              item.Result.Width + '×' + item.Result.Height,
            ],
            ['码率', item.Source.Bitrate + ' kbps', item.Result.Bitrate + ' kbps'],
            [
              '音轨 / 字幕',
              item.Source.Audio + ' / ' + item.Source.Subs,
              item.Result.Audio + ' / ' + item.Result.Subs,
            ],
          ]"
        >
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

import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { showToast, showConfirmDialog } from 'vant'
export interface Video {
  ID: string
  Name: string
  Path: string
  Size: number
  Duration: number
  Width: number
  Height: number
  Bitrate: number
  Audio: number
  AudioRates: number[] | null
  Subs: number
  Codec: string
  HDR: string
  Modified: number
}
export interface Options {
  Codec: string
  Format: string
  Device: string
  Rate: number
  Height: number
  Mode: string
  Target: number
  FPS: number
  Speed: string
  Audio: number
  AllAudio: boolean
  CopyAudio: boolean
  Subtitles: boolean
}
export const defaults: Options = {
  Codec: 'h264',
  Format: 'mp4',
  Device: 'auto',
  Rate: 4000,
  Height: 1080,
  Mode: 'rate',
  Target: 500,
  FPS: 0,
  Speed: 'medium',
  Audio: 128,
  AllAudio: false,
  CopyAudio: false,
  Subtitles: false,
}
export interface Config {
  Sources: string[]
  Output: string
  Threshold: number
  Recursive: boolean
  Watch: boolean
  Interval: number
  Stable: number
  Parallel: number
  Threads: number
  BackupDays: number
  Preset: Options | null
}
export interface Job {
  ID: string
  Status: string
  Source: Video
  Result: Video
  Options: Options
  Log: string
  Encoder: string
  Percent: number
  Speed: number
  ETA: number
  Bytes: number
  Estimate: number
  Created: number
  FinalPath: string
  Backup: string
  Expires: number
  OutputRemoved: boolean
  SourceDeletion?: boolean
  Rate: number
  Order: number
}
export interface State {
  videos: Video[]
  ignored: Record<string, boolean>
  jobs: Job[]
  config: Config
  media: string
  out: string
  free: number
  scanning: boolean
  scanTime: number
  issue: string
  readonly: boolean
  hardware: {
    Device: string
    Reason: string
    Testing: boolean
    H264: string[] | null
    HEVC: string[] | null
  }
}
export function estimate(v: Video, o: Options) {
  let audio = o.Audio * (o.AllAudio ? v.Audio : Math.min(v.Audio, 1))
  if (o.CopyAudio)
    audio = (v.AudioRates || []).slice(0, o.AllAudio ? v.Audio : 1).reduce((n, k) => n + (k || o.Audio), 0)
  const rate = o.Mode === 'size' ? Math.floor((o.Target * 8000) / 1.01 / v.Duration) - audio : o.Rate
  return { rate, size: (rate + audio) * 125 * v.Duration * 1.01 }
}
export function size(n: number) {
  if (!Number.isFinite(n) || n < 0) return '—'
  const unit = n >= 1e12 ? 4 : n >= 1e9 ? 3 : n >= 1e6 ? 2 : n >= 1000 ? 1 : 0
  return Number((n / 1000 ** unit).toFixed(2)) + ' ' + ['B', 'KB', 'MB', 'GB', 'TB'][unit]
}
export function duration(sec: number) {
  return [Math.floor(sec / 3600), Math.floor(sec / 60) % 60, Math.floor(sec) % 60]
    .map((n) => String(n).padStart(2, '0'))
    .join(':')
}
export function change(a: number, b: number) {
  return (b > a ? '增加 ' : '节省 ') + Math.abs((1 - b / a) * 100).toFixed(1) + '%'
}
export const label: Record<string, string> = {
  queued: '等待中',
  running: '压缩中',
  checking: '校验中',
  failed: '失败',
  cancelled: '已取消',
  ready: '待验收',
  replacing: '正在替换',
  replaced: '已替换',
  'delete-queued': '等待删除',
  deleting: '正在备份并删除',
  'source-deleted': '原片已删除',
  'delete-failed': '删除失败',
  restoring: '正在恢复',
  restored: '已恢复',
  deleted: '结果已删除',
  archived: '已保留结果',
  interrupted: '请检查文件',
}
export const engine = (enc?: string) =>
  enc?.includes('qsv') ? 'Intel QSV' : enc?.includes('vaapi') ? 'Intel VAAPI' : 'CPU'
export const ask = (title: string, message: string, confirmButtonText = '确认') =>
  showConfirmDialog({
    title,
    message,
    confirmButtonText,
    cancelButtonText: '取消',
    confirmButtonColor: '#245ff5',
  }).then(
    () => true,
    () => false,
  )
async function request(path: string, body?: unknown) {
  const r = await fetch(
    '/api/' + path,
    body === undefined
      ? {}
      : {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-VAC': '1' },
          body: JSON.stringify(body),
        },
  )
  if (!r.ok) throw new Error((await r.json().catch(() => null))?.error || '请求失败，请检查服务')
  return r.status === 204 ? null : r.json()
}
export const useStore = defineStore('vac', () => {
  const state = ref<State>(),
    offline = ref(false),
    page = ref(0),
    busy = ref(false)
  const jobs = computed(() => state.value?.jobs ?? [])
  const active = computed(() =>
    jobs.value
      .filter((j) => ['queued', 'running', 'checking', 'replacing', 'restoring', 'delete-queued', 'deleting'].includes(j.Status))
      .sort((a, b) => Number(a.Status === 'queued') - Number(b.Status === 'queued') || a.Order - b.Order),
  )
  const review = computed(() => jobs.value.filter((j) => j.Status === 'ready'))
  const hw = computed(() => state.value?.hardware)
  const hwName = computed(() =>
    hw.value?.Testing ? '检测中' : engine(hw.value?.H264?.[0] || hw.value?.HEVC?.[0]),
  )
  let revision = 0
  async function refresh() {
    const id = ++revision
    try {
      const next = await request('state')
      if (id === revision) {
        state.value = next
        offline.value = false
      }
    } catch {
      offline.value = true
    }
  }
  function connect() {
    refresh()
    const feed = new EventSource('/api/events')
    feed.onmessage = refresh
    feed.onerror = () => {
      offline.value = true
      refresh()
    }
  }
  async function post(url: string, body: unknown = {}, feedback = '') {
    if (busy.value) return false
    busy.value = true
    try {
      await request(url, body)
      await refresh()
      if (feedback) showToast(feedback)
      return true
    } catch (e) {
      showToast({ message: (e as Error).message, duration: 3500 })
      return false
    } finally {
      busy.value = false
    }
  }
  function navigate(to: number) {
    page.value = to
    window.scrollTo(0, 0)
  }
  return { state, offline, page, busy, jobs, active, review, hw, hwName, connect, refresh, post, navigate }
})

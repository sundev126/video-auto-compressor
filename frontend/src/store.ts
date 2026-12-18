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
  Mode: 'rate' | 'size' | 'auto'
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
  ImageThreshold: number
  Recursive: boolean
  Watch: boolean
  Interval: number
  Stable: number
  Parallel: number
  Threads: number
  BackupDays: number
  Preset: Options | null
}
export interface ImageOptions {
  Format?: 'jpeg' | 'png'
  Quality: number
  MaxEdge: number
}
export interface Job {
  ID: string
  Status: string
  Source: Video
  Result: Video
  Options: Options
  Image?: ImageOptions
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
  PermanentDeletion?: boolean
  DiscardOriginal?: boolean
  Rate: number
  Order: number
}
export interface State {
  videos: Video[]
  images: Video[]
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
  compressionPaused: boolean
  hardware: {
    Device: string
    Reason: string
    Testing: boolean
    H264: string[] | null
    HEVC: string[] | null
  }
}
export function estimate(v: Video, o: Options) {
  const trackCount = o.AllAudio ? v.Audio : Math.min(v.Audio, 1)
  let audio = o.Audio * trackCount
  if (o.CopyAudio) {
    for (const rate of (v.AudioRates || []).slice(0, trackCount)) {
      if (rate > 0) audio += rate - o.Audio
    }
  }
  let rate = Number(o.Rate)
  if (o.Mode === 'size') {
    rate = Math.floor((o.Target * 8000) / 1.01 / v.Duration) - audio
  } else if (o.Mode === 'auto') {
    if (v.Width <= 0 || v.Height <= 0) return { rate: NaN, size: NaN }
    const scale = o.Height > 0 ? Math.min(1, o.Height / v.Height) : 1
    const pixels = v.Width * v.Height * scale * scale
    const budget = 4000 * (pixels / (1920 * 1080)) * (o.Codec === 'hevc' ? 0.75 : 1)
    rate = Math.min(200000, Math.max(100, Math.round(budget)))
  }
  return { rate, size: Math.floor((rate + audio) * 125 * v.Duration * 1.01) }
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
  purging: '正在直接删除',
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
export const ask = (title: string, message: string, confirmButtonText = '确认', confirmButtonColor = '#245ff5') =>
  showConfirmDialog({
    title,
    message,
    confirmButtonText,
    cancelButtonText: '取消',
    confirmButtonColor,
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
type TaskTab = 'current' | 'failed' | 'completed'

export const useStore = defineStore('vac', () => {
  const state = ref<State>(),
    offline = ref(false),
    page = ref(0),
    taskTab = ref<TaskTab>('current'),
    busy = ref(false)
  const jobs = computed(() => state.value?.jobs ?? [])
  const active = computed(() =>
    jobs.value
      .filter((j) => ['queued', 'running', 'checking', 'replacing', 'restoring', 'delete-queued', 'deleting', 'purging'].includes(j.Status))
      .sort((a, b) => Number(a.Status === 'queued') - Number(b.Status === 'queued') || a.Order - b.Order),
  )
  const failed = computed(() =>
    jobs.value.filter((j) => ['failed', 'delete-failed', 'cancelled', 'interrupted'].includes(j.Status)),
  )
  const completed = computed(() =>
    jobs.value.filter((j) => ['replaced', 'restored', 'source-deleted', 'deleted', 'archived'].includes(j.Status)),
  )
  const review = computed(() => jobs.value.filter((j) => j.Status === 'ready'))
  const hw = computed(() => state.value?.hardware)
  const hwName = computed(() =>
    hw.value?.Testing ? '检测中' : engine(hw.value?.H264?.[0] || hw.value?.HEVC?.[0]),
  )
  async function readState() {
    try {
      state.value = await request('state')
      offline.value = false
    } catch {
      offline.value = true
    }
  }
  let reading: Promise<void> | undefined
  let nextRead: Promise<void> | undefined
  function refresh(): Promise<void> {
    if (reading) {
      // A refresh requested during a read needs a snapshot taken after that read.
      nextRead ??= reading.then(() => {
        nextRead = undefined
        return refresh()
      })
      return nextRead
    }
    reading = readState().finally(() => {
      reading = undefined
    })
    return reading
  }
  function connect() {
    refresh()
    const feed = new EventSource('/api/events')
    let scheduled = false
    feed.onmessage = () => {
      if (scheduled) return
      scheduled = true
      window.setTimeout(() => {
        scheduled = false
        refresh()
      }, 1000)
    }
    window.setInterval(() => {
      if (feed.readyState !== EventSource.OPEN || offline.value) refresh()
    }, 15_000)
  }
  async function post<T>(url: string, body: unknown = {}, feedback = '', onSuccess?: (response: T) => void) {
    if (busy.value) return false
    busy.value = true
    try {
      const response = await request(url, body)
      await refresh()
      onSuccess?.(response)
      if (feedback) showToast(feedback)
      return true
    } catch (e) {
      showToast({ message: (e as Error).message, duration: 3500 })
      return false
    } finally {
      busy.value = false
    }
  }
  function navigate(to: number, tab: TaskTab = 'current') {
    page.value = to
    if (to === 1) taskTab.value = tab
    window.scrollTo(0, 0)
  }
  function showSubmittedTasks(matches: (job: Job) => boolean) {
    if (active.value.some(matches)) navigate(1)
    else if (failed.value.some(matches)) navigate(1, 'failed')
    else if (completed.value.some(matches)) navigate(1, 'completed')
    else if (review.value.some(matches)) navigate(2)
    else navigate(1)
  }
  return {
    state, offline, page, taskTab, busy, jobs, active, failed, completed, review, hw, hwName,
    connect, refresh, post, navigate, showSubmittedTasks,
  }
})

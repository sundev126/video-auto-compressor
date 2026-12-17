<script setup lang="ts">
import { computed, ref } from 'vue'
import { Popup, Slider, Switch, showToast } from 'vant'
import { useStore, estimate, size, change, defaults, engine, ask, type Video, type Options } from './store'
const props = defineProps<{ videos: Video[]; initial?: Options }>()
const emit = defineEmits(['close'])
const s = useStore()
const o = ref({ ...(props.initial || s.state!.config.Preset || defaults) })
const presets: Record<string, Partial<Options>> = {
  高画质: { Height: 0, Rate: 8000, Audio: 192 },
  均衡: {},
  省空间: { Rate: 2500 },
  小体积: { Height: 720, Rate: 1500, Audio: 96 },
  高效: { Codec: 'hevc', Rate: 2500 },
}
const name = ref(s.state!.config.Preset || props.initial ? '自定义' : '均衡')
function choose(k: string) {
  name.value = k
  o.value = { ...defaults, ...presets[k] }
}
const src = computed(() => props.videos.reduce((n, v) => n + v.Size, 0))
const results = computed(() => props.videos.map((v) => estimate(v, o.value)))
const total = computed(() => results.value.reduce((n, v) => n + v.size, 0))
const larger = computed(() => results.value.filter((r, i) => r.size > props.videos[i].Size).length)
const invalid = computed(() =>
  results.value.some((r) => !Number.isFinite(r.rate) || r.rate < 100 || r.rate > 200000),
)
const autoEncoder = computed(() =>
  engine((o.value.Codec === 'hevc' ? s.hw?.HEVC : s.hw?.H264)?.[0]),
)
const encoder = computed(() => o.value.Device === 'cpu' ? 'CPU' : autoEncoder.value)
const outputSettings = computed(() => [
  o.value.Codec === 'hevc' ? 'H.265' : 'H.264',
  o.value.Format.toUpperCase(),
  o.value.Height > 0 ? '最高 ' + o.value.Height + 'p' : '原始分辨率',
])
const bitrateLabel = computed(() => {
  if (invalid.value || !results.value.length) return ''
  let lowest = Infinity
  let highest = 0
  for (const { rate } of results.value) {
    lowest = Math.min(lowest, rate)
    highest = Math.max(highest, rate)
  }
  return (lowest === highest ? String(lowest) : lowest + '–' + highest) + ' kbps'
})
const estimateHint = computed(() => {
  if (o.value.Mode === 'auto')
    return '按输出尺寸和视频编码调整码率。切换封装或设备不会调整码率。'
  if (o.value.Mode === 'size')
    return '预计体积由目标大小决定，音轨设置会改变分配给画面的码率。'
  return '预计体积随音视频码率变化。想随分辨率或编码缩减体积，可切换「自动码率」。'
})
function setMode(mode: Options['Mode']) {
  o.value.Mode = mode
  name.value = '自定义'
}
async function start() {
  if (invalid.value) return
  if (
    larger.value &&
    !(await ask('预计体积增大', larger.value + ' 个视频可能变大，建议降低码率。', '继续压缩'))
  )
    return
  if (await s.post('jobs', { IDs: props.videos.map((v) => v.ID), Options: o.value })) {
    emit('close')
    s.navigate(1)
  }
}
async function save() {
  if (invalid.value) {
    showToast('请调整参数')
    return
  }
  await s.post('config', { ...s.state!.config, Preset: o.value }, '已设为默认参数')
}
function setRate(rate: number | number[]) {
  if (typeof rate === 'number') o.value.Rate = rate
  name.value = '自定义'
}
</script>
<template>
  <Popup :show="true" @close="emit('close')" round closeable position="bottom">
    <form class="panel form" @submit.prevent="start" @input="name = '自定义'">
      <h2>
        压缩设置 <small>已选 {{ videos.length }} 个</small>
      </h2>
      <div class="estimate" aria-live="polite">
        <p>原始 {{ size(src) }} → 预计 {{ invalid ? '—' : size(total) }}</p>
        <h2 :class="{ error: larger > 0 }">
          {{ invalid ? '请调整目标' : change(src, total) }} <small>{{ encoder }}</small>
        </h2>
        <div v-if="!invalid && src > 0" class="track">
          <div :style="{ width: Math.min(100, (total / src) * 100) + '%' }"></div>
        </div>
        <p class="estimate-output">
          {{ outputSettings.join(' · ') }}<template v-if="bitrateLabel"> · {{ bitrateLabel }}</template>
        </p>
      </div>
      <div class="segment">
        <button v-for="(_, k) in presets" type="button" :class="{ on: name === k }" @click="choose(k)">
          {{ k }}
        </button>
      </div>
      <div class="segment">
        <button type="button" :class="{ on: o.Mode === 'rate' }" :aria-pressed="o.Mode === 'rate'" @click="setMode('rate')">视频码率</button>
        <button type="button" :class="{ on: o.Mode === 'auto' }" :aria-pressed="o.Mode === 'auto'" @click="setMode('auto')">自动码率</button>
        <button type="button" :class="{ on: o.Mode === 'size' }" :aria-pressed="o.Mode === 'size'" @click="setMode('size')">目标大小</button>
      </div>
      <template v-if="o.Mode === 'rate'">
        <label class="row"
          >码率 (kbps)<input type="number" required min="100" max="200000" v-model.number="o.Rate"
        /></label>
        <div class="py-4 px-3">
          <Slider
            aria-label="视频码率"
            :model-value="Math.min(16000, o.Rate)"
            @update:model-value="setRate"
            :min="100"
            :max="16000"
            :step="100"
            bar-height="5px"
            button-size="22px"
            active-color="#2563f5"
          />
        </div>
      </template>
      <label v-if="o.Mode === 'size'" class="row"
        >每个视频 (MB)<input required type="number" min="0.01" step="any" v-model.number="o.Target"
      /></label>
      <p v-if="invalid" class="warn">
        {{ o.Mode === 'auto' ? '无法读取视频尺寸，请切换视频码率或目标大小。' : '视频码率需在 100 至 200000 kbps，请调整参数。' }}
      </p>
      <p v-else-if="larger" class="warn">{{ larger }} 个视频预计比原片更大</p>
      <p class="hint">{{ estimateHint }}成片大小可能有偏差。</p>
      <label class="row"
        >视频编码<select v-model="o.Codec">
          <option value="h264">H.264</option>
          <option value="hevc">H.265</option>
        </select></label
      >
      <label class="row"
        >输出格式<select v-model="o.Format">
          <option value="mp4">MP4</option>
          <option value="mkv">MKV</option>
        </select></label
      >
      <label class="row"
        >最高分辨率<select v-model="o.Height">
          <option :value="0">原始</option>
          <option v-for="h in [2160, 1440, 1080, 720, 480]" :value="h">{{ h }}p</option>
        </select></label
      >
      <label class="row"
        >编码设备<select v-model="o.Device">
          <option value="auto">自动 · {{ autoEncoder }}</option>
          <option value="cpu">仅 CPU</option>
        </select></label
      >
      <details>
        <summary>高级设置</summary>
        <label class="row"
          >帧率<select v-model="o.FPS">
            <option :value="0">原始</option>
            <option v-for="f in [60, 30, 25, 24]" :value="f">{{ f }} fps</option>
          </select></label
        >
        <label class="row"
          >CPU / QSV 速度<select v-model="o.Speed">
            <option value="fast">快速</option>
            <option value="medium">均衡</option>
            <option value="slow">慢速</option>
          </select></label
        >
        <div class="row">保留原音频<Switch v-model="o.CopyAudio" size="22px" /></div>
        <p v-if="o.CopyAudio">封装需兼容原音频，未知码率按所选 AAC 码率估算。</p>
        <label v-else class="row"
          >AAC 音频<select v-model="o.Audio">
            <option v-for="b in [64, 96, 128, 192, 256, 320]" :value="b">{{ b }} kbps</option>
          </select></label
        >
        <div class="row">保留全部音轨<Switch v-model="o.AllAudio" size="22px" /></div>
        <div class="row">保留字幕（需格式兼容）<Switch v-model="o.Subtitles" size="22px" /></div>
        <button class="link" type="button" @click="save">保存为默认参数</button>
      </details>
      <p class="warn" v-if="videos.some((v) => v.HDR || v.Audio > 1 || v.Subs)">
        含 HDR、多音轨或字幕。输出为 8 位，默认仅保留首条音轨，不保留字幕，请核对高级设置及成片。
      </p>
      <p class="warn" v-if="o.Codec === 'hevc' || o.Format === 'mkv'">部分浏览器可能无法播放此格式。</p>
      <div class="sticky-action">
        <button class="primary w-full" :disabled="invalid || s.busy">
          开始压缩<template v-if="!invalid"> · {{ size(total) }}</template>
        </button>
      </div>
    </form>
  </Popup>
</template>

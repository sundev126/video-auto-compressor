<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Download, X } from 'lucide-vue-next'
import type { Video } from './store'

const props = defineProps<{ video: Video }>()
defineEmits<{ close: [] }>()

const dialog = ref<HTMLDialogElement>()
const player = ref<HTMLVideoElement>()
const compatible = ref(false)
const failed = ref(false)
const loading = ref(true)
const aspectRatio = ref(
  props.video.Width > 0 && props.video.Height > 0 ? props.video.Width / props.video.Height : 16 / 9,
)
const sourceUrl = computed(() => '/api/media/' + props.video.ID + '/source')
const playbackUrl = computed(() =>
  compatible.value ? '/api/media/' + props.video.ID + '/preview' : sourceUrl.value,
)

function playbackError() {
  if (compatible.value) {
    loading.value = false
    failed.value = true
  } else {
    compatible.value = true
    loading.value = true
  }
}

function playbackReady(event: Event) {
  const video = event.currentTarget as HTMLVideoElement
  // Some browsers decode only the audio track of a HEVC file without a media error.
  if (video.videoWidth === 0) {
    playbackError()
  } else {
    aspectRatio.value = video.videoWidth / video.videoHeight
    loading.value = false
  }
}

onMounted(() => dialog.value?.showModal())
onBeforeUnmount(() => {
  if (player.value) {
    player.value.pause()
    player.value.removeAttribute('src')
    player.value.load()
  }
})
</script>

<template>
  <dialog
    ref="dialog"
    class="card library-preview"
    aria-labelledby="library-preview-title"
    @click.self="dialog?.close()"
    @close="$emit('close')"
  >
    <div class="library-preview-content">
      <div class="library-preview-header">
        <h2 id="library-preview-title" class="truncate" :title="video.Name">{{ video.Name }}</h2>
        <button type="button" class="icon" aria-label="关闭预览" autofocus @click="dialog?.close()"><X /></button>
      </div>
      <video
        :key="playbackUrl"
        ref="player"
        class="library-preview-video"
        :style="{ aspectRatio }"
        :src="playbackUrl"
        controls
        playsinline
        autoplay
        preload="metadata"
        @loadeddata="playbackReady"
        @error="playbackError"
      ></video>
      <p v-if="failed" class="warn" role="status">暂时无法播放，请稍后重试或下载原片。</p>
      <p v-else-if="compatible" class="mt-2" role="status">
        {{ loading ? '正在准备兼容播放…' : '兼容播放中，进度条可能无法拖动。' }}
      </p>
      <a class="link mt-2" :href="sourceUrl + '?download=1'" download><Download />下载原片</a>
    </div>
  </dialog>
</template>

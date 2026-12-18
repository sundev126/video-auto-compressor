<script setup lang="ts">
import { computed, onMounted } from 'vue'
import {
  Clapperboard,
  Layers,
  PlaySquare,
  Settings2,
  Cpu,
  RefreshCw,
  HardDrive,
  Activity,
  Image as ImageIcon,
} from 'lucide-vue-next'
import { size, useStore } from './store'
import Library from './Library.vue'
import Tasks from './Tasks.vue'
import Review from './Review.vue'
import Settings from './Settings.vue'
import Images from './Images.vue'
const s = useStore()
const tabs = [
  { page: 0, name: '视频', title: '视频库', icon: Clapperboard },
  { page: 4, name: '图片', title: '图片库', icon: ImageIcon },
  { page: 1, name: '任务', title: '压缩任务', icon: Layers },
  { page: 2, name: '验收', title: '待验收', icon: PlaySquare },
  { page: 3, name: '设置', title: '系统设置', icon: Settings2 },
]
const counts = computed(() => [0, s.active.length, s.review.length, 0])
const title = computed(() => tabs.find((tab) => tab.page === s.page)?.title)
onMounted(s.connect)
</script>
<template>
  <div v-if="!s.state" class="connecting" role="status">{{ s.offline ? '无法连接服务，正在重试…' : '正在连接…' }}</div>
  <div v-else class="shell">
    <nav>
      <div class="brand"><img src="/mark.svg" alt="" />VAC</div>
      <button
        v-for="tab in tabs"
        :key="tab.page"
        :class="{ on: s.page === tab.page }"
        :aria-current="s.page === tab.page ? 'page' : undefined"
        @click="s.navigate(tab.page)"
      >
        <component :is="tab.icon" />{{ tab.name }}<b v-if="counts[tab.page]">{{ counts[tab.page] }}</b>
      </button>
      <div class="storage">
        <HardDrive />输出目录可用空间<strong>{{ size(s.state.free) }}</strong>
      </div>
    </nav>
    <main>
      <header>
        <img class="smallmark" src="/mark.svg" alt="VAC" />
        <h1>{{ title }}</h1>
        <button class="chip ml-auto" @click="s.navigate(3)"><Cpu :size="16" />{{ s.hwName }}</button>
        <button v-if="s.page === 0 || s.page === 4" class="icon" @click="s.post('scan', {}, '已请求扫描')" aria-label="扫描目录">
          <RefreshCw :class="{ spin: s.state.scanning }" />
        </button>
      </header>
      <p v-if="s.offline" class="warn">连接中断，正在重新连接…</p>
      <p v-if="s.state.issue" class="warn">{{ s.state.issue }}</p>
      <Library v-if="s.page === 0" />
      <Tasks v-else-if="s.page === 1" />
      <Review v-else-if="s.page === 2" />
      <Images v-else-if="s.page === 4" />
      <Settings v-else />
      <footer>
        <Activity :size="14" />
        {{ s.state.scanning ? '扫描中' : s.state.config.Watch ? '监控中' : '定时扫描' }} ·
        {{
          s.state.scanTime ? new Date(s.state.scanTime * 1000).toLocaleTimeString('zh-CN') : '等待扫描'
        }}
        · 可用 {{ size(s.state.free) }}
      </footer>
    </main>
  </div>
</template>

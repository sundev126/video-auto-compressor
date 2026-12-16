<script setup lang="ts">
import { computed, onMounted } from 'vue'
import {
  Clapperboard,
  Layers,
  PlaySquare,
  Settings2,
  Cpu,
  RefreshCw,
  ChevronLeft,
  HardDrive,
  Activity,
} from 'lucide-vue-next'
import { size, useStore } from './store'
import Library from './Library.vue'
import Tasks from './Tasks.vue'
import Review from './Review.vue'
import Settings from './Settings.vue'
const s = useStore()
const tabs = ['视频', '任务', '验收', '设置']
const titles = ['视频库', '压缩任务', '待验收', '系统设置', '历史记录']
const icons = [Clapperboard, Layers, PlaySquare, Settings2]
const counts = computed(() => [0, s.active.length, s.review.length, 0])
onMounted(s.connect)
</script>
<template>
  <div v-if="!s.state" class="connecting" role="status">{{ s.offline ? '无法连接服务，正在重试…' : '正在连接…' }}</div>
  <div v-else class="shell">
    <nav>
      <div class="brand"><img src="/mark.svg" alt="" />VAC</div>
      <button
        v-for="(tab, i) in tabs"
        :key="tab"
        :class="{ on: Math.min(s.page, 3) === i }"
        @click="s.navigate(i)"
      >
        <component :is="icons[i]" />{{ tab }}<b v-if="counts[i]">{{ counts[i] }}</b>
      </button>
      <div class="storage">
        <HardDrive />输出目录可用空间<strong>{{ size(s.state.free) }}</strong>
      </div>
    </nav>
    <main>
      <header>
        <button v-if="s.page === 4" class="icon" aria-label="返回" @click="s.navigate(3)">
          <ChevronLeft />
        </button>
        <img v-else class="smallmark" src="/mark.svg" alt="VAC" />
        <h1>{{ titles[s.page] }}</h1>
        <button class="chip ml-auto" @click="s.navigate(3)"><Cpu :size="16" />{{ s.hwName }}</button>
        <button v-if="!s.page" class="icon" @click="s.post('scan', {}, '已请求扫描')" aria-label="扫描目录">
          <RefreshCw :class="{ spin: s.state.scanning }" />
        </button>
      </header>
      <p v-if="s.offline" class="warn">连接中断，正在重新连接…</p>
      <p v-if="s.state.issue" class="warn">{{ s.state.issue }}</p>
      <Library v-if="s.page === 0" />
      <Tasks v-else-if="s.page === 1 || s.page === 4" :key="s.page" :history="s.page === 4" />
      <Review v-else-if="s.page === 2" />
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

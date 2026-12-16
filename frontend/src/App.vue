<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  Clapperboard,
  Layers,
  PlaySquare,
  Settings2,
  Cpu,
  RefreshCw,
  ChevronLeft,
  HardDrive,
  Eye,
  EyeOff,
  LockKeyhole,
  ArrowRight,
  ShieldCheck,
  Activity,
} from 'lucide-vue-next'
import { request, size, useStore } from './store'
import Library from './Library.vue'
import Tasks from './Tasks.vue'
import Review from './Review.vue'
import Settings from './Settings.vue'
const s = useStore()
const tabs = ['视频', '任务', '验收', '设置']
const titles = ['视频库', '压缩任务', '待验收', '系统设置', '历史记录']
const icons = [Clapperboard, Layers, PlaySquare, Settings2]
const setup = ref(false),
  auth = ref(false),
  loading = ref(true),
  err = ref(''),
  pwd = ref(''),
  repeat = ref(''),
  visible = ref(false)
const counts = computed(() => [0, s.active.length, s.review.length, 0])
async function check() {
  try {
    const result = await request('auth')
    setup.value = result.setup
    auth.value = result.ok
    if (result.ok) s.connect()
  } catch {
    err.value = '无法连接服务，请刷新重试'
  } finally {
    loading.value = false
  }
}
async function login() {
  err.value = ''
  if (setup.value && pwd.value !== repeat.value) {
    err.value = '两次密码输入不一致'
    return
  }
  loading.value = true
  try {
    await request('auth', { Password: pwd.value, Setup: setup.value })
    pwd.value = repeat.value = ''
    auth.value = true
    s.connect()
  } catch (e) {
    err.value = (e as Error).message
  } finally {
    loading.value = false
  }
}
onMounted(check)
</script>
<template>
  <div v-if="!auth && !loading" class="gate">
    <div class="entry">
      <div class="intro">
        <div class="brand"><img src="/mark.svg" alt="" />VAC <span>视频压缩管理</span></div>
        <img src="/film.svg" class="hero" alt="" />
        <div class="pitch">
          <h2>给视频腾出更多空间</h2>
          <p>自动发现大文件，在本地完成压缩与验收</p>
        </div>
      </div>
      <form class="credentials" @submit.prevent="login">
        <div class="badge"><ShieldCheck :size="16" /> {{ setup ? '首次使用' : '管理员访问' }}</div>
        <h1>{{ setup ? '设置管理员密码' : '欢迎回来' }}</h1>
        <p>{{ setup ? '创建密码，用于保护你的媒体库和文件操作。' : '输入管理员密码，继续管理视频。' }}</p>
        <label for="pwd">管理员密码</label>
        <div class="field">
          <LockKeyhole /><input
            id="pwd"
            v-model="pwd"
            required
            minlength="8"
            :type="visible ? 'text' : 'password'"
            :autocomplete="setup ? 'new-password' : 'current-password'"
            placeholder="至少 8 个字符"
          /><button
            type="button"
            @click="visible = !visible"
            :aria-label="visible ? '隐藏密码' : '显示密码'"
          >
            <EyeOff v-if="visible" /><Eye v-else />
          </button>
        </div>
        <template v-if="setup"
          ><label for="repeat">确认密码</label>
          <div class="field">
            <LockKeyhole /><input
              id="repeat"
              v-model="repeat"
              required
              :type="visible ? 'text' : 'password'"
              autocomplete="new-password"
              placeholder="再次输入密码"
            />
          </div>
        </template>
        <p v-if="err" class="error" role="alert">{{ err }}</p>
        <button class="primary w-full mt-7">{{ setup ? '创建并进入' : '登录' }}<ArrowRight /></button>
      </form>
    </div>
  </div>
  <div v-else-if="!s.state" class="gate">{{ s.offline ? '无法连接服务，正在重试…' : '正在连接…' }}</div>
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

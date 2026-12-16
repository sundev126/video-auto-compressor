<script setup lang="ts">
import { ref } from 'vue'
import { Switch } from 'vant'
import { ChevronRight, LogOut, X } from 'lucide-vue-next'
import { useStore, engine, type Config } from './store'
const s = useStore()
const c = ref<Config>(JSON.parse(JSON.stringify(s.state!.config)))
async function logout() {
  if (await s.post('logout')) location.reload()
}
</script>
<template>
  <form @submit.prevent="s.post('config', c, '设置已保存')">
    <section class="card blockcard">
      <div class="row">
        <h3>硬件加速</h3>
        <button type="button" class="link" :disabled="s.hw?.Testing" @click="s.post('detect')">
          {{ s.hw?.Testing ? '检测中' : '重新检测' }}
        </button>
      </div>
      <div class="row">
        H.264 <b>{{ engine(s.hw?.H264?.[0]) }}</b>
      </div>
      <div class="row">
        H.265 <b>{{ engine(s.hw?.HEVC?.[0]) }}</b>
      </div>
      <p>{{ s.hw?.Reason || s.hw?.Device }}</p>
    </section>
    <section class="card blockcard">
      <h3>目录监控</h3>
      <p class="path">监控范围 {{ s.state!.media }} 及其子目录</p>
      <div class="flex items-center gap-2 mt-2" v-for="(_, i) in c.Sources">
        <input class="textinput" v-model.trim="c.Sources[i]" required aria-label="监控目录" /><button
          class="icon"
          type="button"
          v-if="c.Sources.length > 1"
          @click="c.Sources.splice(i, 1)"
          aria-label="移除目录"
        >
          <X />
        </button>
      </div>
      <button class="link" type="button" @click="c.Sources.push('')">＋ 添加目录</button>
      <p class="path">输出范围 {{ s.state!.out }} 及其子目录</p>
      <input aria-label="输出目录" class="textinput mt-2" required v-model.trim="c.Output" />
      <label class="row"
        >大于 (MB)<input type="number" v-model.number="c.Threshold" min="0.001" step="any" required
      /></label>
      <div class="row">包含子目录<Switch v-model="c.Recursive" size="22px" /></div>
      <div class="row">实时监听<Switch v-model="c.Watch" size="22px" /></div>
      <label class="row"
        >定时扫描 (分钟)<input required type="number" min="1" max="1440" v-model.number="c.Interval"
      /></label>
      <label class="row"
        >文件稳定等待 (秒)<input required type="number" min="0" max="3600" v-model.number="c.Stable"
      /></label>
    </section>
    <section class="card blockcard">
      <h3>任务与备份</h3>
      <label class="row"
        >最大并发数<input required type="number" min="1" max="4" v-model.number="c.Parallel"
      /></label>
      <label class="row"
        >CPU 编码线程<input required type="number" min="1" max="64" v-model.number="c.Threads"
      /></label>
      <label class="row"
        >备份保留 (天)<input required type="number" min="1" max="365" v-model.number="c.BackupDays"
      /></label>
      <p>在视频库的压缩设置中可保存默认参数。</p>
      <button type="button" v-if="c.Preset" class="link" @click="c.Preset = null">重置为均衡预设</button>
    </section>
    <button class="primary w-full" :disabled="s.busy">保存设置</button>
    <button type="button" class="row w-full mt-4" @click="s.navigate(4)">
      历史与备份恢复<ChevronRight />
    </button>
    <button class="link error" type="button" @click="logout"><LogOut />退出登录</button>
  </form>
</template>

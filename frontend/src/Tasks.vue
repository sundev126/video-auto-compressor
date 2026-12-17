<script setup lang="ts">
import { computed, ref } from 'vue'
import { Layers } from 'lucide-vue-next'
import { useStore, ask, label, size, duration, engine, type Job } from './store'
const props = defineProps<{ history: boolean }>()
const s = useStore()
const all = ref(false)
const list = computed(() =>
  props.history
    ? s.jobs
    : all.value
      ? s.jobs.filter((j) => ['failed', 'delete-failed', 'cancelled', 'interrupted'].includes(j.Status))
      : s.active,
)
function statusLabel(job: Job) {
  if (job.PermanentDeletion) {
    if (job.Status === 'source-deleted') return '已永久删除'
    if (job.Status === 'deleting' || job.Status === 'purging') return '正在直接删除'
  }
  return label[job.Status]
}
async function act(j: Job, action: string) {
  if (action === 'cancel' && !(await ask('取消任务？', j.Source.Name, '取消任务'))) return
  if (
    action === 'clean' &&
    !(await ask(
      '清理输出副本？',
      '仅删除输出目录中的 ' + j.Result.Path + '。源目录的成片和备份不受影响。',
      '删除副本',
    ))
  )
    return
  if (action === 'restore' && !(await ask('恢复原片？', '将用备份恢复 ' + j.Source.Path, '恢复'))) return
  await s.post('job/' + j.ID + '/' + action, { Confirm: true })
}
</script>
<template>
  <div v-if="!history" class="segment">
    <button :class="{ on: !all }" @click="all = false">当前任务 ({{ s.active.length }})</button
    ><button :class="{ on: all }" @click="all = true">失败与取消</button>
  </div>
  <div v-if="!list.length" class="card empty">
    <Layers />
    <h3>暂无{{ history ? '历史记录' : '任务' }}</h3>
    <button class="secondary" @click="s.navigate(0)">前往视频库</button>
  </div>
  <article v-for="j in list" :key="j.ID" class="card blockcard">
    <div class="flex justify-between gap-2 items-start">
      <h3 class="path">{{ j.Source.Name }}</h3>
      <span class="badge" :class="{ error: ['failed', 'delete-failed', 'interrupted'].includes(j.Status) }">{{
        statusLabel(j)
      }}</span>
    </div>
    <p>{{ new Date(j.Created).toLocaleString('zh-CN') }} · {{ size(j.Source.Size) }}</p>
    <p v-if="!j.SourceDeletion">
      {{ j.Encoder ? engine(j.Encoder) + ' · ' + j.Encoder : j.Options.Codec.toUpperCase() }} ·
      {{ j.Rate }} kbps
    </p>
    <template v-if="j.Status === 'running'">
      <div class="track"><div :style="{ width: j.Percent + '%' }"></div></div>
      <p>
        {{ j.Percent.toFixed(1) }}% · {{ j.Speed.toFixed(1) }}× · {{ size(j.Bytes) }} / 预计
        {{ size(j.Estimate) }}
      </p>
      <p>预计剩余 {{ duration(j.ETA) }}</p>
    </template>
    <p v-if="j.Status === 'replaced' || j.Status === 'source-deleted'" class="path">
      <template v-if="j.SourceDeletion">{{ j.Source.Path }}</template>
      <template v-else>{{ j.FinalPath }} · {{ size(j.Result.Size) }}</template><br />{{
        j.PermanentDeletion ? '无备份，无法恢复' :
          j.Backup ? '备份保留至 ' + new Date(j.Expires * 1000).toLocaleDateString() : '备份已清理'
      }}
      <template v-if="j.Backup"><br />原片备份 {{ j.Backup }}</template>
    </p>
    <p class="path" v-if="j.Status === 'archived'">{{ j.Result.Path }}</p>
    <details v-if="j.Log">
      <summary>任务日志</summary>
      <pre>{{ j.Log }}</pre>
    </details>
    <div class="flex flex-wrap justify-end gap-3">
      <button v-if="j.Status === 'queued'" class="link" @click="act(j, 'first')">优先处理</button>
      <button v-if="['queued', 'running'].includes(j.Status)" class="link error" @click="act(j, 'cancel')">
        取消任务
      </button>
      <button v-if="['failed', 'cancelled'].includes(j.Status)" class="link" @click="act(j, 'retry')">
        重新开始
      </button>
      <button v-if="j.Status === 'replaced' && !j.OutputRemoved" class="link" @click="act(j, 'clean')">
        清理输出副本
      </button>
      <button
        v-if="['replaced', 'source-deleted'].includes(j.Status) && !j.PermanentDeletion && j.Backup"
        class="link"
        :disabled="s.busy || s.state?.readonly"
        @click="act(j, 'restore')"
      >
        恢复原片
      </button>
      <button v-if="j.Status === 'ready'" class="link" @click="s.navigate(2)">前往验收</button>
    </div>
  </article>
  <button v-if="!history" class="link" @click="s.navigate(4)">查看历史记录 →</button>
</template>

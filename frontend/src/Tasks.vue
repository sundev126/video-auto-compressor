<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { Layers, Pause, Play } from 'lucide-vue-next'
import { ActionSheet, showToast, type ActionSheetAction } from 'vant'
import { useStore, ask, label, size, duration, engine, type Job } from './store'
import ListPager from './ListPager.vue'
import { useListPage } from './listPage'
const s = useStore()
const completed = shallowRef<Job[]>([])
watch(
  [() => s.taskTab, () => s.completed],
  ([tab, jobs], [previousTab]) => {
    if (tab !== 'completed') return
    if (previousTab !== 'completed') {
      completed.value = jobs
      return
    }
    const remaining = new Map(jobs.map((job) => [job.ID, job]))
    const ordered = []
    for (const previous of completed.value) {
      const job = remaining.get(previous.ID)
      if (!job) continue
      ordered.push(job)
      remaining.delete(job.ID)
    }
    completed.value = [...ordered, ...remaining.values()]
  },
  { immediate: true },
)
const tabs = computed(() => ({
  current: { label: `当前任务 (${s.active.length})`, empty: '暂无任务', jobs: s.active },
  failed: { label: '失败与取消', empty: '暂无失败或取消的任务', jobs: s.failed },
  completed: { label: '已完成', empty: '暂无已完成的任务', jobs: completed.value },
}))
const selected = computed(() => tabs.value[s.taskTab])
const { visible, page, pages, goTo } = useListPage(computed(() => selected.value.jobs))
watch(() => s.taskTab, () => goTo(1))
const compressionRunning = computed(() => s.active.some((job) => ['running', 'checking'].includes(job.Status)))
function imageOutput(job: Job) {
  return job.Result.Codec || job.Image?.Format?.toUpperCase() || 'JPEG'
}
function statusLabel(job: Job) {
  if (job.PermanentDeletion) {
    if (job.Status === 'source-deleted') return '已永久删除'
    if (job.Status === 'deleting' || job.Status === 'purging') return '正在直接删除'
  }
  if (job.Status === 'queued' && s.state?.compressionPaused) return '暂停等待'
  return label[job.Status]
}
function hasBackup(job: Job) {
  return !!job.Backup && !job.PermanentDeletion && ['replaced', 'source-deleted'].includes(job.Status)
}
function hasOutputCopy(job: Job) {
  return job.Status === 'replaced' && !job.OutputRemoved
}
function canSelect(job: Job) {
  return hasBackup(job) || hasOutputCopy(job)
}

const checked = ref(new Set<string>())
const chosen = computed(() => completed.value.filter((job) => checked.value.has(job.ID) && canSelect(job)))
const selectableOnPage = computed(() => visible.value.filter(canSelect))
const pageChecked = computed(() => selectableOnPage.value.length > 0 &&
  selectableOnPage.value.every((job) => checked.value.has(job.ID)))
const batchOpen = ref(false)
const batchErrors = ref<{ id: string; name: string; reason: string }[]>([])
const batchActions = computed(() => [
  { code: 'restore', name: '恢复源文件', jobs: chosen.value.filter(hasBackup), readonly: s.state?.readonly,
    message: '将从备份恢复原图或原片。' },
  { code: 'clean-backup', name: '清理备份源文件', jobs: chosen.value.filter(hasBackup), color: '#b42318',
    message: '将永久删除备份。清理后无法通过 VAC 恢复原图或原片。' },
  { code: 'clean', name: '清理输出副本', jobs: chosen.value.filter(hasOutputCopy),
    message: '将删除对应文件在输出目录里的副本。' },
].map((action) => ({ ...action, description: `适用 ${action.jobs.length} 条`,
  disabled: s.busy || !action.jobs.length || !!action.readonly })))

function toggle(id: string) {
  if (checked.value.has(id)) checked.value.delete(id)
  else checked.value.add(id)
}
function togglePage() {
  const deselect = pageChecked.value
  for (const job of selectableOnPage.value) {
    if (deselect) checked.value.delete(job.ID)
    else checked.value.add(job.ID)
  }
}
async function submitBatch(_: ActionSheetAction, index: number) {
  const action = batchActions.value[index]
  if (!action || action.disabled) return
  const jobs = action.jobs
  if (!(await ask('批量' + action.name + '？',
    `已选 ${chosen.value.length} 条，其中 ${jobs.length} 条适用。` + action.message,
    '确认' + action.name, action.color))) return

  await s.post<{ accepted: string[]; rejected: Record<string, string> }>(
    'jobs/completed',
    { IDs: jobs.map((job) => job.ID), Action: action.code, Confirm: true },
    '',
    ({ accepted, rejected }) => {
      for (const id of accepted) checked.value.delete(id)
      batchErrors.value = jobs.flatMap((job) => rejected[job.ID]
        ? [{ id: job.ID, name: job.Source.Path, reason: rejected[job.ID] }]
        : [])
      showToast(`已提交 ${accepted.length} 条` + (batchErrors.value.length ? `，${batchErrors.value.length} 条未提交` : ''))
    },
  )
}

function originalLabel(job: Job) {
  return job.Image ? '原图' : '原片'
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
  if (
    action === 'clean-backup' &&
    !(await ask(
      '清理备份源文件？',
      '将永久删除备份 ' + j.Backup + '。清理后无法通过 VAC 恢复原片。',
      '清理备份',
      '#b42318',
    ))
  )
    return
  if (action === 'restore' && !(await ask('恢复' + originalLabel(j) + '？', '将用备份恢复 ' + j.Source.Path, '恢复'))) return
  const feedback = action === 'clean-backup' ? '已清理' + originalLabel(j) + '备份' : ''
  if ((await s.post('job/' + j.ID + '/' + action, { Confirm: true }, feedback)) && action === 'restore') {
    s.showSubmittedTasks((task) => task.ID === j.ID)
  }
}
</script>
<template>
  <div class="segment" role="group" aria-label="任务分类">
    <button
      v-for="(tab, key) in tabs"
      :key="key"
      type="button"
      :class="{ on: s.taskTab === key }"
      :aria-pressed="s.taskTab === key"
      @click="s.taskTab = key"
    >
      {{ tab.label }}
    </button>
  </div>
  <div v-if="s.taskTab === 'current'" class="row gap-3 mb-3">
    <span role="status">
      {{ s.state?.compressionPaused ? (compressionRunning ? '正在完成已开始的压缩' : '压缩队列已暂停') : '图片和视频压缩队列' }}
    </span>
    <button type="button" class="secondary shrink-0" :disabled="s.busy"
      @click="s.post('jobs/pause', { Paused: !s.state?.compressionPaused })">
      <Play v-if="s.state?.compressionPaused" /><Pause v-else />
      {{ s.state?.compressionPaused ? '继续压缩' : '暂停压缩' }}
    </button>
  </div>
  <div v-if="!selected.jobs.length" class="card empty">
    <Layers />
    <h3>{{ selected.empty }}</h3>
    <button class="secondary" @click="s.navigate(0)">前往视频库</button>
  </div>
  <template v-if="s.taskTab === 'completed'">
    <div v-if="selectableOnPage.length" class="flex justify-end">
      <button type="button" class="link" :disabled="s.busy" @click="togglePage">
        {{ pageChecked ? '取消本页全选' : '全选本页' }}
      </button>
    </div>
    <details v-if="batchErrors.length" class="card blockcard">
      <summary>{{ batchErrors.length }} 条任务未提交</summary>
      <p v-for="entry in batchErrors" :key="entry.id" class="path">{{ entry.name }} · {{ entry.reason }}</p>
    </details>
  </template>
  <article v-for="j in visible" :key="j.ID" class="card blockcard">
    <div class="flex justify-between gap-2 items-start">
      <label v-if="s.taskTab === 'completed' && canSelect(j)" class="grid h-11 w-11 shrink-0 place-items-center">
        <input type="checkbox" class="size-5 accent-blue-600" :aria-label="'选择 ' + j.Source.Name"
          :checked="checked.has(j.ID)" :disabled="s.busy" @change="toggle(j.ID)" />
      </label>
      <h3 class="path grow min-w-0">{{ j.Source.Name }}</h3>
      <span class="badge" :class="{ error: ['failed', 'delete-failed', 'interrupted'].includes(j.Status) }">{{
        statusLabel(j)
      }}</span>
    </div>
    <p>{{ new Date(j.Created).toLocaleString('zh-CN') }} · {{ size(j.Source.Size) }}</p>
    <p v-if="j.Image">
      图片 · {{ imageOutput(j) }}<template v-if="imageOutput(j) !== 'PNG'"> · 画质 {{ j.Image.Quality }}</template>
      · {{ j.Image.MaxEdge ? '最长边 ' + j.Image.MaxEdge + ' px' : '原尺寸' }}
    </p>
    <p v-else-if="!j.SourceDeletion">
      {{ j.Encoder ? engine(j.Encoder) + ' · ' + j.Encoder : j.Options.Codec.toUpperCase() }} ·
      {{ j.Rate }} kbps
    </p>
    <template v-if="j.Status === 'running' && !j.Image">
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
        j.PermanentDeletion || j.DiscardOriginal ? originalLabel(j) + '已永久删除，无法恢复' :
          j.Backup ? '备份保留至 ' + new Date(j.Expires * 1000).toLocaleDateString() : '备份已清理'
      }}
      <template v-if="j.Backup"><br />{{ originalLabel(j) }}备份 {{ j.Backup }}</template>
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
      <button v-if="hasBackup(j)" class="link error" :disabled="s.busy" @click="act(j, 'clean-backup')">
        清理备份源文件
      </button>
      <button v-if="hasOutputCopy(j)" class="link" :disabled="s.busy" @click="act(j, 'clean')">
        清理输出副本
      </button>
      <button
        v-if="hasBackup(j)"
        class="link"
        :disabled="s.busy || s.state?.readonly"
        @click="act(j, 'restore')"
      >
        恢复{{ originalLabel(j) }}
      </button>
    </div>
  </article>
  <ListPager :page="page" :pages="pages" @change="goTo" />
  <div v-if="s.taskTab === 'completed' && chosen.length" class="bar library-actions">
    <strong>已选 {{ chosen.length }} 条</strong>
    <button type="button" class="link" :disabled="s.busy" @click="checked.clear()">清空</button>
    <button type="button" class="primary ml-auto" :disabled="s.busy" @click="batchOpen = true">批量操作</button>
  </div>
  <ActionSheet v-model:show="batchOpen" :actions="batchActions" close-on-click-action cancel-text="取消" @select="submitBatch" />
</template>

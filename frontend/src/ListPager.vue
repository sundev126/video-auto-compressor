<script setup lang="ts">
import { ref, watch } from 'vue'
import { ChevronLeft, ChevronRight } from 'lucide-vue-next'

const props = defineProps<{ page: number; pages: number; loading?: boolean }>()
const emit = defineEmits<{ change: [page: number] }>()
const target = ref(props.page)
watch(() => props.page, (page) => { target.value = page })

function go(page: number) {
  const next = Math.min(Math.max(page, 1), props.pages)
  target.value = props.page
  if (next !== props.page) emit('change', next)
}
</script>

<template>
  <form v-if="pages > 1" class="list-pager flex items-center justify-between gap-2 my-3" aria-label="列表分页" @submit.prevent="go(target)">
    <button class="secondary" type="button" :disabled="loading || page <= 1" @click="go(page - 1)">
      <ChevronLeft />上一页
    </button>
    <label class="pager-page">
      <input v-model.number="target" :disabled="loading" aria-label="跳转到页码" type="number" inputmode="numeric" enterkeyhint="go" min="1" :max="pages" required />
      <span> / {{ pages }} 页</span>
    </label>
    <button class="secondary" type="button" :disabled="loading || page >= pages" @click="go(page + 1)">
      下一页<ChevronRight />
    </button>
  </form>
</template>

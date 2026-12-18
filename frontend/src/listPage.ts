import { computed, ref, watch, type Ref } from 'vue'

const pageSize = 24

export function useListPage<T>(items: Readonly<Ref<T[]>>) {
  const requested = ref(1)
  const pages = computed(() => Math.max(1, Math.ceil(items.value.length / pageSize)))
  const page = computed(() => Math.min(requested.value, pages.value))
  const visible = computed(() => items.value.slice((page.value - 1) * pageSize, page.value * pageSize))
  watch(pages, () => { requested.value = page.value })

  function goTo(number: number) {
    requested.value = number
    window.scrollTo({ top: 0, behavior: 'instant' })
  }
  return { visible, page, pages, goTo }
}

import { computed, onScopeDispose, ref, shallowReactive, shallowRef, watch, type Ref } from 'vue'
import { showToast } from 'vant'
import { request, useStore, type Video } from './store'

interface Filters {
  q: string
  codec?: string
  folder?: string
  ignored?: boolean
  sort?: string
}
interface LibraryPage {
  items: Video[]
  total: number
  page: number
  pages: number
  revision: string
  summary: { count: number; bytes: number; estimate: number | null; codecs: string[] }
}

export function useMediaLibrary(kind: 'videos' | 'images', filters: Readonly<Ref<Filters>>) {
  const s = useStore()
  const path = 'library/' + kind
  const revision = computed(() => s.state?.libraryRevision)
  const query = computed(() => {
    const { q, codec, folder, ignored, sort } = filters.value
    const params = new URLSearchParams({ q: q.trim() })
    if (codec) params.set('codec', codec)
    if (folder) params.set('folder', folder)
    if (ignored) params.set('ignored', '1')
    if (sort) params.set('sort', sort)
    return params.toString()
  })
  const page = ref(1)
  const retry = ref(0)
  const result = shallowRef<LibraryPage>()
  const appliedQuery = ref<string>()
  const list = computed(() => appliedQuery.value === query.value ? result.value : undefined)
  const loading = ref(true)
  const error = ref('')

  watch(query, () => { page.value = 1 }, { flush: 'sync' })
  watch([revision, query, page, retry], ([, key, number], [, previousKey], onCleanup) => {
    const controller = new AbortController()
    loading.value = true
    error.value = ''
    const changedFilters = previousKey !== undefined && previousKey !== key
    const timer = window.setTimeout(async () => {
      try {
        const data: LibraryPage = await request(path + '?' + key + '&page=' + number, undefined, controller.signal)
        if (controller.signal.aborted) return
        result.value = data
        appliedQuery.value = key
      } catch (e) {
        if (!controller.signal.aborted) error.value = (e as Error).message
      } finally {
        if (!controller.signal.aborted) loading.value = false
      }
    }, changedFilters ? 180 : 0)
    onCleanup(() => {
      window.clearTimeout(timer)
      controller.abort()
    })
  }, { immediate: true })

  const selected = shallowReactive(new Map<string, Video>())
  const choosingAll = ref(false)
  const chosen = computed(() => [...selected.values()])
  const matching = computed(() => {
    const { q, codec, folder, ignored } = filters.value
    if (ignored) return []
    const search = q.trim().toLowerCase()
    const prefix = folder?.replace(/\/+$/, '') + '/'
    return chosen.value.filter((v) => (!search || v.Path.toLowerCase().includes(search)) &&
      (!codec || v.Codec === codec) && (!folder || v.Path.startsWith(prefix)))
  })
  const allSelected = computed(() => !!list.value?.total && list.value.total === matching.value.length)
  let allRequest: AbortController | undefined
  watch(query, () => allRequest?.abort())
  onScopeDispose(() => allRequest?.abort())

  function toggle(file: Video) {
    if (selected.has(file.ID)) selected.delete(file.ID)
    else selected.set(file.ID, file)
  }
  async function toggleAll() {
    if (!list.value?.total || choosingAll.value || loading.value) return
    if (allSelected.value) {
      if (kind === 'videos') selected.clear()
      else for (const file of matching.value) selected.delete(file.ID)
      return
    }
    const key = query.value
    const controller = new AbortController()
    allRequest = controller
    choosingAll.value = true
    try {
      const { items }: { items: Video[] } = list.value.items.length === list.value.total
        ? list.value
        : await request(path + '?' + key + '&all=1', undefined, controller.signal)
      if (controller.signal.aborted || key !== query.value) return
      if (kind === 'videos') selected.clear()
      for (const file of items) selected.set(file.ID, file)
    } catch (e) {
      if (!controller.signal.aborted) showToast((e as Error).message)
    } finally {
      choosingAll.value = false
    }
  }

  watch(revision, async (_, __, onCleanup) => {
    if (!selected.size) return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    const ids = [...selected.keys()]
    try {
      const result: { ids: string[] } = await request(path + '/selection', { IDs: ids }, controller.signal)
      if (controller.signal.aborted) return
      const available = new Set(result.ids)
      for (const id of ids) if (!available.has(id)) selected.delete(id)
    } catch {
      // Retain the selection on connection errors. File operations check versions again.
    }
  })

  function goTo(number: number) {
    if (number === list.value?.page) return
    page.value = number
    window.scrollTo({ top: 0, behavior: 'instant' })
  }
  return { list, lastSummary: computed(() => result.value?.summary), loading, error, retry, goTo,
    selected, chosen, choosingAll, toggle, toggleAll, allSelected }
}

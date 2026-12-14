import { defineStore } from 'pinia'
export const useEditor = defineStore('route-editor', {
  state: () => ({
    graph: false,
    selected: '',
    query: '',
    action: '',
    checked: [] as string[],
    zoom: 1,
    open: [] as string[],
    offsets: {} as Record<string, { x: number; y: number }>,
    path: [] as string[],
    pathRevision: -1,
  }),
})

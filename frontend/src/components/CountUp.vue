<template><span>{{ format(shown) }}</span></template>

<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'

const props = withDefaults(defineProps<{ value: number; format: (n: number) => string; duration?: number }>(), { duration: 700 })
const shown = ref(0)
let frame = 0

// 数值变化时从当前显示值滚动到目标值;系统设置了减少动态效果时直接显示
function run(to: number) {
  cancelAnimationFrame(frame)
  if (matchMedia('(prefers-reduced-motion: reduce)').matches || to === shown.value) {
    shown.value = to
    return
  }
  const from = shown.value
  const start = performance.now()
  const step = (now: number) => {
    const t = Math.min(1, (now - start) / props.duration)
    shown.value = from + (to - from) * (1 - Math.pow(1 - t, 3))
    if (t < 1) frame = requestAnimationFrame(step)
  }
  frame = requestAnimationFrame(step)
}

watch(() => props.value, run, { immediate: true })
onBeforeUnmount(() => cancelAnimationFrame(frame))
</script>

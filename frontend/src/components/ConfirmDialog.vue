<template>
  <dialog ref="dialog" class="confirm" aria-labelledby="confirm-title" @cancel.prevent="answerConfirm(false)" @click.self="answerConfirm(false)">
    <h2 id="confirm-title" class="title-md">{{ confirmState.title }}</h2>
    <p v-if="confirmState.message" class="muted msg">{{ confirmState.message }}</p>
    <div class="actions">
      <button ref="cancelBtn" class="btn ghost" type="button" @click="answerConfirm(false)">取消</button>
      <button class="btn" :class="{ destructive: confirmState.danger }" type="button" @click="answerConfirm(true)">{{ confirmState.confirmText }}</button>
    </div>
  </dialog>
</template>

<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { answerConfirm, confirmState } from '../composables/confirm'

const dialog = ref<HTMLDialogElement>()
const cancelBtn = ref<HTMLButtonElement>()

watch(() => confirmState.open, async (open) => {
  if (open) {
    dialog.value?.showModal()
    await nextTick()
    cancelBtn.value?.focus() // 默认聚焦"取消",避免回车误确认
  } else if (dialog.value?.open) {
    dialog.value.close()
  }
})
</script>

<style scoped>
.confirm {
  width: min(380px, calc(100vw - 32px)); padding: 24px; border: 0; border-radius: 20px; margin: auto;
  background: var(--surface-solid); color: var(--text); box-shadow: 0 20px 60px rgba(0, 0, 0, 0.35);
}
.confirm[open] { animation: pop .18s ease; }
.confirm::backdrop { background: rgba(0, 0, 0, 0.35); animation: dim .18s ease; }
.msg { margin: 8px 0 0; font-size: 14px; }
.actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 22px; }
@keyframes pop { from { opacity: 0; transform: scale(.96); } to { opacity: 1; transform: scale(1); } }
@keyframes dim { from { opacity: 0; } to { opacity: 1; } }
</style>

<template>
  <div class="flex min-h-screen gap-4 p-4 max-lg:flex-col">
    <aside class="glass sticky top-4 flex h-[calc(100vh-2rem)] w-60 shrink-0 flex-col p-4 max-lg:static max-lg:h-auto max-lg:w-full">
      <div class="flex items-center justify-between gap-2.5 px-2 pb-5 pt-1">
        <div class="flex items-center gap-2.5">
          <LumenMark />
          <span class="title-md">LumenAPI</span>
        </div>
        <div ref="menuRoot" class="relative">
          <button ref="avatar" class="avatar" type="button" aria-haspopup="menu" :aria-expanded="open" :aria-label="`账号 ${session.email}`" :title="session.email" @click="open = !open">{{ initial }}</button>
          <Transition name="pop">
            <div v-if="open" class="menu" role="menu">
              <p class="truncate px-3 pb-2 pt-3 text-sm font-medium">{{ session.email }}</p>
              <button class="menu-item" type="button" role="menuitem" @click="logout">退出登录</button>
            </div>
          </Transition>
        </div>
      </div>

      <nav class="flex flex-col gap-1 max-lg:flex-row max-lg:flex-wrap" aria-label="主导航">
        <RouterLink v-for="i in nav" :key="i.to" :to="i.to" class="nav">{{ i.label }}</RouterLink>
      </nav>
    </aside>

    <main class="min-w-0 flex-1 px-2 py-4 lg:px-6">
      <Transition name="page" mode="out-in">
        <div :key="$route.path"><RouterView /></div>
      </Transition>
    </main>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useSession } from '../stores/session'
import LumenMark from './LumenMark.vue'

const session = useSession()
const router = useRouter()
const nav = [
  { to: '/overview', label: '我的用量' },
  { to: '/keys', label: 'API 密钥' },
  { to: '/upstreams', label: '上游' },
  { to: '/priority', label: '优先级' },
  { to: '/prices', label: '定价' },
  { to: '/plugins', label: '插件' },
]
const open = ref(false)
const menuRoot = ref<HTMLElement>()
const avatar = ref<HTMLButtonElement>()
const initial = computed(() => (session.email[0] ?? '?').toUpperCase())

function logout() {
  open.value = false
  session.logout()
  router.push('/login')
}

// 点菜单外面或按 Esc 关闭
const onPointer = (e: PointerEvent) => {
  if (open.value && !menuRoot.value?.contains(e.target as Node)) open.value = false
}
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape' && open.value) {
    open.value = false
    avatar.value?.focus()
  }
}
onMounted(() => {
  document.addEventListener('pointerdown', onPointer)
  document.addEventListener('keydown', onKey)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onPointer)
  document.removeEventListener('keydown', onKey)
})
</script>

<style scoped>
.nav {
  display: block; padding: 9px 12px; border-radius: 12px; font-weight: 500;
  color: var(--text); text-decoration: none; transition: background .2s ease, color .2s ease, transform .15s ease;
}
.nav:hover { background: var(--accent-soft); }
.nav:active { transform: scale(.97); }
.nav.router-link-active { background: var(--accent); color: #fff; }
.avatar {
  width: 32px; height: 32px; border-radius: 50%; border: 0; cursor: pointer; font: inherit; font-size: 13px; font-weight: 600;
  background: var(--accent-soft); color: var(--accent); transition: background .2s ease, color .2s ease, transform .15s ease;
}
.avatar:hover, .avatar[aria-expanded='true'] { background: var(--accent); color: #fff; }
.avatar:active { transform: scale(.92); }
.menu {
  position: absolute; right: 0; top: calc(100% + 8px); z-index: 20; width: 220px; overflow: hidden; transform-origin: top right;
  background: var(--surface-solid); border: 1px solid var(--line); border-radius: 14px; box-shadow: 0 10px 34px rgba(0, 0, 0, 0.22);
}
.menu-item {
  display: block; width: 100%; padding: 10px 12px; border: 0; border-top: 1px solid var(--line); background: transparent;
  font: inherit; font-size: 14px; text-align: left; color: var(--bad); cursor: pointer; transition: background .15s ease;
}
.menu-item:hover { background: var(--accent-soft); }
.pop-enter-active, .pop-leave-active { transition: opacity .16s ease, transform .18s cubic-bezier(.2, .8, .2, 1); }
.pop-enter-from, .pop-leave-to { opacity: 0; transform: scale(.94) translateY(-4px); }
</style>

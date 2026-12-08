<template>
  <div class="grid min-h-screen place-items-center p-6">
    <form class="glass w-full max-w-sm p-8" @submit.prevent="submit">
      <LumenMark :size="44" />
      <h1 class="title-lg mt-5">登录 LumenAPI</h1>

      <div class="mt-7 space-y-4">
        <div>
          <label class="label" for="email">邮箱</label>
          <input id="email" v-model="email" class="input" type="email" autocomplete="email" required />
        </div>
        <div>
          <label class="label" for="pw">密码</label>
          <input id="pw" v-model="password" class="input" type="password" required autocomplete="current-password" />
        </div>
      </div>

      <p v-if="error" class="error" role="alert">{{ error }}</p>

      <button class="btn mt-6 w-full" style="height: 44px" type="submit" :disabled="busy">登录</button>
    </form>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { useSession } from '../stores/session'
import LumenMark from '../components/LumenMark.vue'

const router = useRouter()
const session = useSession()
const email = ref('')
const password = ref('')
const error = ref('')
const busy = ref(false)

async function submit() {
  error.value = ''
  busy.value = true
  try {
    await session.login(email.value, password.value)
    router.push('/overview')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.error { margin: 16px 0 0; color: var(--bad); font-size: 14px; }
</style>

import { defineStore } from 'pinia'
import { request } from '../api/client'

const KEY = 'lumen.session'
interface Saved { token: string; email: string }

function load(): Saved {
  try {
    return JSON.parse(localStorage.getItem(KEY) ?? '') ?? { token: '', email: '' }
  } catch {
    return { token: '', email: '' }
  }
}

interface AuthResponse { token: string; user: { email: string } }

export const useSession = defineStore('session', {
  state: load,
  getters: {
    loggedIn: (s) => s.token !== '',
  },
  actions: {
    async login(email: string, password: string) {
      this.apply(await request<AuthResponse>('/api/auth/login', { method: 'POST', body: { email, password } }))
    },
    apply(r: AuthResponse) {
      this.token = r.token
      this.email = r.user.email
      localStorage.setItem(KEY, JSON.stringify({ token: this.token, email: this.email }))
    },
    logout() {
      this.token = this.email = ''
      localStorage.removeItem(KEY)
    },
  },
})

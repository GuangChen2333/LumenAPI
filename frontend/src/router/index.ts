import { createRouter, createWebHistory } from 'vue-router'
import { useSession } from '../stores/session'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/login', component: () => import('../views/AuthView.vue'), meta: { public: true } },
    {
      path: '/',
      component: () => import('../components/AppShell.vue'),
      children: [
        { path: '', redirect: '/overview' },
        { path: 'overview', component: () => import('../views/OverviewView.vue') },
        { path: 'keys', component: () => import('../views/KeysView.vue') },
        { path: 'upstreams', component: () => import('../views/admin/UpstreamsView.vue') },
        { path: 'priority', component: () => import('../views/admin/PriorityView.vue') },
        { path: 'prices', component: () => import('../views/admin/PricesView.vue') },
        { path: 'plugins', component: () => import('../views/admin/PluginsView.vue') },
      ],
    },
  ],
})

router.beforeEach((to) => {
  const s = useSession()
  if (!to.meta.public && !s.loggedIn) return '/login'
  if (to.meta.public && s.loggedIn) return '/overview'
})

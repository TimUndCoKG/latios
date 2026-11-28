import { createRouter, createWebHistory } from 'vue-router'
import HomeView from '../views/HomeView.vue'
import AddRouteView from '@/views/AddRouteView.vue'
import LoginView from '@/views/LoginView.vue'

const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes: [
    {
      path: '/',
      name: 'home',
      component: HomeView,
    },
    {
      path: '/add-route',
      name: 'addRoute',
      component: AddRouteView,
    },
    {
      path: '/login',
      name: 'login',
      component: LoginView,
    },
  ],
})

// Guard: check the Tapu session (HttpOnly cookie) via the backend before
// entering any page except the login page.
router.beforeEach(async (to) => {
  if (to.path === '/login') return true

  try {
    const response = await fetch('/latios-api/auth/me')
    if (response.ok) return true
  } catch {
    // network error -> fall through to login
  }

  return {
    path: '/login',
    query: { redirect: to.fullPath },
  }
})

export default router

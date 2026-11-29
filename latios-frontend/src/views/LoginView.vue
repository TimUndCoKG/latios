<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'

const route = useRoute()

const redirectPath = (route.query.redirect as string) || '/latios/'

// 'tapu' | 'local' | 'dev' — which auth flow the backend is running
const mode = ref<'tapu' | 'local' | 'dev' | 'unknown'>('unknown')

const error = ref<string | null>(null)
const username = ref('')
const password = ref('')
const loading = ref(false)

onMounted(async () => {
  try {
    const res = await fetch('/latios-api/auth/mode')
    if (res.ok) {
      mode.value = (await res.json()).mode
    }
  } catch {
    mode.value = 'local'
  }
})

function loginWithTapu() {
  // Backend starts the OAuth2/PKCE flow against Tapu and redirects back
  // to /latios-api/auth/callback, which sets the HttpOnly session cookie.
  window.location.href =
    '/latios-api/auth/login?redirect=' + encodeURIComponent(redirectPath)
}

async function loginLocal() {
  try {
    loading.value = true

    const response = await fetch('/latios-api/login', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json'
      },
      body: JSON.stringify({
        username: username.value,
        password: password.value,
        redirect: redirectPath,
      })
    })

    if (response.type === 'opaqueredirect' || response.status === 302 || response.ok) {
      window.location.href = redirectPath
    } else {
      throw new Error(`HTTP error! status: ${response.status}`)
    }
  } catch (e: any) {
    password.value = ''
    error.value = e.message
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div class="bg-base-200 rounded-box p-4">
    <!-- Tapu SSO (or dev mode) -->
    <fieldset v-if="mode === 'tapu' || mode === 'dev'" class="fieldset w-xs">
      <legend class="fieldset-legend text-2xl">Latios Login</legend>
      <p class="label pt-2">Sign in with your Tapu account.</p>
      <div class="flex flex-col gap-2 pt-3">
        <button type="button" class="btn btn-primary mt-4" @click="loginWithTapu">
          Sign in with Tapu
        </button>
      </div>
    </fieldset>

    <!-- Local username/password (standalone mode) -->
    <div v-else-if="loading" class="p-4">
      <span class="loading loading-spinner loading-lg"></span>
    </div>
    <form v-else class="header" @submit.prevent="loginLocal">
      <fieldset class="fieldset w-xs">
        <legend class="fieldset-legend text-2xl">Latios Login</legend>

        <label class="label pt-2">Username</label>
        <input v-model="username" class="input" placeholder="user" required />

        <label class="label">Password</label>
        <input v-model="password" class="input" type="password" placeholder="********" required />

        <div class="flex flex-col gap-2 pt-3">
          <button type="submit" class="btn btn-primary mt-4">Submit</button>
        </div>
      </fieldset>
    </form>

    <div v-if="error" class="text-red-500 mt-4">Error: {{ error }}</div>
  </div>
</template>

<style scoped>
.header {
  display: flex;
  justify-content: space-between;
  align-items: center;
}
</style>

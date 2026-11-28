<script setup lang="ts">
import { useRoute } from 'vue-router'

const route = useRoute()

const redirectPath = (route.query.redirect as string) || '/latios/'

function loginWithTapu() {
  // Backend starts the OAuth2/PKCE flow against Tapu and redirects back
  // to /latios-api/auth/callback, which sets the HttpOnly session cookie.
  window.location.href =
    '/latios-api/auth/login?redirect=' + encodeURIComponent(redirectPath)
}
</script>

<template>
  <div class="bg-base-200 rounded-box p-4">
    <fieldset class="fieldset w-xs">
      <legend class="fieldset-legend text-2xl">Latios Login</legend>
      <p class="label pt-2">Sign in with your Tapu account.</p>
      <div class="flex flex-col gap-2 pt-3">
        <button type="button" class="btn btn-primary mt-4" @click="loginWithTapu">
          Sign in with Tapu
        </button>
      </div>
    </fieldset>
  </div>
</template>

<script setup lang="ts">
import Toasts from '@/components/ui/Toasts.vue'
import Confirm from '@/components/ui/Confirm.vue'
import PromptDialog from '@/components/ui/PromptDialog.vue'
import ReauthDialog from '@/components/ReauthDialog.vue'
</script>

<template>
  <RouterView />
  <Confirm />
  <PromptDialog />
  <ReauthDialog />
  <Toasts />
</template>

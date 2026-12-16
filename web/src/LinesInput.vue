<script setup lang="ts">
import { lines } from "./client";

const model = defineModel<string[]>({ required: true });
</script>

<template>
  <textarea
    :value="model.join('\n')"
    @input="model = ($event.target as HTMLTextAreaElement).value.split('\n')"
    @change="model = lines(($event.target as HTMLTextAreaElement).value)"
  />
</template>

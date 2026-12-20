<script setup lang="ts">
import { computed, useId } from 'vue'
import Checkbox from 'primevue/checkbox'
import { splitChoices, type ConfigOption } from '@/lib/settings'

const props = defineProps<{ options: ConfigOption[] }>()

// The chosen values, separated by commas.
const value = defineModel<string>({ required: true })

const id = useId()

const chosen = computed({
  get: () => splitChoices(value.value),
  set: (picked: string[]) => {
    value.value = props.options.map(o => o.value).filter(v => picked.includes(v)).join(',')
  },
})
</script>

<template>
  <div style="display: flex; flex-direction: column; gap: 0.75rem">
    <div v-for="option in options" :key="option.value" style="display: flex; align-items: flex-start; gap: 0.75rem">
      <Checkbox v-model="chosen" :value="option.value" :inputId="`${id}-${option.value}`" />
      <label :for="`${id}-${option.value}`" style="cursor: pointer">
        {{ option.name }}
        <span v-if="option.description" style="display: block; font-size: 12px; opacity: 0.6; margin-top: 2px">{{ option.description }}</span>
      </label>
    </div>
    <small v-if="chosen.length === 0" style="color: var(--p-red-400)">Choose at least one.</small>
  </div>
</template>

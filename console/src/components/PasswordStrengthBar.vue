<template>
  <div v-if="score > 0" class="password-strength" :class="level" aria-hidden="true">
    <span
      v-for="i in segments"
      :key="i"
      class="strength-segment"
      :class="{ filled: i <= score }"
    />
  </div>
</template>

<script setup lang="ts">
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

import { PASSWORD_STRENGTH_SEGMENTS, type PasswordStrengthLevel } from '@/utils/password-strength'

defineProps<{
  /** 0-5，点亮格数 */
  score: number
  level: PasswordStrengthLevel | ''
}>()

const segments = PASSWORD_STRENGTH_SEGMENTS
</script>

<style scoped>
.password-strength {
  display: flex;
  align-items: center;
  gap: 4px;
  width: 100%;
}

.strength-segment {
  flex: 1;
  height: 4px;
  border-radius: 2px;
  background: var(--td-component-stroke);
  transition: background-color 0.3s;
}

.password-strength.weak .strength-segment.filled {
  background: var(--td-error-color);
}

.password-strength.medium .strength-segment.filled {
  background: var(--td-warning-color);
}

.password-strength.strong .strength-segment.filled {
  background: var(--td-success-color);
}
</style>

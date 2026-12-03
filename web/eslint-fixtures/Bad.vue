<script setup lang="ts">
// Intentionally violating fixture for `make web-lint-selftest`: exactly one
// vue/multi-word-component-names error, taken from the file name. eslint.config.js ignores
// eslint-fixtures/, so `make web-lint` never lints this file; only the self-test does, with
// --no-ignore. Nothing else here violates a rule.
</script>

<template>
  <p>bad</p>
</template>

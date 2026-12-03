<script lang="ts">
  import type { Snippet } from 'svelte';
  import { setTopbarMenuScope } from './topbarActions.js';

  let { children }: { children: Snippet } = $props();

  setTopbarMenuScope();
</script>

{@render children()}

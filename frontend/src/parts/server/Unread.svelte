<!-- A card whose settings couldn't be read: says why, in its place. -->
<script lang="ts">
  import { Card, Badge } from '@overfin/ui';

  let { title, error }: { title: string; error: string } = $props();
</script>

<Card {title}>
  {#snippet badge()}<Badge kind="err">Can't be read</Badge>{/snippet}
  <p class="error">Its settings couldn't be read: {error}. Reload the page to try again; Overfin's log may say more.</p>
</Card>

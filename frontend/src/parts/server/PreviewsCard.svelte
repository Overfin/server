<!-- Whether Overfin makes seek-bar previews, off by default. -->
<script lang="ts">
  import { Card, Badge, Setting, Status, Busy, toast } from '@overfin/ui';
  import { api } from '../../lib/api';
  import { message } from '../../lib/format';
  import { unsaved } from '../../lib/router.svelte';
  import type { Line, Previews } from '../../lib/types-server';

  let { pv, reload }: { pv: Previews; reload: () => void } = $props();

  // svelte-ignore state_referenced_locally
  let on = $state(pv.on);
  let st = $state<Line>({ text: '', kind: '' });
  $effect(() => unsaved(() => on !== pv.on));

  async function save() {
    st = { text: '', kind: '' }; // an earlier failure's line goes
    if (on === pv.on) {
      toast('Nothing to save.');
      return;
    }
    const out = await api<Previews>('PUT', '/admin/api/previews', { on });
    toast(out.on ? 'Overfin makes previews now.' : 'Overfin makes no more previews.');
    reload();
  }
</script>

<Card title="Seek-bar previews" description="Small pictures shown above the seek bar while seeking. Overfin makes them from each video file, kept by file: a file moved or renamed keeps them. It takes time and disk space (a few MB per video), and pauses while a stream is being converted.">
  {#snippet badge()}{#if pv.on}<Badge kind="ok">On</Badge>{:else}<Badge kind="plain">Off</Badge>{/if}{/snippet}
  <Setting label="Make previews" hint="On: Overfin makes them for every video, new arrivals first, then the most valued; the first time, with a large library, that takes days. Off: no more are made; those made stay.">
    {#snippet children(ids)}<input type="checkbox" bind:checked={on} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
  </Setting>
  {#snippet foot()}
    <Status text={st.text} kind={st.kind} />
    <Busy kind="primary" action={save} fail={(err) => (st = { text: message(err), kind: 'error' })}>Save</Busy>
  {/snippet}
</Card>

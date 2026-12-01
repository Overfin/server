<!-- Whether Overfin marks intros, recaps and end credits itself, on by
     default. -->
<script lang="ts">
  import { Card, Badge, Setting, Status, Busy, toast } from '@overfin/ui';
  import { api } from '../../lib/api';
  import { message } from '../../lib/format';
  import { unsaved } from '../../lib/router.svelte';
  import type { Line, Marks } from '../../lib/types-server';

  let { mk, reload }: { mk: Marks; reload: () => void } = $props();

  // svelte-ignore state_referenced_locally
  let on = $state(mk.on);
  let st = $state<Line>({ text: '', kind: '' });
  $effect(() => unsaved(() => on !== mk.on));

  async function save() {
    st = { text: '', kind: '' }; // an earlier failure's line goes
    if (on === mk.on) {
      toast('Nothing to save.');
      return;
    }
    const out = await api<Marks>('PUT', '/admin/api/marks', { on });
    toast(out.on ? 'Overfin marks intros and credits now.' : 'Overfin marks no more intros and credits.');
    reload();
  }
</script>

<Card title="Intros and credits" description="Where each episode's intro and recap, and each film's and episode's end credits, start and end, so the player offers to skip them and counts a title watched at its credits. Overfin finds them from each video file: an episode by comparing it with the others of its season, a film by its chapters and its last minutes. It takes time (with an NVIDIA GPU chosen for converting, about a minute an episode), and pauses while a stream is being converted.">
  {#snippet badge()}{#if mk.on}<Badge kind="ok">On</Badge>{:else}<Badge kind="plain">Off</Badge>{/if}{/snippet}
  <Setting label="Mark intros and credits" hint="On: every video is marked, new arrivals first, then the most valued; the first time, with a large library, that takes days. Off: no more are marked; those marked stay.">
    {#snippet children(ids)}<input type="checkbox" bind:checked={on} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
  </Setting>
  {#snippet foot()}
    <Status text={st.text} kind={st.kind} />
    <Busy kind="primary" action={save} fail={(err) => (st = { text: message(err), kind: 'error' })}>Save</Busy>
  {/snippet}
</Card>

<!-- Browses folders as Overfin sees them, and picks one, in a window of
     its own (over the library's). -->
<script lang="ts">
  import { Modal, toast } from '@overfin/ui';
  import { api } from '../../lib/api';
  import { message } from '../../lib/format';
  import { icons } from '../../lib/icons';
  import Icon from '../Icon.svelte';
  import type { Folders } from '../../lib/types-library';

  let { pick, close }: { pick: (path: string) => void; close: () => void } = $props();

  let typed = $state('');
  let shown = $state<Folders | null>(null);

  // The folder opened last is the one shown, whichever answers last.
  let asked = 0;
  async function open(path: string) {
    const mine = ++asked;
    try {
      const d = await api<Folders>('GET', `/admin/api/folders?path=${encodeURIComponent(path)}`);
      if (mine !== asked) return;
      typed = d.path;
      shown = d;
    } catch (err) {
      if (mine === asked) toast(message(err), true);
    }
  }

  open('');
</script>

<Modal title="Add a folder" description="As Overfin sees it: type a path, or open folders from here." {close}>
  {#if shown}
    {@const d = shown}
    <div class="row">
      <input class="mono" placeholder="/media/films" autocomplete="off" spellcheck="false" aria-label="Folder" bind:value={typed}
        onkeydown={(e) => { if (e.key === 'Enter') { e.preventDefault(); open(typed); } }} />
      <button type="button" onclick={() => open(typed)}>Go</button>
    </div>
    <ul class="list">
      {#if d.parent !== ''}
        <li><a href="#up" onclick={(e) => { e.preventDefault(); open(d.parent); }}>↑ Up</a></li>
      {/if}
      <!-- At the top, the drives and mounts ("/", "/media"): whole paths. -->
      {#each d.folders as f (f)}
        <li><Icon paths={icons.folder} /><a href="#open" class="mono" onclick={(e) => { e.preventDefault(); open(f); }}>{d.path ? f.split('/').pop() : f}</a></li>
      {/each}
      {#if !d.folders.length}<li><div class="hint">No folders in here.</div></li>{/if}
    </ul>
  {/if}
  {#snippet foot()}
    <span class="grow"></span>
    <button type="button" onclick={close}>Cancel</button>
    <button type="button" class="primary" disabled={!shown?.path} onclick={() => pick(shown!.path)}>Choose this folder</button>
  {/snippet}
</Modal>

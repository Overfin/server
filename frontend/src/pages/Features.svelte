<!-- Features & limits: what this server offers, and how far it goes. One
     form for the whole page, saved at once from its bar, which shows only
     with unsaved changes. Changes kept in the browser (a draft) survive
     the sign-in a save may need first. -->
<script lang="ts">
  import { PageHead, Card, Setting, Busy, Notice, Loading, toast } from '@overfin/ui';
  import { api, ApiError } from '../lib/api';
  import { message, numberIn } from '../lib/format';
  import { leaveFreely, unsaved } from '../lib/router.svelte';
  import type { FeatureSettings, FeaturesState } from '../lib/types-people';

  const DRAFT = 'overfin-panel-draft';

  // A field of the form: where its value goes in the settings, and how.
  type Kind = 'number' | 'choice' | 'text' | 'onOff';
  interface Field {
    path: string;
    kind: Kind;
    label: string;
    zero?: string;
  }

  let data = $state<FeaturesState | null>(null);
  let problem = $state('');
  let draft = $state<FeatureSettings | null>(null);
  // The form's values, by field key.
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  let values = $state<Record<string, any>>({});
  let baseline = $state('');
  let fields: Field[] = [];

  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const at = (obj: any, path: string) => path.split('.').reduce((o, k) => o?.[k], obj);

  function load(f: FeatureSettings) {
    for (const fl of fields) {
      const v = at(f, fl.path);
      values[fl.path] = fl.kind === 'onOff' ? v === 'on' : fl.kind === 'text' ? v || '' : v;
    }
  }

  function collect(): FeatureSettings {
    const out = structuredClone($state.snapshot(data!.features));
    for (const fl of fields) {
      const keys = fl.path.split('.');
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      const parent = keys.slice(0, -1).reduce((o: any, k) => (o[k] ??= {}), out);
      const last = keys.at(-1)!;
      const v = values[fl.path];
      parent[last] = fl.kind === 'number' ? Number(v) : fl.kind === 'onOff' ? (v ? 'on' : 'off') : fl.kind === 'text' ? String(v ?? '').trim() : v;
    }
    return out;
  }

  // What's saved, as the form reads it back: unsaved changes are any
  // difference from it.
  function settle() {
    load(data!.features);
    baseline = JSON.stringify(collect());
  }

  const dirty = $derived(data !== null && baseline !== '' && JSON.stringify(collect()) !== baseline);
  // Leaving with unsaved changes asks first.
  $effect(() => unsaved(() => dirty));

  async function start() {
    try {
      const s = await api<FeaturesState>('GET', '/admin/api/features');
      try { draft = JSON.parse(sessionStorage.getItem(DRAFT) || 'null'); } catch { draft = null; }
      const f: Field[] = [];
      f.push(
        { path: 'limits.onLimit', kind: 'choice', label: 'One stream too many' },
        { path: 'limits.originalFile', kind: 'onOff', label: 'Players may get the original file' },
        { path: 'limits.maxTranscodesTotal', kind: 'number', label: 'Transcodes on the server', zero: '0: no limit' },
        { path: 'limits.maxBitrateKbps', kind: 'number', label: 'Bitrate cap (kbps)', zero: '0: no cap' },
        { path: 'limits.peerTranscodeReserve', kind: 'number', label: 'Transcodes kept from other servers' },
        { path: 'limits.pinAttempts', kind: 'number', label: 'Wrong PINs before a lock' },
        { path: 'wishes.to', kind: 'choice', label: 'Wishes go to' },
        { path: 'wishes.keptDays', kind: 'number', label: 'Kept after arriving (days)' },
      );
      fields = f;
      data = s;
      // A draft fills in over the current settings: one kept from an older
      // version may lack sections, or have some that are gone.
      const begin = structuredClone({ ...s.features,
        ...Object.fromEntries(Object.entries(draft || {}).filter(([k]) => k in s.features)) });
      settle();
      load(begin);
    } catch (err) {
      problem = message(err);
    }
  }

  function discard() {
    sessionStorage.removeItem(DRAFT);
    settle();
  }

  async function save() {
    // An empty number field is refused, not saved as 0.
    for (const fl of fields) if (fl.kind === 'number') numberIn(values[fl.path], fl.label, fl.zero);
    const wanted = collect();
    try {
      const out = await api<{ features: FeatureSettings }>('PUT', '/admin/api/features', wanted);
      sessionStorage.removeItem(DRAFT);
      data!.features = out.features;
      settle();
      toast('Saved and applied.');
    } catch (err) {
      if (err instanceof ApiError && err.type === 'step-up-required') {
        // Changes need a recent sign-in: keep them, sign in, come back.
        sessionStorage.setItem(DRAFT, JSON.stringify(wanted));
        leaveFreely();
        location.href = '/admin/login?return=/admin/%23/features';
        return;
      }
      throw err;
    }
  }

  start();
</script>

<PageHead title="Features & limits" description="What this server offers, and how far it goes. Changes apply once saved." />

{#if problem}
  <Notice warn>{problem}</Notice>
{:else if !data}
  <Loading />
{:else}
  {#if draft}<div class="notice warn">Your unsaved changes are back: save them to apply them.</div>{/if}


  <div class="cards">
    <Card title="Streams">
      <Setting label="One stream too many" hint="When an account starts more streams than its template allows.">
        {#snippet children(ids)}
          <select bind:value={values['limits.onLimit']} aria-labelledby={ids.label} aria-describedby={ids.hint}>
            <option value="replace-oldest">Replace the oldest</option>
            <option value="refuse">Refuse the new one</option>
          </select>
        {/snippet}
      </Setting>
      <Setting label="Players may get the original file" hint="A version's file as it is, when the player plays it: whoever plays it can save it too. Off: remuxed or converted instead. Other servers' viewers go by their pairing's limits.">
        {#snippet children(ids)}<input type="checkbox" bind:checked={values['limits.originalFile']} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
      </Setting>
      <Setting label="Transcodes on the server" hint="Re-encoded video only, not repackaging. 0: no limit.">
        {#snippet children(ids)}<input type="number" min="0" bind:value={values['limits.maxTranscodesTotal']} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
      </Setting>
      <Setting label="Bitrate cap (kbps)" hint="0: no cap.">
        {#snippet children(ids)}<input type="number" min="0" bind:value={values['limits.maxBitrateKbps']} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
      </Setting>
      <Setting label="Transcodes kept from other servers" hint="Of the server's transcodes, how many servers paired with this one (Federation) can never take, together: kept for your own people. 0: none kept.">
        {#snippet children(ids)}<input type="number" min="0" bind:value={values['limits.peerTranscodeReserve']} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
      </Setting>
    </Card>
    <Card title="Accounts">
      <Setting label="Wrong PINs before a lock" hint="From 3 to 10.">
        {#snippet children(ids)}<input type="number" min="3" max="10" bind:value={values['limits.pinAttempts']} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
      </Setting>
    </Card>
    <!-- Wishlists: each profile's titles to get, taken in turns, account
         by account; what fetches them. -->
    <Card title="Wishes" description="Each profile lists the films and seasons it would like here; Overfin takes turns, account by account.">
      <Setting label="Wishes go to" hint="Nowhere: no wishlist is offered. Overtide: it fetches them in Overfin's turns, and says back what became of each; its key needs Wishes to fetch (Apps).">
        {#snippet children(ids)}
          <select bind:value={values['wishes.to']} aria-labelledby={ids.label} aria-describedby={ids.hint}>
            <option value="">Nowhere</option>
            <option value="overtide">Overtide</option>
          </select>
        {/snippet}
      </Setting>
      <Setting label="Kept after arriving (days)" hint="A wished title weighs in the values this long after it arrives, until those who wished for it watched it. From 1 to 365." sub off={!values['wishes.to']}>
        {#snippet children(ids)}<input type="number" min="1" max="365" bind:value={values['wishes.keptDays']} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
      </Setting>
    </Card>
  </div>

  {#if dirty}
    <div class="savebar">
      <span class="grow">You have unsaved changes.</span>
      <button type="button" class="ghost" onclick={discard}>Discard</button>
      <Busy kind="primary" action={save}>Save changes</Busy>
    </div>
  {/if}
{/if}

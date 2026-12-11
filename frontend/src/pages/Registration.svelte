<!-- Registration: who may make an account here, and how. With Overfin's
     own sign-in: the password rules, and invitations, which need email
     (the person's address is confirmed by a link). With an identity
     provider: invitations, and whether accounts are only by invitation.
     Either way: the other Jellyfin server people may bring their history
     from (the migration feature). -->
<script lang="ts">
  import { PageHead, Card, Setting, Status, Busy, Loading, Notice } from '@overfin/ui';
  import { api, ApiError } from '../lib/api';
  import { message, numberIn } from '../lib/format';
  import { unsaved } from '../lib/router.svelte';
  import type { FeaturesState, Registration } from '../lib/types-people';
  import Invites from '../parts/people/Invites.svelte';

  let loaded = $state(false);
  let problem = $state('');
  let reg = $state<Registration | null>(null);
  let features = $state<FeaturesState | null>(null);
  let status = $state<{ text: string; kind: '' | 'ok' | 'error' }>({ text: '', kind: '' });

  // The password rules' fields.
  let minLength = $state<number | string>(10);
  let copiedSetup = $state<'reminder' | 'hold'>('reminder');
  let setupStatus = $state<{ text: string; kind: '' | 'ok' | 'error' }>({ text: '', kind: '' });
  let digit = $state(false);
  let special = $state(false);
  // With an identity provider: accounts only by invitation.
  let only = $state(false);
  // The other server people bring their history from; empty: none.
  let from = $state('');
  let fromStatus = $state<{ text: string; kind: '' | 'ok' | 'error' }>({ text: '', kind: '' });
  const savedFrom = () => features?.features.modules?.migration?.from || '';

  // Leaving with changes not saved asks first.
  $effect(() => unsaved(() => (reg ? String(minLength) !== String(reg.rules.minLength) || digit !== reg.rules.digit || special !== reg.rules.special || copiedSetup !== reg.copiedSetup
    : !!features && only !== (features.features.modules?.invites?.required === 'on')) || (!!features && from.trim() !== savedFrom())));

  // With an identity provider the password rules' route isn't there (404):
  // any other failure is one, said, not a page loading for ever.
  async function load() {
    try {
      reg = await api<Registration>('GET', '/admin/api/registration').catch((err) => {
        if (err instanceof ApiError && err.status === 404) return null;
        throw err;
      });
      if (reg) {
        ({ minLength, digit, special } = reg.rules);
        copiedSetup = reg.copiedSetup;
      }
      features = await api<FeaturesState>('GET', '/admin/api/features');
      only = features.features.modules?.invites?.required === 'on';
      from = savedFrom();
      loaded = true;
    } catch (err) {
      problem = message(err);
    }
  }

  async function saveRules() {
    const out = await api<Registration>('PUT', '/admin/api/registration', { rules: { minLength: numberIn(minLength, 'Minimum length'), digit, special } });
    status = { text: 'Saved: every new password follows them.', kind: 'ok' };
    Object.assign(reg!, out);
  }

  async function saveSetup() {
    const out = await api<Registration>('PUT', '/admin/api/registration', { rules: reg!.rules, copiedSetup });
    setupStatus = { text: 'Saved.', kind: 'ok' };
    Object.assign(reg!, out);
  }

  async function saveOnly() {
    // Only this setting: the server keeps the others as they are now.
    const out = await api<{ features: FeaturesState['features'] }>('PUT', '/admin/api/features', { modules: { invites: { required: only ? 'on' : 'off' } } });
    features!.features = out.features;
    status = { text: 'Saved.', kind: 'ok' };
  }

  async function saveFrom() {
    const address = from.trim();
    if (address && !/^https?:\/\/[^\s/?#@]+/.test(address)) {
      fromStatus = { text: 'An address starting with http:// or https://, without a user name, query or #.', kind: 'error' };
      return;
    }
    const out = await api<{ features: FeaturesState['features'] }>('PUT', '/admin/api/features', { modules: { migration: { from: address } } });
    features!.features = out.features;
    from = address;
    fromStatus = { text: address ? 'Saved: people can bring their history from it.' : 'Saved: nobody is offered it now.', kind: 'ok' };
  }

  const fail = (err: Error) => (status = { text: message(err), kind: 'error' });

  load();
</script>

<PageHead title="Registration" description={!loaded ? '' : reg
  ? 'Who can make an account here: with an invitation, choosing their password, then confirming their address by email.'
  : 'Invitations, and who gets an account.'} />

{#if problem}
  <Notice warn>{problem}</Notice>
{:else if !loaded}
  <Loading />
{:else}
  {#if reg}
    <Card title="Passwords" description="What every new password must have: registering, a forgotten one, the account page, and a setup link's.">
      <Setting label="Minimum length" hint="From 10 to 64 characters.">
        {#snippet children(ids)}<input type="number" min="10" max="64" bind:value={minLength} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
      </Setting>
      <Setting label="A digit">
        {#snippet children(ids)}<input type="checkbox" bind:checked={digit} aria-labelledby={ids.label} />{/snippet}
      </Setting>
      <Setting label="A special character" hint="Anything but a letter or a digit; a space counts.">
        {#snippet children(ids)}<input type="checkbox" bind:checked={special} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
      </Setting>
      {#snippet foot()}
        <Status text={status.text} kind={status.kind} />
        <Busy kind="primary" action={saveRules} {fail}>Save</Busy>
      {/snippet}
    </Card>
    {#if reg.mail}
      <Card title="Setup links you copy" description="Someone you add chooses their password from a setup link. Emailed by Overfin, opening it proves their address; copied and handed over by you, it doesn't, so they confirm it by email.">
        <Setting label="Until their address is confirmed" hint="Sign in, reminded: they sign in at once and the site asks them to confirm it. Wait to sign in: they confirm it before signing in, so a mistyped address keeps them out until you correct it.">
          {#snippet children(ids)}
            <select bind:value={copiedSetup} aria-labelledby={ids.label} aria-describedby={ids.hint}>
              <option value="reminder">Sign in, reminded</option>
              <option value="hold">Wait to sign in</option>
            </select>
          {/snippet}
        </Setting>
        {#snippet foot()}
          <Status text={setupStatus.text} kind={setupStatus.kind} />
          <Busy kind="primary" action={saveSetup} fail={(err: Error) => (setupStatus = { text: message(err), kind: 'error' })}>Save</Busy>
        {/snippet}
      </Card>
    {/if}
    {#if !reg.mail}
      <p class="notice">Invitations need email (Server → Email) and the site's address (site.url): the person confirms their address by a link sent there. Until then, accounts are made by you, on People.</p>
    {/if}
  {:else}
    <Card title="Who gets an account" description="People sign in at your identity provider; their account here is made at their first visit.">
      <Setting label="Accounts only by invitation" hint="Without one, nobody gets an account; admins and people bringing a previous account still do.">
        {#snippet children(ids)}<input type="checkbox" bind:checked={only} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
      </Setting>
      {#snippet foot()}
        <Status text={status.text} kind={status.kind} />
        <Busy kind="primary" action={saveOnly} {fail}>Save</Busy>
      {/snippet}
    </Card>
  {/if}
  <Card title="History from another server" description="People bring what they watched, where they stopped and their favorites from your other Jellyfin server, with their username and password there, once: when they set their account up, or later from their account page. Nothing changes on that server, and their password is never kept.">
    <Setting label="The other server's address" hint="As Overfin reaches it, such as http://192.0.2.10:8096. Empty: nobody is offered it.">
      {#snippet children(ids)}<input type="url" bind:value={from} placeholder="http://192.0.2.10:8096" aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
    </Setting>
    {#snippet foot()}
      <Status text={fromStatus.text} kind={fromStatus.kind} />
      <Busy kind="primary" action={saveFrom} fail={(err: Error) => (fromStatus = { text: message(err), kind: 'error' })}>Save</Busy>
    {/snippet}
  </Card>
  {#if !reg || reg.mail}
    <Invites sendInvitation={reg ? (email, link) => api<{ summary: string }>('POST', '/admin/api/registration/send', { email, link }) : null} />
  {/if}
{/if}

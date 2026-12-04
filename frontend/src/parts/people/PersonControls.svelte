<!-- What an admin can do about someone who signs in here: a setup link
     (a new account, or they forgot their password), the admin mark, the
     lock (no password change, no deleting the account), and,
     before they have an account, removing them. -->
<script lang="ts">
  import { Badge, Busy, ask, toast, day } from '@overfin/ui';
  import { api } from '../../lib/api';
  import type { Person } from '../../lib/types-people';
  import SetupLink from './SetupLink.svelte';

  let { person: x, reload }: { person: Person; reload: () => void } = $props();

  let linkOpen = $state(false);

  const standing = $derived(x.waitingSetup ? 'Waiting for setup: they haven\'t chosen their password yet'
    : !x.confirmed && x.registered ? 'Registered: waiting for their address\'s confirmation'
    : !x.confirmed ? 'Address not confirmed: they confirm it before signing in'
    : x.unverified ? 'Address not confirmed: they\'re asked to confirm it'
    : x.mustChange ? 'Chooses a new password at the next sign-in' : '');

  async function cancel() {
    await api('DELETE', `/admin/api/people/${x.id}/setup-link`);
    toast(`${x.email}'s setup link no longer works.`);
    reload();
  }

  async function toggleAdmin() {
    const question = x.admin
      ? `Take away ${x.email}'s admin? They can't open the control panel any more.`
      : `Make ${x.email} an admin? They get the whole control panel: people, settings, everything here.`;
    if (!(await ask(question, { yes: x.admin ? 'Remove admin' : 'Make admin', danger: !x.admin }))) return;
    await api('PATCH', `/admin/api/people/${x.id}`, { admin: !x.admin });
    toast(x.admin ? `${x.email} is no longer an admin.` : `${x.email} is an admin now.`);
    reload();
  }

  async function toggleLock() {
    const question = x.locked
      ? `Unlock ${x.email}'s account? They can change its password and delete it again.`
      : `Lock ${x.email}'s account? They can't change its password nor delete it, until you unlock it.`;
    if (!(await ask(question, { yes: x.locked ? 'Unlock' : 'Lock' }))) return;
    await api('PATCH', `/admin/api/people/${x.id}`, { locked: !x.locked });
    toast(x.locked ? `${x.email}'s account is unlocked.` : `${x.email}'s account is locked.`);
    reload();
  }

  async function remove() {
    if (!(await ask(`Remove ${x.email}? They can't sign in any more.`, { yes: 'Remove', danger: true }))) return;
    await api('DELETE', `/admin/api/people/${x.id}`);
    toast(`${x.email} removed.`);
    reload();
  }
</script>

<div class="name">
  {x.email}
  {#if x.admin}{' '}<Badge kind="info">Admin</Badge>{/if}
  {#if x.disabled}{' '}<Badge kind="err">Disabled</Badge>{/if}
  {#if x.locked}{' '}<Badge kind="info">Locked</Badge>{/if}
</div>
{#if standing}<div class="hint">{standing}</div>{/if}
{#if x.setupExpires}<div class="hint">{`A setup link works until ${day(x.setupExpires)}.`}</div>{/if}
<div class="actions-row">
  <button type="button" class="small" onclick={() => (linkOpen = true)}>{x.waitingSetup ? 'Send a setup link' : 'A new password: setup link'}</button>
  {#if x.setupExpires}<Busy small action={cancel}>Cancel the link</Busy>{/if}
  <Busy small action={toggleAdmin}>{x.admin ? 'Remove admin' : 'Make admin'}</Busy>
  <Busy small action={toggleLock}>{x.locked ? 'Unlock' : 'Lock'}</Busy>
  {#if !x.accountId}<Busy small kind="danger" action={remove}>Remove</Busy>{/if}
</div>

{#if linkOpen}
  <SetupLink person={x} done={reload} close={() => (linkOpen = false)} />
{/if}

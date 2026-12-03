<!-- Overfin's control panel: the sidebar's menu, and the page the address
     names (#/server, #/people…). -->
<script lang="ts">
  import { Shell, Dialogs, Toasts, Loading, Notice } from '@overfin/ui';
  import type { NavGroup } from '@overfin/ui';
  import { api } from './lib/api';
  import { message, setLanguageNames } from './lib/format';
  import { icons } from './lib/icons';
  import { mayLeave, leaveFreely, route } from './lib/router.svelte';
  import { watchNews } from './lib/news.svelte';
  import Server from './pages/Server.svelte';
  import Features from './pages/Features.svelte';
  import Email from './pages/Email.svelte';
  import Branding from './pages/Branding.svelte';
  import People from './pages/People.svelte';
  import Registration from './pages/Registration.svelte';
  import Templates from './pages/Templates.svelte';
  import Notices from './pages/Notices.svelte';
  import Playing from './pages/Playing.svelte';
  import Libraries from './pages/Libraries.svelte';
  import Categories from './pages/Categories.svelte';
  import Metadata from './pages/Metadata.svelte';
  import Valuation from './pages/Valuation.svelte';
  import Apps from './pages/Apps.svelte';
  import Federation from './pages/Federation.svelte';

  const pages = {
    server: { label: 'Server', icon: icons.server, page: Server },
    features: { label: 'Features & limits', icon: icons.sliders, page: Features },
    email: { label: 'Email', icon: icons.mail, page: Email },
    branding: { label: 'Branding', icon: icons.palette, page: Branding },
    people: { label: 'People', icon: icons.people, page: People },
    registration: { label: 'Registration', icon: icons.mail, page: Registration },
    templates: { label: 'Templates', icon: icons.layers, page: Templates },
    notices: { label: 'Notices', icon: icons.bell, page: Notices },
    playing: { label: 'Now playing', icon: icons.play, page: Playing },
    libraries: { label: 'Libraries', icon: icons.folder, page: Libraries },
    categories: { label: 'Categories', icon: icons.grid, page: Categories },
    metadata: { label: 'Metadata', icon: icons.check, page: Metadata },
    valuation: { label: 'Valuation', icon: icons.scale, page: Valuation },
    apps: { label: 'Apps', icon: icons.key, page: Apps },
    federation: { label: 'Federation', icon: icons.link, page: Federation },
  };
  type Tab = keyof typeof pages;
  const group = (label: string, tabs: Tab[]) => ({ label, items: tabs.map((t) => ({ href: `#/${t}`, label: pages[t].label, icon: pages[t].icon })) });
  const nav: NavGroup[] = [
    group('Server', ['server', 'features', 'email', 'branding', 'federation']),
    group('People', ['people', 'registration', 'templates', 'notices', 'playing']),
    group('Library', ['libraries', 'categories', 'metadata', 'valuation', 'apps']),
  ];

  let who = $state<string | null>(null);
  let problem = $state('');
  let signedOut = $state(false);

  const tab = $derived<Tab>(route.tab in pages ? (route.tab as Tab) : 'server');
  const Page = $derived(pages[tab].page);

  api<{ name?: string; languages?: { tag: string; name: string }[] }>('GET', '/admin/api/session').then(
    (s) => {
      setLanguageNames(s.languages ?? []);
      who = s.name ? `Signed in as ${s.name}` : 'Signed in';
      watchNews();
    },
    (err) => (problem = message(err)),
  );

  // Each page its own tab title: tabs and history tell them apart, and a
  // screen reader hears the page change.
  $effect(() => {
    document.title = signedOut ? 'Signed out · Overfin control panel' : `${pages[tab].label} · Overfin control panel`;
  });

  // Signing in again comes back to the page left.
  let back = $state('/admin/');
  let again = $state<HTMLAnchorElement>();

  async function signOut() {
    if (!(await mayLeave())) return;
    leaveFreely();
    back = `/admin/${location.hash}`;
    await api('POST', '/admin/api/logout', {}).catch(() => {});
    signedOut = true;
  }

  // Signed out: the focus goes to the way back in, not to nowhere.
  $effect(() => {
    if (signedOut) again?.focus();
  });
</script>

{#if signedOut}
  <main class="single">
    <div class="center">
      <h1>Signed out</h1>
      <p class="muted">You left the control panel.</p>
      <p><a class="button" bind:this={again} href={`/admin/login?return=${encodeURIComponent(back)}`}>Sign in again</a></p>
    </div>
  </main>
{:else if problem}
  <main class="single"><Notice warn>{problem}</Notice></main>
{:else if who === null}
  <main class="single"><Loading /></main>
{:else}
  <Shell name="Overfin" subtitle="Control panel" logo="/admin/logo.svg" {nav} active={`#/${tab}`} {who} {signOut} wide={route.wide}>
    {#key tab}<Page />{/key}
  </Shell>
{/if}

<Dialogs />
<Toasts />

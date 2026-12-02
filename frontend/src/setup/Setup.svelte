<!-- Overfin's first-run setup wizard: one step per screen, each saved as
     it's done, with Back and Next. The steps come from the server: those
     with something to ask, in order. The server remembers the steps done:
     reloaded, the page shows them as saved. -->
<script lang="ts">
  import { tick } from 'svelte';
  import { Progress, Status, ThemeSwitch } from '@overfin/ui';

  interface Step {
    id: string;
    done: boolean;
    optional?: boolean;
  }

  const skippedNames: Record<string, string> = { tmdb: 'TMDB' };

  let setup = $state<{ steps: Step[]; languages?: { tag: string; name: string }[] }>({ steps: [] });
  let at = $state(0);
  let busy = $state(false);
  let skipped = $state<string[]>([]);
  let status = $state<{ text: string; kind: '' | 'error' }>({ text: '', kind: '' });
  let finished = $state(false);
  let section = $state<HTMLElement>();

  // The steps' fields and what they said once saved.
  let language = $state('');
  let tmdbToken = $state('');
  let email = $state('');
  let password = $state('');
  let panelUser = $state('');
  let panelPassword = $state('');
  let notes = $state<Record<string, string>>({});

  const step = $derived(setup.steps[at]);
  const locked = $derived(!!step?.done && step.id !== 'done');
  const nextLabel = $derived(!step ? 'Next' : step.id === 'done' ? 'Finish' : 'Next');

  async function load() {
    try {
      const res = await fetch('/admin/api/setup');
      if (res.ok) setup = await res.json();
    } catch {
      // Said below: Overfin didn't answer.
    }
    if (!setup.steps.length) {
      fail("Overfin didn't answer. Is it still running?");
      return;
    }
    if (setup.languages) language = guessLanguage(setup.languages);
    show(0);
  }

  // guessLanguage picks the browser's language among the choices: the
  // same tag, else the same language, else English (United States).
  function guessLanguage(choices: { tag: string }[]): string {
    const tags = choices.map((c) => c.tag);
    for (const want of navigator.languages || [navigator.language]) {
      if (tags.includes(want)) return want;
      const same = tags.find((t) => t.split('-')[0] === want.split('-')[0]);
      if (same) return same;
    }
    return 'en-US';
  }

  // show displays step i, and focuses its first field.
  async function show(i: number) {
    at = i;
    const s = setup.steps[i];
    // Done before a reload: kept as it is, Next moves on.
    if (s.done && s.id !== 'done' && !notes[s.id]) notes[s.id] = 'Saved earlier.';
    say('');
    await tick();
    const first = section?.querySelector<HTMLElement>('input:not([readonly]):not(:disabled), select:not(:disabled)');
    first?.focus();
  }

  function say(text: string, kind: '' | 'error' = '') {
    status = { text, kind };
  }

  function fail(text: string) {
    say(text, 'error');
  }

  // post sends a step's answer; it returns the answer, or
  // null once it said what's wrong.
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  async function post(id: string, fields: Record<string, unknown> = {}): Promise<any> {
    let res: Response;
    try {
      res = await fetch(`/admin/api/setup/${id}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(fields),
      });
    } catch {
      fail("Overfin didn't answer. Is it still running?");
      return null;
    }
    const body = res.status === 204 ? {} : await res.json().catch(() => ({}));
    if (res.ok) return body;
    if (res.status === 409 && body.step) {
      const i = setup.steps.findIndex((s) => s.id === body.step);
      if (i >= 0) show(i);
    }
    fail(body.error || `Something went wrong (${res.status}).`);
    return null;
  }

  // The steps' Next: what each saves. It returns true to move on, 'stay'
  // when its answer is worth reading first.
  const actions: Record<string, () => Promise<boolean | 'stay'>> = {
    language: async () => (await post('language', { language })) !== null,
    tmdb: async () => {
      if (!tmdbToken.trim()) {
        fail('Paste the token, or skip this step.');
        return false;
      }
      const ans = await post('tmdb', { token: tmdbToken });
      if (!ans) return false;
      tmdbToken = '';
      notes.tmdb = ans.summary;
      return 'stay';
    },
    panel: async () => {
      if ((await post('panel', { username: panelUser, password: panelPassword })) === null) return false;
      panelPassword = '';
      notes.panel = 'The control panel\'s login is made.';
      return true;
    },
    admin: async () => {
      if ((await post('admin', { email, password })) === null) return false;
      password = '';
      notes.admin = 'Your account is made.';
      return true;
    },
    done: async () => {
      if ((await post('finish')) === null) return false;
      finished = true;
      return false;
    },
  };

  async function next() {
    const s = step;
    if (busy) return;
    if (s.done && s.id !== 'done') {
      show(at + 1);
      return;
    }
    busy = true;
    say(s.id === 'done' ? 'Finishing…' : 'Checking…');
    try {
      const result = await actions[s.id]();
      if (result) {
        s.done = s.id !== 'done';
        skipped = skipped.filter((id) => id !== s.id);
        if (result === 'stay') {
          // Its answer is worth reading: Next moves on.
          show(at);
        } else {
          show(at + 1);
        }
      }
    } finally {
      busy = false;
    }
  }

  function skip() {
    if (busy) return;
    if (!skipped.includes(step.id)) skipped = [...skipped, step.id];
    show(at + 1);
  }

  // Enter in a field is Next.
  function enter(e: KeyboardEvent) {
    const el = e.target as HTMLInputElement;
    if (e.key === 'Enter' && el.tagName === 'INPUT' && el.type !== 'checkbox' && !el.readOnly) next();
  }

  load();
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<main class="single" onkeydown={enter}>
  <div class="brand"><img class="logo" src="/admin/logo.svg" alt="" /><div><h1>Overfin</h1><small>Setup</small></div><ThemeSwitch /></div>
  {#if setup.steps.length}
    <Progress value={Math.round((at / (setup.steps.length - 1)) * 100)} label="Setup" />
    <p class="hint">Step {at + 1} of {setup.steps.length}</p>
  {/if}

  {#if step}
    <section bind:this={section}>
      {#if step.id === 'language'}
        <div class="card-head"><div>
          <h2>Default language</h2>
          <p>Of the site, titles and emails, for new accounts and before anyone signs in. You can offer more languages later in the control panel, under Server: each account then picks its own.</p>
        </div></div>
        <div class="fields">
          <label class="field full"><span>Default language</span>
            <select bind:value={language} disabled={locked}>
              {#each setup.languages || [] as c (c.tag)}<option value={c.tag}>{c.name}</option>{/each}
            </select>
          </label>
        </div>
      {:else if step.id === 'tmdb'}
        <div class="card-head"><div>
          <h2>TMDB <span class="badge plain warn">Needed for now</span></h2>
          <p>TMDB is where Overfin gets titles' names, synopses, artwork and ratings, in your languages, and what to discover. It's free; you need a token of your own, once.</p>
        </div></div>
        <ol class="how">
          <li><a href="https://www.themoviedb.org/signup" target="_blank" rel="noopener">Create a TMDB account</a>, and confirm its email.</li>
          <li>In your account's <a href="https://www.themoviedb.org/settings/api" target="_blank" rel="noopener">Settings → API</a>, ask for API access: personal use is fine.</li>
          <li>Copy the <strong>API Read Access Token</strong> (the long one, not the API key), and paste it here.</li>
        </ol>
        <div class="fields">
          <label class="field full"><span>TMDB's token</span><input type="password" bind:value={tmdbToken} disabled={locked} autocomplete="off" spellcheck="false" /></label>
        </div>
        <p class="hint">For now, Overfin can't do without it: skipped, titles show with no name or picture, Home stays empty, and kids profiles see nothing. You can add a token later in the control panel (Server, TMDB).</p>
        {#if notes.tmdb}<p class="notice">{notes.tmdb}</p>{/if}
      {:else if step.id === 'panel'}
        <div class="card-head"><div>
          <h2>The control panel's login</h2>
          <p>What you sign in to this control panel with. It's its own login, apart from the site's accounts: it opens the control panel only, from your LAN or VPN.</p>
        </div></div>
        <div class="fields">
          <label class="field"><span>A username</span><input bind:value={panelUser} disabled={locked} autocomplete="username" spellcheck="false" /></label>
          <label class="field"><span>A password</span><input type="password" bind:value={panelPassword} disabled={locked} autocomplete="new-password" /><span class="hint">At least 10 characters, with a digit and a special character.</span></label>
        </div>
        {#if notes.panel}<p class="notice">{notes.panel}</p>{/if}
      {:else if step.id === 'admin'}
        <div class="card-head"><div>
          <h2>You, the first admin</h2>
          <p>The account you sign in with on the site, as its first admin.</p>
        </div></div>
        <div class="fields">
          <label class="field"><span>Your email</span><input type="email" bind:value={email} disabled={locked} autocomplete="username" spellcheck="false" /><span class="hint">You sign in with it.</span></label>
          <label class="field"><span>A password</span><input type="password" bind:value={password} disabled={locked} autocomplete="new-password" /><span class="hint">At least 10 characters, with a digit and a special character.</span></label>
        </div>
        {#if notes.admin}<p class="notice">{notes.admin}</p>{/if}
      {:else if step.id === 'done'}
        <div class="card-head"><div>
          <h2>{finished ? 'Done' : 'Ready'}</h2>
          <p>{finished ? 'Overfin is set up.' : 'Everything is in place. Finish, and Overfin starts.'}</p>
        </div></div>
        {#if skipped.length}
          <ul class="hint">
            {#each skipped as id (id)}
              <li>{id === 'tmdb' ? 'TMDB: skipped. The site can\'t be used until you add a token in the control panel (Server, TMDB).' : `${skippedNames[id]}: skipped, you can set it up later in the control panel.`}</li>
            {/each}
          </ul>
        {/if}
        {#if finished}
          <p>Overfin is starting. In a few seconds, <a href="/admin/">reload this page</a> to sign in to the control panel.</p>
        {/if}
      {/if}
    </section>
  {/if}

  {#if !finished}
    <div class="wizard-foot">
      {#if at > 0}<button type="button" disabled={busy} onclick={() => { if (!busy && at > 0) show(at - 1); }}>Back</button>{/if}
      <Status text={status.text} kind={status.kind} />
      {#if step?.optional && !step.done}<button type="button" disabled={busy} onclick={skip}>Skip for now</button>{/if}
      <button type="button" class="primary" disabled={busy || !step} onclick={next}>{nextLabel}</button>
    </div>
  {/if}
</main>

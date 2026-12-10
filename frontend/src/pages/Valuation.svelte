<!-- Valuation: how much each criterion counts in the titles' values, with
     the most and least valuable titles updated as the sliders move. -->
<script lang="ts">
  import { PageHead, Card, Setting, Status, Busy, Notice, Loading, ask, toast } from '@overfin/ui';
  import { api } from '../lib/api';
  import { message, plural } from '../lib/format';
  import { route, unsaved } from '../lib/router.svelte';
  import { reveal } from '../lib/detail';
  import type { Valuation, Valued } from '../lib/types-library';
  import MeasuresCard from '../parts/library/MeasuresCard.svelte';

  route.wide = true;

  const criteria: Record<string, [string, string]> = {
    watchTime: ['Watch time', 'How much it\'s watched, in full views: two people watching half count as one watching all. One account counts for its latest three views at most, and a view counts half as much after a year.'],
    audience: ['Audience', 'How many accounts watched at least half of it, counted as for watch time.'],
    followed: ['Followed', 'For series: people who keep watching one.'],
    favorites: ['Favorites', 'How many accounts marked it a favorite.'],
    watchlist: ['Watchlist', 'How many accounts keep it to watch later.'],
    requested: ['Wished', 'How many accounts wished for it; kept a while once it arrives, until they watched it.'],
    tastes: ['Tastes', 'How well it fits what people here like: what they watch (genres, series or films), and what they said when asked. What someone watches counts more and more over what they said.'],
    rating: ['Rating', 'IMDb\'s rating when IMDb\'s data is on and it has the title, TMDB\'s otherwise, compared with titles of the same kind: films with films, series with series. One from a few votes counts for little.'],
    newRelease: ['New release', 'How recent the film or the series is: its release, or its latest season\'s first air date.'],
    recentlyAdded: ['Recently added', 'How recently it arrived here (a series: its latest episode), for about two months: what just came isn\'t the least valuable for not being watched yet.'],
    popularity: ['Popularity', 'TMDB\'s popularity: how much people look it up these days.'],
  };
  const criterionName = (c: string) => (criteria[c] || [c])[0];
  const valuedName = (t: Valued) => {
    const name = t.name || 'Untitled';
    return /_s\d+$/.test(t.id) ? `${name} · ${t.season ? `Season ${t.season}` : 'Specials'}` : name;
  };

  let data = $state<Valuation | null>(null);
  let problem = $state('');
  let weights = $state<Record<string, number>>({});
  let saved = $state<Record<string, number>>({});
  let askTastes = $state(false);
  let imdb = $state<Valuation['imdb']>();
  let status = $state<{ text: string; kind: '' | 'ok' | 'error' }>({ text: '', kind: '' });
  let search = $state('');
  let most = $state<Valued[] | null>(null);
  let least = $state<Valued[] | null>(null);
  let found = $state<Valued[] | null>(null);
  let selected = $state('');
  let detail = $state<HTMLElement>();
  function pick(id: string) {
    selected = id;
    reveal(detail);
  }

  const changed = $derived(!!data && data.criteria.some((c) => weights[c.name] !== saved[c.name]));
  // Leaving with sliders moved and not saved asks first.
  $effect(() => unsaved(() => changed));
  const current = $derived([...(most || []), ...(least || []), ...(found || [])].find((t) => t.id === selected));

  api<Valuation>('GET', '/admin/api/valuation').then(
    (d) => {
      data = d;
      weights = Object.fromEntries(d.criteria.map((c) => [c.name, c.weight]));
      saved = { ...weights };
      askTastes = d.askTastes;
      imdb = d.imdb;
      preview();
    },
    (err) => (problem = message(err)),
  );

  let timer: ReturnType<typeof setTimeout> | undefined;
  let asked = 0;
  // preview asks for the values with the sliders as they are, a moment
  // after they stop; an answer older than the last asked is dropped.
  function preview() {
    clearTimeout(timer);
    timer = setTimeout(async () => {
      const n = ++asked;
      let res: { most: Valued[]; least: Valued[]; found: Valued[] };
      try {
        res = await api('POST', '/admin/api/valuation/preview', { weights, query: search.trim() });
      } catch (err) {
        toast(message(err), true);
        return;
      }
      if (n !== asked) return; // a newer one is on its way
      most = res.most;
      least = res.least;
      found = res.found;
    }, 150);
  }
  $effect(() => () => clearTimeout(timer));

  function slid(name: string, value: number) {
    weights[name] = value;
    status = { text: changed ? 'Not saved yet.' : '', kind: '' };
    preview();
  }

  // What's saved is what was sent: a slider moved meanwhile stays unsaved.
  async function save() {
    const sent = { ...weights };
    await api('PUT', '/admin/api/valuation', { weights: sent });
    saved = sent;
    status = changed ? { text: 'Not saved yet.', kind: '' } : { text: 'Saved.', kind: 'ok' };
  }

  async function reset() {
    if (!(await ask('Put every weight back to its default? The weights saved now are lost.', { yes: 'Reset', danger: true }))) return;
    const res = await api<Valuation>('PUT', '/admin/api/valuation', { reset: true });
    for (const c of data!.criteria) {
      const w = res.criteria.find((x) => x.name === c.name)!.weight;
      weights[c.name] = w;
      saved[c.name] = w;
    }
    status = { text: 'Back to the defaults.', kind: 'ok' };
    preview();
  }

  // What IMDb's data is doing, under its switch.
  const imdbState = $derived.by(() => {
    if (!imdb?.on) return '';
    if (imdb.working) return 'Downloading IMDb\'s data: a few minutes.';
    if (imdb.problem) return `The last download failed: ${imdb.problem}. Overfin tries again in a few hours.`;
    if (imdb.built) return `${imdb.titles.toLocaleString()} titles, downloaded ${new Date(imdb.built).toLocaleString()}.`;
    return 'Downloading soon.';
  });

  // While it downloads, or until the first file is there, asked again
  // every 10 s.
  $effect(() => {
    if (!imdb?.on || (imdb.built && !imdb.working)) return;
    const timer = setInterval(async () => {
      try {
        imdb = (await api<Valuation>('GET', '/admin/api/valuation', undefined, true)).imdb;
      } catch {
        // asked again next time
      }
    }, 10_000);
    return () => clearInterval(timer);
  });

  async function setIMDb() {
    try {
      const res = await api<Valuation>('PUT', '/admin/api/valuation', { imdb: imdb!.on });
      imdb = res.imdb;
      toast(imdb?.on ? 'IMDb\'s data will be downloaded in a moment.' : 'IMDb\'s data is removed; TMDB\'s ratings count again.');
      preview();
    } catch (err) {
      imdb!.on = !imdb!.on;
      toast(message(err), true);
    }
  }

  async function setAsk() {
    try {
      await api('PUT', '/admin/api/valuation', { askTastes });
      toast(askTastes ? 'People will be asked what they like.' : 'People won\'t be asked any more; what they watch still counts.');
      preview();
    } catch (err) {
      askTastes = !askTastes;
      toast(message(err), true);
    }
  }
</script>

{#snippet list(title: string, rows: Valued[] | null, empty: string)}
  <div class="table-wrap">
    <table>
      <thead><tr><th>{title}</th><th>Value</th></tr></thead>
      <tbody>
        {#each rows || [] as t (t.id)}
          <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
          <tr data-id={t.id} class:selected={t.id === selected} onclick={() => pick(t.id)}>
            <td><button type="button" class="pick name" aria-pressed={t.id === selected} onclick={(e) => { e.stopPropagation(); pick(t.id); }}>{valuedName(t)}</button>{#if !t.inLibrary}<div class="hint">Not in the libraries</div>{/if}</td>
            <td class="num">{t.score.toFixed(1)}</td>
          </tr>
        {:else}
          {#if rows}<tr><td colspan="2" class="empty">{empty}</td></tr>{/if}
        {/each}
      </tbody>
    </table>
  </div>
{/snippet}

<PageHead title="Valuation" description="How much each film and each series is worth to the people here, from 0 to 100 (a series' seasons are only ordered within it): what they watch, mark, keep for later and ask for, and what TMDB (or IMDb) says of it. Values never depend on files or their size, and say nothing of who did what. Apps you give a key, like Overtide, read them." />

<MeasuresCard />

{#if problem}
  <Notice warn>{problem}</Notice>
{:else if !data}
  <Loading />
{:else}
  <div class="split">
    <div>
      <Card title="Criteria" description={`From 0 (left out) to ${data.max} (counts the most). ${plural(data.accounts, 'account')} used in the last six months count${data.accounts === 1 ? 's' : ''}; ${data.titles === 1 ? '1 film or series is' : `${data.titles} films and series are`} valued.`}>
        <div>
          {#each data.criteria as c (c.name)}
            <Setting label={criterionName(c.name)} hint={(criteria[c.name] || [])[1] || ''}>
              {#snippet children(ids)}
                <div class="weight">
                  <input type="range" min="0" max={String(data!.max)} step="1" value={weights[c.name]} aria-labelledby={ids.label} aria-describedby={ids.hint}
                    oninput={(e) => slid(c.name, Number(e.currentTarget.value))} />
                  <output>{weights[c.name]}</output>
                </div>
              {/snippet}
            </Setting>
          {/each}
          {#if imdb}
            <Setting label="Ratings from IMDb" hint={'IMDb\'s ratings count instead of TMDB\'s: from far more votes, and for each season, from its episodes. Overfin downloads IMDb\'s free datasets once a day (about 300 MB, kept as a 135 MB file), and asks TMDB once for each episode\'s IMDb ID. IMDb allows its datasets for personal and non-commercial use only.'}>
              {#snippet children(ids)}<input type="checkbox" bind:checked={imdb!.on} onchange={setIMDb} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
            </Setting>
            {#if imdbState}<p class="hint">{imdbState}</p>{/if}
          {/if}
          <Setting label="Ask people what they like" hint={'When they set up their account, and on their account page: series or films, genres, kids\' content. Off, Tastes come from what they watch alone.'}>
            {#snippet children(ids)}<input type="checkbox" bind:checked={askTastes} onchange={setAsk} aria-labelledby={ids.label} aria-describedby={ids.hint} />{/snippet}
          </Setting>
        </div>
        {#snippet foot()}
          <Status text={status.text} kind={status.kind} />
          <Busy action={reset}>Reset to defaults</Busy>
          <Busy kind="primary" disabled={!changed} action={save}>Save</Busy>
        {/snippet}
      </Card>
      <div class="columns">
        <section><h2>Most valuable</h2>{@render list('In the libraries', most, 'No titles in the libraries yet.')}</section>
        <section><h2>Least valuable</h2>{@render list('In the libraries', least, 'No titles in the libraries yet.')}</section>
      </div>
      <section>
        <div class="toolbar"><input type="search" placeholder="Find a title" aria-label="Find a title" bind:value={search} oninput={preview} /></div>
        {@render list('Title', found, search.trim() ? 'Nothing matches.' : 'Search any title, in the libraries or not.')}
      </section>
    </div>
    <aside class="detail" aria-label="Why this value" bind:this={detail}>
      {#if current}
        {@const t = current}
        <div class="detail-head"><div>
          <h2>{valuedName(t)}</h2>
          <div class="hint">{t.inLibrary ? 'In the libraries' : 'Not in the libraries'}</div>
        </div></div>
        <p><strong>Value {t.score.toFixed(1)}</strong> out of 100.</p>
        <p class="hint">Each criterion ranks the title among all the others, from 0 (no sign of it, or the lowest) to 100 (the highest); the value is their average, weighted by the sliders. What people do (watching, favorites, lists, requests, tastes) counts in the value but isn't shown title by title.</p>
        <div class="table-wrap">
          <table>
            <thead><tr><th>Criterion</th><th>Rank</th><th>Weight</th></tr></thead>
            <tbody>
              {#each data.criteria.filter((c) => c.name in t.parts) as c (c.name)}
                <tr>
                  <td>{criterionName(c.name)}</td>
                  <td class="num">{t.parts[c.name] > 0 ? `${Math.round(t.parts[c.name] * 100)} / 100` : 'none'}</td>
                  <td class="num">{#if weights[c.name]}× {weights[c.name]}{:else}<span class="hint">left out</span>{/if}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
        {#if data.accounts < 10}
          <p class="hint">With {data.accounts} account{data.accounts === 1 ? '' : 's'} counted, what people do is pulled toward the middle, so one person's habits don't decide.</p>
        {/if}
      {:else}
        <div class="placeholder">Select a title to see why it has its value.</div>
      {/if}
    </aside>
  </div>
{/if}

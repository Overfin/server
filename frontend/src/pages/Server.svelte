<!-- Server: what Overfin connects to, and how; connections tested before
     they're saved.
     A part that changes the others reloads the whole page. -->
<script lang="ts">
  import { PageHead, Loading } from '@overfin/ui';
  import { api } from '../lib/api';
  import type { Catalog, Languages, Marks, Previews, Ratings, Transcoding } from '../lib/types-server';
  import TranscodingCard from '../parts/server/TranscodingCard.svelte';
  import PreviewsCard from '../parts/server/PreviewsCard.svelte';
  import CatalogCard from '../parts/server/CatalogCard.svelte';
  import LanguagesCard from '../parts/server/LanguagesCard.svelte';
  import TmdbCard from '../parts/server/TmdbCard.svelte';
  import GenresCard from '../parts/server/GenresCard.svelte';
  import MarksCard from '../parts/server/MarksCard.svelte';

  interface Data {
    transcoding: Transcoding | null;
    previews: Previews | null;
    catalog: Catalog | null;
    ratings: Ratings | null;
    languages: Languages | null;
    marks: Marks | null;
  }

  let data = $state<Data | null>(null);
  // A load makes again the cards whose settings changed, from what the
  // server says now; the others stay as they are, with what's being typed
  // in them.
  const k = (v: unknown) => JSON.stringify(v);

  const get = <T,>(path: string) => api<T>('GET', path).catch(() => null);

  async function load() {
    const [transcoding, previews, marks, catalog, ratings, languages] = await Promise.all([
      get<Transcoding>('/admin/api/transcoding'),
      get<Previews>('/admin/api/previews'),
      get<Marks>('/admin/api/marks'),
      get<Catalog>('/admin/api/catalog'),
      get<Ratings>('/admin/api/ratings'),
      get<Languages>('/admin/api/languages'),
    ]);
    data = { transcoding, previews, marks, catalog, ratings, languages };
  }

  const reload = () => void load();

  load();
</script>

<PageHead title="Server" description="What Overfin connects to, and how. Connections are tested before they're saved; every change applies at once." />

{#if !data}
  <Loading />
{:else}
  <div class="cards">
    {#if data.transcoding}{#key k(data.transcoding)}<TranscodingCard t={data.transcoding} />{/key}{/if}
    {#if data.previews}{#key k(data.previews)}<PreviewsCard pv={data.previews} {reload} />{/key}{/if}
    {#if data.marks}{#key k(data.marks)}<MarksCard mk={data.marks} {reload} />{/key}{/if}
    {#if data.catalog}{#key k(data.catalog)}<CatalogCard c={data.catalog} />{/key}{/if}
    {#if data.languages}{#key k(data.languages)}<LanguagesCard l={data.languages} {reload} />{/key}{/if}
    {#if data.ratings}{#key k(data.ratings)}<TmdbCard rt={data.ratings} {reload} />{/key}{/if}
    {#if data.ratings?.source}{#key k(data.ratings)}<GenresCard />{/key}{/if}
  </div>
{/if}

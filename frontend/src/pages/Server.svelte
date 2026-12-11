<!-- Server: what Overfin connects to, and how; connections tested before
     they're saved.
     A part that changes the others reloads the whole page. -->
<script lang="ts">
  import { PageHead, Loading } from '@overfin/ui';
  import type { Catalog, Languages, Marks, Previews, Ratings, Transcoding } from '../lib/types-server';
  import TranscodingCard from '../parts/server/TranscodingCard.svelte';
  import PreviewsCard from '../parts/server/PreviewsCard.svelte';
  import CatalogCard from '../parts/server/CatalogCard.svelte';
  import LanguagesCard from '../parts/server/LanguagesCard.svelte';
  import TmdbCard from '../parts/server/TmdbCard.svelte';
  import GenresCard from '../parts/server/GenresCard.svelte';
  import MarksCard from '../parts/server/MarksCard.svelte';
  import UnreadCard from '../parts/server/Unread.svelte';
  import { read, Unread } from '../lib/unread';

  // null: a part this server doesn't have.
  interface Data {
    transcoding: Transcoding | Unread | null;
    previews: Previews | Unread | null;
    catalog: Catalog | Unread | null;
    ratings: Ratings | Unread | null;
    languages: Languages | Unread | null;
    marks: Marks | Unread | null;
  }

  let data = $state<Data | null>(null);
  // A load makes again the cards whose settings changed, from what the
  // server says now; the others stay as they are, with what's being typed
  // in them.
  const k = (v: unknown) => JSON.stringify(v);

  async function load() {
    const [transcoding, previews, marks, catalog, ratings, languages] = await Promise.all([
      read<Transcoding>('/admin/api/transcoding'),
      read<Previews>('/admin/api/previews'),
      read<Marks>('/admin/api/marks'),
      read<Catalog>('/admin/api/catalog'),
      read<Ratings>('/admin/api/ratings'),
      read<Languages>('/admin/api/languages'),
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
    {#if data.transcoding instanceof Unread}<UnreadCard title="Transcoding" error={data.transcoding.error} />
    {:else if data.transcoding}{#key k(data.transcoding)}<TranscodingCard t={data.transcoding} />{/key}{/if}
    {#if data.previews instanceof Unread}<UnreadCard title="Seek-bar previews" error={data.previews.error} />
    {:else if data.previews}{#key k(data.previews)}<PreviewsCard pv={data.previews} {reload} />{/key}{/if}
    {#if data.marks instanceof Unread}<UnreadCard title="Intros and credits" error={data.marks.error} />
    {:else if data.marks}{#key k(data.marks)}<MarksCard mk={data.marks} {reload} />{/key}{/if}
    {#if data.catalog instanceof Unread}<UnreadCard title="Library index" error={data.catalog.error} />
    {:else if data.catalog}{#key k(data.catalog)}<CatalogCard c={data.catalog} />{/key}{/if}
    {#if data.languages instanceof Unread}<UnreadCard title="Languages" error={data.languages.error} />
    {:else if data.languages}{#key k(data.languages)}<LanguagesCard l={data.languages} {reload} />{/key}{/if}
    {#if data.ratings instanceof Unread}<UnreadCard title="TMDB" error={data.ratings.error} />
    {:else if data.ratings}{#key k(data.ratings)}<TmdbCard rt={data.ratings} {reload} />{/key}
      {#if data.ratings.source}{#key k(data.ratings)}<GenresCard />{/key}{/if}
    {/if}
  </div>
{/if}

<!-- Email: the server Overfin sends its emails through, and the emails
     themselves. A change to the server reloads the whole page. -->
<script lang="ts">
  import { PageHead, Loading } from '@overfin/ui';
  import { api } from '../lib/api';
  import type { Mail, MailTemplates } from '../lib/types-server';
  import MailCard from '../parts/server/MailCard.svelte';
  import EmailsCard from '../parts/server/EmailsCard.svelte';
  import InFile from '../parts/server/InFile.svelte';

  interface Data {
    mail: Mail | null;
    templates: MailTemplates | null;
  }

  let data = $state<Data | null>(null);
  // Each load makes the cards again, from what the server says now.
  let version = $state(0);

  const get = <T,>(path: string) => api<T>('GET', path).catch(() => null);

  async function load() {
    const [mail, templates] = await Promise.all([
      get<Mail>('/admin/api/mail'),
      get<MailTemplates>('/admin/api/mail/templates'),
    ]);
    data = { mail, templates };
    version++;
  }

  const reload = () => void load();

  load();
</script>

<PageHead title="Email" description="The server Overfin sends its emails through, and the emails it sends." />

{#if !data}
  <Loading />
{:else}
  {#key version}
    <div class="cards">
      {#if data.mail}
        {#if data.mail.inFile}
          <InFile title="Email" text={`${data.mail.host}:${data.mail.port}, from ${data.mail.from}`} />
        {:else}
          <MailCard m={data.mail} {reload} />
        {/if}
      {/if}
      {#if data.templates}<EmailsCard t={data.templates} m={data.mail} />{/if}
    </div>
  {/key}
{/if}

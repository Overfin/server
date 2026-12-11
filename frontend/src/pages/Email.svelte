<!-- Email: the server Overfin sends its emails through, and the emails
     themselves. A load makes again only the card whose settings changed;
     the emails follow the server as it is now. -->
<script lang="ts">
  import { PageHead, Loading } from '@overfin/ui';
  import type { Mail, MailTemplates } from '../lib/types-server';
  import MailCard from '../parts/server/MailCard.svelte';
  import EmailsCard from '../parts/server/EmailsCard.svelte';
  import InFile from '../parts/server/InFile.svelte';
  import UnreadCard from '../parts/server/Unread.svelte';
  import { read, Unread } from '../lib/unread';

  // null: no email here.
  interface Data {
    mail: Mail | Unread | null;
    templates: MailTemplates | Unread | null;
  }

  let data = $state<Data | null>(null);
  const k = (v: unknown) => JSON.stringify(v);
  const server = $derived(data?.mail instanceof Unread ? null : (data?.mail ?? null));

  async function load() {
    const [mail, templates] = await Promise.all([
      read<Mail>('/admin/api/mail'),
      read<MailTemplates>('/admin/api/mail/templates'),
    ]);
    data = { mail, templates };
  }

  const reload = () => void load();

  load();
</script>

<PageHead title="Email" description="The server Overfin sends its emails through, and the emails it sends." />

{#if !data}
  <Loading />
{:else}
  <div class="cards">
    {#if data.mail instanceof Unread}
      <UnreadCard title="Email" error={data.mail.error} />
    {:else if data.mail}
      {#key k(data.mail)}
        {#if data.mail.inFile}
          <InFile title="Email" text={`${data.mail.host}:${data.mail.port}, from ${data.mail.from}`} />
        {:else}
          <MailCard m={data.mail} {reload} />
        {/if}
      {/key}
    {/if}
    {#if data.templates instanceof Unread}
      <UnreadCard title="Emails" error={data.templates.error} />
    {:else if data.templates}
      {#key k(data.templates)}<EmailsCard t={data.templates} m={server} />{/key}
    {/if}
  </div>
{/if}

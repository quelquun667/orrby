<script lang="ts">
	import CalendarSyncIcon from '@lucide/svelte/icons/calendar-sync';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import { toast } from 'svelte-sonner';
	import { addressHost, isHttp, serverAddress } from '#lib/admin/address.ts';
	import { copyText } from '#lib/clipboard.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * #68: how to see one's calendar and reminders on a phone or a computer,
	 * next to the tokens it needs. Shown when the CalDAV component runs and
	 * at least one of Calendar and Reminders does. The address is the
	 * addon's routes (internal/addons/caldav).
	 */
	/** Orrby's address in effect (Administration > Security), else the page's own. */
	const origin = $derived(serverAddress(session, location));
	const address = $derived(`${origin}/api/v1/addons/caldav/`);
	const running = (id: string) => session.addons.some((a) => a.id === id && a.state === 'added');
	const shown = $derived(running('caldav') && (running('calendar') || running('reminders')));
	const username = $derived(session.user?.username ?? '');

	async function copy() {
		if (await copyText(address)) toast.success(m.account_sync_copied());
		else toast.error(m.account_sync_copy_failed());
	}
</script>

{#if shown}
	<section
		aria-labelledby="calendar-sync-title"
		class="mt-6 rounded-xl border border-border-strong bg-card p-4 md:p-5"
		data-slot="calendar-sync"
	>
		<div class="flex items-start gap-3">
			<CalendarSyncIcon
				class="mt-0.5 size-5 shrink-0 text-muted-foreground"
				aria-hidden="true"
			/>
			<div class="min-w-0">
				<h2 id="calendar-sync-title" class="font-semibold">{m.account_sync_title()}</h2>
				<p class="text-muted-foreground">{m.account_sync_intro()}</p>
			</div>
		</div>
		<dl class="mt-4 grid gap-2 text-sm md:grid-cols-[auto_1fr] md:gap-x-4">
			<dt class="text-muted-foreground">{m.account_sync_address()}</dt>
			<dd class="flex min-w-0 items-center gap-2">
				<code class="rounded min-w-0 bg-muted px-2 py-1 break-all">{address}</code>
				<Button type="button" variant="secondary" size="sm" onclick={copy}>
					<CopyIcon aria-hidden="true" />{m.account_sync_copy()}
				</Button>
			</dd>
			<dt class="text-muted-foreground">{m.account_sync_username()}</dt>
			<dd><code class="rounded bg-muted px-2 py-1">{username}</code></dd>
			<dt class="text-muted-foreground">{m.account_sync_password()}</dt>
			<dd>
				{m.account_sync_password_value()}
				<a href="#tokens-title" class="ms-1 text-primary underline">
					{m.account_sync_tokens_link()}
				</a>
			</dd>
		</dl>
		<h3 class="mt-4 text-sm font-semibold text-muted-foreground">
			{m.account_sync_devices()}
		</h3>
		<ul class="mt-2 space-y-2 text-sm">
			<li>{m.account_sync_apple({ host: addressHost(origin) })}</li>
			<li>{m.account_sync_android({ host: addressHost(origin) })}</li>
			<li>{m.account_sync_thunderbird()}</li>
			<li>{m.account_sync_other({ address })}</li>
		</ul>
		<p class="mt-4 text-sm text-muted-foreground">{m.account_sync_readonly_note()}</p>
		{#if isHttp(origin)}
			<p class="mt-1 text-sm text-muted-foreground">{m.account_sync_https_note()}</p>
		{/if}
	</section>
{/if}

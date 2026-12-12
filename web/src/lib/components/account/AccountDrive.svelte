<script lang="ts">
	import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import { toast } from 'svelte-sonner';
	import { serverAddress } from '#lib/admin/address.ts';
	import { copyText } from '#lib/clipboard.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * #279: where to mount Orrby as a drive, next to the tokens it needs.
	 * Shown when the WebDAV component is added and works. The address is
	 * the addon's routes (internal/addons/webdav, Prefix).
	 */
	/** Orrby's address in effect (Administration > Security), else the page's own. */
	const origin = $derived(serverAddress(session, location));
	const address = $derived(`${origin}/api/v1/addons/webdav/`);
	const shown = $derived(session.addons.some((a) => a.id === 'webdav' && a.state === 'added'));
	const username = $derived(session.user?.username ?? '');

	async function copy() {
		if (await copyText(address)) toast.success(m.account_drive_copied());
		else toast.error(m.account_drive_copy_failed());
	}
</script>

{#if shown}
	<section
		aria-labelledby="drive-title"
		class="mt-6 rounded-xl border border-border-strong bg-card p-4 md:p-5"
	>
		<div class="flex items-start gap-3">
			<HardDriveIcon
				class="mt-0.5 size-5 shrink-0 text-muted-foreground"
				aria-hidden="true"
			/>
			<div class="min-w-0">
				<h2 id="drive-title" class="font-semibold">{m.account_drive_title()}</h2>
				<p class="text-muted-foreground">{m.account_drive_intro()}</p>
			</div>
		</div>
		<dl class="mt-4 grid gap-2 text-sm md:grid-cols-[auto_1fr] md:gap-x-4">
			<dt class="text-muted-foreground">{m.account_drive_address()}</dt>
			<dd class="flex min-w-0 items-center gap-2">
				<code class="rounded min-w-0 bg-muted px-2 py-1 break-all">{address}</code>
				<Button type="button" variant="secondary" size="sm" onclick={copy}>
					<CopyIcon aria-hidden="true" />{m.account_drive_copy()}
				</Button>
			</dd>
			<dt class="text-muted-foreground">{m.account_drive_username()}</dt>
			<dd><code class="rounded bg-muted px-2 py-1">{username}</code></dd>
			<dt class="text-muted-foreground">{m.account_drive_password()}</dt>
			<dd>{m.account_drive_password_value()}</dd>
		</dl>
		<ul class="mt-4 space-y-2 text-sm">
			<li>{m.account_drive_windows()}</li>
			<li>{m.account_drive_macos()}</li>
			<li>{m.account_drive_linux()}</li>
		</ul>
		<p class="mt-3 text-sm text-muted-foreground">{m.account_drive_notes()}</p>
	</section>
{/if}

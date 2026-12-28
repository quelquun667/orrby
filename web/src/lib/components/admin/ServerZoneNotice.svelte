<script lang="ts">
	import { resolve } from '$app/paths';
	import type { ZoneNotice } from '#lib/admin/serverzone.ts';
	import { zonePhrase as phrase } from '#lib/admin/serverzone-phrase.ts';
	import { buttonVariants, Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * "The server is at UTC, your browser at Paris time" (1.15, #168), with a
	 * button to take the browser's zone. It never changes anything: on the
	 * Backup page the button leads to the section with that choice made and not
	 * saved (`link`); in the section it makes the choice (`onuse`), or keeps the
	 * current time (`onkeep`: also a choice, which only ends the notice), and
	 * waits for "Save" like any other.
	 */
	let {
		notice,
		link = false,
		chosen = false,
		onuse,
		onkeep
	}: {
		notice: ZoneNotice;
		/** On the Backup page: the button is a link to the section. */
		link?: boolean;
		/** In the section: the choice is made (the browser's zone, or keeping the current time), not saved yet. */
		chosen?: boolean;
		onuse?: () => void;
		/** In the section: "keep the current time". */
		onkeep?: () => void;
	} = $props();
</script>

<div
	role="status"
	class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong bg-primary-soft p-3 text-sm"
	data-server-zone-notice
>
	<p class="min-w-0 flex-1">
		{m.serverzone_notice({ server: phrase(notice.server), browser: phrase(notice.browser) })}
	</p>
	{#if link}
		{#if notice.usable}
			<a
				href="{resolve('/(app)/admin/about')}?use={encodeURIComponent(
					notice.browser
				)}#server-time"
				class={buttonVariants({ variant: 'secondary', size: 'sm' })}
				data-server-zone-use
			>
				{m.serverzone_notice_use({ zone: phrase(notice.browser) })}
			</a>
		{/if}
	{:else if chosen}
		<span class="text-muted-foreground" data-server-zone-chosen>
			{m.serverzone_notice_chosen()}
		</span>
	{:else}
		<div class="flex flex-wrap gap-2">
			{#if notice.usable}
				<Button
					type="button"
					variant="secondary"
					size="sm"
					onclick={onuse}
					data-server-zone-use
				>
					{m.serverzone_notice_use({ zone: phrase(notice.browser) })}
				</Button>
			{/if}
			<Button
				type="button"
				variant="secondary"
				size="sm"
				onclick={onkeep}
				data-server-zone-keep
			>
				{m.serverzone_notice_keep()}
			</Button>
		</div>
	{/if}
</div>

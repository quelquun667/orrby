<script lang="ts">
	import { resolve } from '$app/paths';
	import { cityOf, startsWithVowel, type ZoneNotice } from '#lib/admin/serverzone.ts';
	import { buttonVariants, Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * "The server is at UTC, your browser at Paris time" (1.15, #168), with a
	 * button to take the browser's zone. It never changes anything: on the
	 * Backup page the button leads to the section with that choice made and not
	 * saved (`link`); in the section it makes the choice (`onuse`) and waits for
	 * "Save" like any other.
	 */
	let {
		notice,
		link = false,
		chosen = false,
		onuse
	}: {
		notice: ZoneNotice;
		/** On the Backup page: the button is a link to the section. */
		link?: boolean;
		/** In the section: the browser's zone is already the choice, not saved yet. */
		chosen?: boolean;
		onuse?: () => void;
	} = $props();

	/** "UTC" and a label ("CET (UTC+01:00)") as they are; "Europe/Paris" as "de Paris" (French) or "Paris". */
	function phrase(text: string): string {
		if (!text.includes('/')) return text;
		const city = cityOf(text);
		return startsWithVowel(city)
			? m.serverzone_phrase_vowel({ city })
			: m.serverzone_phrase_city({ city });
	}
</script>

<div
	role="status"
	class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong bg-primary-soft p-3 text-sm"
	data-server-zone-notice
>
	<p class="min-w-0 flex-1">
		{m.serverzone_notice({ server: phrase(notice.server), browser: phrase(notice.browser) })}
	</p>
	{#if notice.usable}
		{#if link}
			<a
				href="{resolve('/(app)/admin/about')}?use={encodeURIComponent(
					notice.browser
				)}#server-time"
				class={buttonVariants({ variant: 'secondary', size: 'sm' })}
				data-server-zone-use
			>
				{m.serverzone_notice_use({ zone: notice.browser })}
			</a>
		{:else if chosen}
			<span class="text-muted-foreground" data-server-zone-chosen>
				{m.serverzone_notice_chosen()}
			</span>
		{:else}
			<Button
				type="button"
				variant="secondary"
				size="sm"
				onclick={onuse}
				data-server-zone-use
			>
				{m.serverzone_notice_use({ zone: notice.browser })}
			</Button>
		{/if}
	{/if}
</div>

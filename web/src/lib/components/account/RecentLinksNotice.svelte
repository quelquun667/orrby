<script lang="ts">
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { resolve } from '$app/paths';
	import type { ShareLink } from '#lib/api/types.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { stateLabel } from '#lib/sharing/messages.ts';

	/*
	 * Shown right after a change of one's own password (owner's decision,
	 * 2026-12-02): the change leaves the share links working, so the links
	 * this account created in the last 30 days are listed, each one leading
	 * to its row on the Shared page, where it is turned off. Nothing when
	 * there is none; when the list cannot be read, or is longer than what is
	 * read, the way to Shared.
	 */
	let {
		links,
		failed = false,
		more = false
	}: { links: ShareLink[]; failed?: boolean; more?: boolean } = $props();

	const locale = getLocale();
	const shared = resolve('/(app)/shared');
	const itemName = (link: ShareLink) => link.item?.name ?? m.shared_item_gone();
</script>

{#if failed || more || links.length > 0}
	<div
		role="status"
		class="flex items-start gap-3 rounded-lg border border-warning/40 bg-warning-soft px-4 py-3 text-sm"
		data-recent-links
	>
		<TriangleAlertIcon class="mt-0.5 size-5 shrink-0 text-warning" aria-hidden="true" />
		<div class="min-w-0 flex-1">
			<h3 class="font-semibold">{m.account_links_title()}</h3>
			{#if failed}
				<p>{m.account_links_failed()}</p>
				<a
					href={shared}
					class="font-semibold text-primary-ink underline underline-offset-2"
				>
					{m.account_links_open()}
				</a>
			{:else}
				<p>{m.account_links_text()}</p>
				<ul class="mt-2 flex flex-col gap-2">
					{#each links as link (link.id)}
						<li class="flex flex-col">
							<a
								href="{shared}#link-{link.id}"
								aria-label={m.account_links_manage({ name: itemName(link) })}
								class="w-fit font-semibold break-all text-primary-ink underline underline-offset-2"
							>
								{itemName(link)}
							</a>
							<span class="text-muted-foreground">
								{m.account_links_created({
									date: formatExactDate(new Date(link.createdAt), locale)
								})} · {stateLabel(link.state)}
							</span>
						</li>
					{/each}
				</ul>
				{#if more}
					<p class="mt-2">{m.account_links_more()}</p>
					<a
						href={shared}
						class="font-semibold text-primary-ink underline underline-offset-2"
					>
						{m.account_links_open()}
					</a>
				{/if}
			{/if}
		</div>
	</div>
{/if}

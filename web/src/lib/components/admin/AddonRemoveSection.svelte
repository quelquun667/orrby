<script lang="ts">
	import InfoIcon from '@lucide/svelte/icons/info';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import { resolve } from '$app/paths';
	import type { AdminAddon } from '#lib/api/types.ts';
	import { canErase, isAdded, requiredByOf, type CardStatus } from '#lib/addons/model.ts';
	import { textOf } from '#lib/addons/text.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * "Remove" on a component's page. Added: what a removal does, the
	 * components that need this one (each name a link to its page: removing
	 * it puts them in error), and "Remove <name>…", which opens the removal
	 * dialog; once the removal is chosen, the same button reads "Undo", so
	 * the focus stays on it. Removed with its data kept: "Erase the data…",
	 * the same dialog, erase only; once chosen, the "Add" section's button
	 * reads "Undo", as on the card.
	 */
	let {
		addon,
		status,
		busy = false,
		onremove,
		onerase,
		onundo
	}: {
		addon: AdminAddon;
		status: CardStatus;
		/** A save is running: the request is sent, so the choices cannot change any more. */
		busy?: boolean;
		onremove: () => void;
		onerase: () => void;
		onundo: () => void;
	} = $props();

	const name = $derived(textOf(addon.nameKey, addon.id));
	const changing = $derived(status === 'will_remove' || status === 'will_erase');
	const erasing = $derived(canErase(addon));
	// Only an added component has others that need it running.
	const needed = $derived(isAdded(addon) ? requiredByOf(addon) : []);
</script>

<section
	id="retirer"
	aria-labelledby="retirer-title"
	class="mt-5 rounded-lg border border-border bg-card p-5"
	data-remove-section
>
	<h3 id="retirer-title" tabindex="-1" class="text-lg font-bold outline-none">
		{erasing ? m.addon_page_erase_title() : m.addon_page_section_remove()}
	</h3>
	{#if erasing}
		<p class="mt-2 max-w-prose text-muted-foreground">
			{changing ? m.addon_page_will_erase() : m.addons_remove_erase_text()}
		</p>
		{#if !changing}
			<div class="mt-4">
				<Button
					variant="secondary"
					class="border border-destructive/40 bg-card text-destructive"
					data-action="erase"
					aria-label={m.addons_action_erase_named({ name })}
					disabled={busy}
					onclick={onerase}
				>
					<Trash2Icon aria-hidden="true" />
					{m.addon_page_erase_button()}
				</Button>
			</div>
		{/if}
	{:else}
		<p class="mt-2 max-w-prose text-muted-foreground">{m.addon_page_remove_text()}</p>
		{#if needed.length > 0}
			<div
				class="mt-4 flex items-start gap-3 rounded-md bg-secondary p-3 text-sm"
				data-required-by
			>
				<InfoIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<div>
					<p>{m.addon_page_required_by({ count: needed.length })}</p>
					<ul class="mt-1 flex flex-wrap gap-x-4 gap-y-1">
						{#each needed as other (other)}
							<li>
								<a
									href={resolve('/(app)/admin/components/[id]', { id: other })}
									class="font-semibold text-primary-ink underline"
									data-required-link={other}
								>
									{textOf(`addon_${other}_name`, other)}
								</a>
							</li>
						{/each}
					</ul>
				</div>
			</div>
		{/if}
		<div class="mt-4">
			<!-- One button for both: the focus stays on it when the choice changes. -->
			<Button
				variant="secondary"
				class={changing ? '' : 'border border-destructive/40 bg-card text-destructive'}
				data-addon-action
				aria-label={changing
					? m.addons_action_undo_named({ name })
					: m.addons_action_remove_named({ name })}
				disabled={busy}
				onclick={changing ? onundo : onremove}
			>
				{#if !changing}<Trash2Icon aria-hidden="true" />{/if}
				{changing ? m.addons_action_undo() : m.addon_page_remove_button({ name })}
			</Button>
		</div>
	{/if}
</section>

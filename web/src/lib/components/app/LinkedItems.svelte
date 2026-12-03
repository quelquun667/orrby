<script lang="ts">
	import PlusIcon from '@lucide/svelte/icons/plus';
	import { addonPath, linkActions, linkingAddons } from '#lib/addons/registry.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import type { NodeLinksResponse } from '#lib/api/types.ts';
	import {
		action_retry,
		details_linked_add,
		details_linked_add_label,
		details_linked_empty,
		details_linked_failed,
		details_linked_group,
		details_linked_heading,
		details_linked_loading,
		details_linked_unavailable
	} from '#lib/paraglide/messages.js';

	/*
	 * The "Linked" section of the details panel and sheet (#124): the objects of
	 * the added components (notes, later events and reminders) linked to the
	 * file or folder, one group per component ("Notes (2)"), each item opening
	 * its own page. It asks the server (`GET /nodes/{id}/links`) once the panel
	 * is open, and never when no added component links: then it is not drawn
	 * and costs no request. A component that was too slow shows as unavailable
	 * and does not hide the others.
	 */
	let { entry }: { entry: FileEntry } = $props();

	type View =
		{ kind: 'loading' } | { kind: 'failed' } | { kind: 'ready'; response: NodeLinksResponse };

	const linking = $derived(linkingAddons(session.addons));
	const actions = $derived(linkActions(session.addons));
	let view = $state.raw<View>({ kind: 'loading' });
	let turn = 0;

	async function load(id: string): Promise<void> {
		const mine = ++turn;
		view = { kind: 'loading' };
		try {
			const response = await explorer.api.nodeLinks(id);
			if (mine === turn) view = { kind: 'ready', response };
		} catch {
			if (mine === turn) view = { kind: 'failed' };
		}
	}

	$effect(() => {
		// Another file in the same panel: its links are asked again. Nothing is
		// asked while no added component links.
		const id = entry.id;
		if (linking.length === 0) {
			turn++;
			return;
		}
		void load(id);
		return () => {
			// A late answer of the file that was left must not show on the next one.
			turn++;
		};
	});

	const names = $derived(new Map(linking.map((a) => [a.addon, a.label])));

	// Only the components this web app knows, in the server's order.
	const groups = $derived(
		view.kind === 'ready'
			? view.response.groups.flatMap((group) => {
					const label = names.get(group.addon);
					return label !== undefined && group.items.length > 0 ? [{ label, group }] : [];
				})
			: []
	);
	const unavailable = $derived(
		view.kind === 'ready'
			? view.response.unavailable.flatMap((id) => {
					const label = names.get(id);
					return label === undefined ? [] : [label];
				})
			: []
	);

	async function link(run: () => void | Promise<void>): Promise<void> {
		try {
			await run();
		} finally {
			void load(entry.id);
		}
	}
</script>

{#if linking.length > 0}
	<section class="flex flex-col gap-2.5" aria-labelledby="linked-heading-{entry.id}">
		<div class="flex items-center justify-between gap-3">
			<h3 id="linked-heading-{entry.id}" class="font-semibold">{details_linked_heading()}</h3>
			{#if actions.length > 0}
				<DropdownMenu.Root>
					<DropdownMenu.Trigger
						aria-label={details_linked_add_label()}
						class={buttonVariants({ variant: 'secondary', size: 'sm' })}
					>
						<PlusIcon aria-hidden="true" />
						{details_linked_add()}
					</DropdownMenu.Trigger>
					<DropdownMenu.Content align="end" class="w-60 rounded-xl p-1.5">
						{#each actions as { addon, action } (addon + '/' + action.id)}
							<DropdownMenu.Item
								class="min-h-11 px-3 font-semibold"
								onSelect={() =>
									void link(() =>
										action.run({ nodeId: entry.id, name: entry.name })
									)}
							>
								{action.label()}
							</DropdownMenu.Item>
						{/each}
					</DropdownMenu.Content>
				</DropdownMenu.Root>
			{/if}
		</div>

		{#if view.kind === 'loading'}
			<div
				role="status"
				aria-label={details_linked_loading()}
				class="flex flex-col gap-2"
				data-testid="linked-loading"
			>
				<Skeleton class="h-4 w-1/3" />
				<Skeleton class="h-9 w-full" />
			</div>
		{:else if view.kind === 'failed'}
			<div class="flex flex-col items-start gap-2" data-testid="linked-failed">
				<p class="text-muted-foreground">{details_linked_failed()}</p>
				<button
					type="button"
					class={buttonVariants({ variant: 'secondary', size: 'sm' })}
					onclick={() => void load(entry.id)}
				>
					{action_retry()}
				</button>
			</div>
		{:else}
			{#each groups as { label, group } (group.addon)}
				<div
					class="flex flex-col gap-1"
					data-testid="linked-group"
					data-addon={group.addon}
				>
					<h4 class="text-sm font-medium text-muted-foreground">
						{details_linked_group({ name: label, count: group.items.length })}
					</h4>
					<ul class="flex flex-col gap-1">
						{#each group.items as item (item.id)}
							<li>
								<!-- The address went through addonPath(): it stays under the component's own pages. -->
								<!-- eslint-disable svelte/no-navigation-without-resolve -->
								<a
									href={addonPath(group.addon, item.path)}
									class="block rounded-md bg-secondary px-3 py-2 font-medium break-words hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
								>
									{item.title}
								</a>
								<!-- eslint-enable svelte/no-navigation-without-resolve -->
							</li>
						{/each}
					</ul>
				</div>
			{/each}
			{#each unavailable as label (label)}
				<p class="text-muted-foreground" data-testid="linked-unavailable">
					{details_linked_unavailable({ name: label })}
				</p>
			{/each}
			{#if groups.length === 0 && unavailable.length === 0}
				<p class="text-muted-foreground" data-testid="linked-empty">
					{details_linked_empty()}
				</p>
			{/if}
		{/if}
	</section>
{/if}

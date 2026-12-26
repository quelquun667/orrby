<script lang="ts">
	import InfoIcon from '@lucide/svelte/icons/info';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import { untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import { historyAdded } from '#lib/history/availability.ts';
	import { fileErrorMessage, restoreErrorMessage } from '#lib/files/errors.ts';
	import { exactDate, relativeDate, sizeLabel } from '#lib/files/labels.ts';
	import { fromNode } from '#lib/files/model.ts';
	import { trashLocation, trashStore } from '#lib/files/trash.svelte.ts';
	import {
		mount_trash_note,
		action_delete_forever,
		action_empty_trash,
		action_restore,
		action_retry,
		col_name,
		col_size,
		confirm_delete_forever_text,
		confirm_delete_forever_title,
		confirm_empty_trash_text,
		confirm_empty_trash_title,
		explorer_loading,
		items_count,
		nav_my_files,
		nav_trash,
		toast_deleted_forever,
		toast_restored,
		toast_restored_kept_in_trash,
		toast_trash_emptied,
		trash_col_deleted,
		trash_col_where,
		trash_delete_label,
		trash_empty_text,
		trash_empty_title,
		trash_error_title,
		trash_list_label,
		trash_restore_label
	} from '#lib/paraglide/messages.js';
	import type { TrashItem } from '#lib/api/types.ts';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import FileIcon from './FileIcon.svelte';

	/*
	 * What was deleted and not yet gone for good: where each item was, when it
	 * was deleted and how big it is. An item can be restored, deleted forever
	 * (after a question) or the whole trash emptied (after a question that says
	 * it cannot be undone).
	 */
	$effect(() => untrack(() => void trashStore.load()));

	const now = new Date();
	let confirming = $state<{ item: TrashItem } | 'all' | null>(null);
	let confirmOpen = $state(false);

	// With the History component added, what the question says more: the old versions go too (owner's decision, 2026-11-19).
	let versionsNote = $state('');
	// Counts the questions asked: an answer for an earlier one is dropped.
	let asking = 0;

	function ask(what: { item: TrashItem } | 'all') {
		confirming = what;
		confirmOpen = true;
		versionsNote = '';
		const turn = ++asking;
		if (!historyAdded(session.addons)) return;
		const asked = what;
		void import('#lib/history/delete-note.ts').then(async ({ countForTrash, deleteNote }) => {
			const items = asked === 'all' ? trashStore.items.length : 1;
			versionsNote = deleteNote(null, items);
			const count = await countForTrash(explorer.api, asked === 'all' ? 'all' : [asked.item]);
			if (turn === asking) versionsNote = deleteNote(count, items);
		});
	}

	const where = (item: TrashItem) =>
		trashLocation(item.spaceKind === 'personal' ? nav_my_files() : item.spaceName, item.path);

	/** Runs action, then tells what it answers, or done. */
	async function run(
		action: () => Promise<string | void>,
		done: string,
		message: (error: unknown) => string = fileErrorMessage
	) {
		try {
			toast((await action()) || done);
		} catch (error) {
			toast.error(message(error));
		}
	}

	// A folder's files of a type the space refuses now stay in the trash (#359): said, and listed again.
	const restore = (item: TrashItem) =>
		run(
			async () => {
				const kept = await trashStore.restore(item.id);
				if (kept > 0) return toast_restored_kept_in_trash({ count: kept });
			},
			toast_restored(),
			(error) => restoreErrorMessage(error, item.isDir)
		);

	async function confirmed() {
		const what = confirming;
		if (what === 'all') await run(() => trashStore.empty(), toast_trash_emptied());
		else if (what) {
			await run(() => trashStore.deleteForever(what.item.id), toast_deleted_forever());
		}
	}
</script>

<svelte:head>
	<title>{nav_trash()} · Orrby</title>
</svelte:head>

<section aria-labelledby="trash-title" class="flex min-w-0 flex-1 flex-col px-4 pt-5 max-md:pt-3">
	<div class="flex items-center gap-3 pb-3.5 max-md:pb-3 md:px-2.5">
		<div class="flex min-w-0 flex-1 items-baseline gap-3">
			<h1 id="trash-title" class="text-xl font-bold tracking-tight max-md:sr-only">
				{nav_trash()}
			</h1>
			{#if trashStore.status === 'ready' && trashStore.items.length > 0}
				<p class="text-muted-foreground max-md:text-sm">
					{items_count({ count: trashStore.items.length })}
				</p>
			{/if}
		</div>
		<Button
			variant="secondary"
			class="text-destructive max-md:h-11"
			disabled={trashStore.status !== 'ready' || trashStore.items.length === 0}
			onclick={() => ask('all')}
		>
			<Trash2Icon aria-hidden="true" />
			{action_empty_trash()}
		</Button>
	</div>

	{#if trashStore.status === 'ready' && trashStore.items.some((item) => item.spaceKind === 'mounted')}
		<p class="mb-3 flex items-start gap-2 text-sm text-muted-foreground md:px-2.5">
			<InfoIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			<span>{mount_trash_note()}</span>
		</p>
	{/if}

	<div class="min-h-0 flex-1 overflow-y-auto pb-28">
		{#if trashStore.status === 'loading'}
			<div role="status" aria-busy="true">
				<span class="sr-only">{explorer_loading()}</span>
				<ul aria-hidden="true" class="flex flex-col gap-0.5">
					{#each { length: 5 }, index (index)}
						<li class="flex h-14 items-center gap-3 px-2.5 md:h-12">
							<Skeleton class="size-10 rounded-lg md:size-8 md:rounded-md" />
							<Skeleton class="h-4 w-1/3 max-md:w-1/2" />
						</li>
					{/each}
				</ul>
			</div>
		{:else if trashStore.status === 'error'}
			<div role="alert" class="flex flex-col items-center gap-2.5 px-6 pt-14 text-center">
				<h2 class="text-lg font-bold">{trash_error_title()}</h2>
				<Button class="mt-2 max-md:h-12" onclick={() => void trashStore.load()}>
					{action_retry()}
				</Button>
			</div>
		{:else if trashStore.items.length === 0}
			<div
				role="status"
				class="flex flex-col items-center gap-2.5 px-6 pt-14 text-center md:pt-18"
			>
				<span
					class="grid size-14 place-items-center rounded-full bg-secondary text-muted-foreground"
				>
					<Trash2Icon class="size-6" aria-hidden="true" />
				</span>
				<h2 class="mt-1.5 text-lg font-bold">{trash_empty_title()}</h2>
				<p class="text-muted-foreground">{trash_empty_text()}</p>
			</div>
		{:else}
			<table
				aria-label={trash_list_label()}
				class="w-full border-separate border-spacing-y-0.5"
			>
				<thead class="max-md:sr-only">
					<tr class="h-8 text-start text-sm font-medium text-muted-foreground">
						<th scope="col" class="px-2.5 text-start font-medium">{col_name()}</th>
						<th scope="col" class="px-2 text-start font-medium">{trash_col_where()}</th>
						<th scope="col" class="px-2 text-start font-medium">
							{trash_col_deleted()}
						</th>
						<th scope="col" class="px-2 text-end font-medium">{col_size()}</th>
						<td class="w-px"></td>
					</tr>
				</thead>
				<tbody>
					{#each trashStore.items as item (item.id)}
						{const entry = $derived(fromNode(item))}
						<tr class="group h-14 hover:bg-accent md:h-12">
							<th
								scope="row"
								class="min-w-0 rounded-s-md px-2.5 text-start font-normal"
							>
								<span class="flex min-w-0 items-center gap-3">
									<FileIcon
										kind={entry.kind}
										class="size-10 rounded-lg md:size-8 md:rounded-md"
										iconClass="size-5 md:size-[18px]"
									/>
									<span class="flex min-w-0 flex-col">
										<span
											class="max-w-[28ch] truncate font-medium md:max-w-[40ch]"
											title={item.name}
										>
											{item.name}
										</span>
										<span
											class="truncate text-sm text-muted-foreground md:hidden"
										>
											{where(item)}, {relativeDate(
												new Date(item.deletedAt),
												now
											)}
										</span>
									</span>
								</span>
							</th>
							<td
								class="max-w-0 truncate px-2 text-sm text-muted-foreground max-md:hidden"
							>
								<span title={where(item)}>{where(item)}</span>
							</td>
							<td
								class="px-2 text-sm whitespace-nowrap text-muted-foreground tabular-nums max-md:hidden"
								title={exactDate(new Date(item.deletedAt))}
							>
								{relativeDate(new Date(item.deletedAt), now)}
							</td>
							<td
								class="px-2 text-end text-sm whitespace-nowrap text-muted-foreground tabular-nums max-md:hidden"
							>
								{sizeLabel(entry)}
							</td>
							<td class="rounded-e-md px-2 text-end whitespace-nowrap">
								<Button
									variant="ghost"
									size="sm"
									aria-label={trash_restore_label({ name: item.name })}
									onclick={() => void restore(item)}
								>
									<RotateCcwIcon aria-hidden="true" />
									<span class="max-md:sr-only">{action_restore()}</span>
								</Button>
								<Button
									variant="ghost"
									size="icon"
									class="text-destructive"
									aria-label={trash_delete_label({ name: item.name })}
									title={action_delete_forever()}
									onclick={() => ask({ item })}
								>
									<Trash2Icon aria-hidden="true" />
								</Button>
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		{/if}
	</div>
</section>

<ConfirmDialog
	bind:open={confirmOpen}
	title={confirming === 'all'
		? confirm_empty_trash_title()
		: confirm_delete_forever_title({ name: confirming?.item.name ?? '' })}
	description={confirming === 'all' ? confirm_empty_trash_text() : confirm_delete_forever_text()}
	confirmLabel={confirming === 'all' ? action_empty_trash() : action_delete_forever()}
	extra={versionsNote}
	onconfirm={confirmed}
/>

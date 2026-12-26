<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import { untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { moveTo } from '#lib/files/actions.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import { moveBlock } from '#lib/files/model.ts';
	import { FolderPicker } from '#lib/files/picker.svelte.ts';
	import {
		action_cancel,
		action_move_here,
		action_retry,
		dialog_move_description,
		dialog_move_title,
		dialog_move_title_many,
		dialog_picker_empty,
		dialog_picker_inside,
		dialog_picker_label,
		dialog_picker_open,
		dialog_picker_closed,
		dialog_picker_same,
		explorer_error_title,
		explorer_loading,
		nav_my_files
	} from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';

	/*
	 * "Move to...": a folder picker. One folder is shown at a time with its
	 * subfolders; the path above it goes back up. "Move here" is available
	 * when the rules (model.ts, moveBlock) allow the node to go to the folder
	 * shown; the node itself is never offered as a destination.
	 */
	const entry = $derived(
		shell.moving ? (files.entries.find((e) => e.id === shell.moving!.id) ?? null) : null
	);
	// Every entry of the move: the checked rows of the selection bar, or the one.
	const entries = $derived.by(() => {
		const ids = shell.moving?.ids ?? (shell.moving ? [shell.moving.id] : []);
		return files.entries.filter((e) => ids.includes(e.id));
	});
	let picker = $state<FolderPicker | null>(null);
	let error = $state<string | null>(null);
	let pending = $state(false);

	const spaceId = $derived(explorer.space?.id ?? null);

	// A new picker each time the dialog opens, starting in the folder on screen.
	$effect(() => {
		const moving = shell.moving;
		if (!moving || spaceId === null) {
			picker = null;
			return;
		}
		const next = new FolderPicker(explorer.api, moving.id);
		error = null;
		picker = next;
		void next.go(
			spaceId,
			untrack(() => explorer.folder?.id ?? null)
		);
	});

	const block = $derived(
		entry && picker?.status === 'ready'
			? (entries.map((e) => moveBlock(e, picker!.target)).find((b) => b !== null) ?? null)
			: null
	);
	const rootName = $derived(
		picker?.space && picker.space.kind !== 'personal' ? picker.space.name : nav_my_files()
	);
	const hint = $derived(
		block === 'closed'
			? dialog_picker_closed()
			: block === 'same_place'
				? dialog_picker_same()
				: block === 'itself' || block === 'inside_itself'
					? dialog_picker_inside()
					: null
	);

	async function confirm() {
		if (!entry || !picker || block) return;
		pending = true;
		const folder = picker.path.at(-1)?.name ?? rootName;
		// A question about a taken name closes this dialog first: it is asked alone.
		let closed = false;
		const failure = await moveTo(
			entries.length > 0 ? entries : [entry],
			{ id: picker.currentId, name: folder },
			{
				onAsk: () => {
					closed = true;
					shell.moving = null;
				},
				opener: shell.moving?.opener
			}
		);
		pending = false;
		if (closed) {
			// The dialog is gone: a refusal after the questions is told in a toast.
			if (failure) toast.error(failure);
			return;
		}
		error = failure;
		if (!error) shell.moving = null;
	}
</script>

<Dialog.Root bind:open={() => shell.moving !== null, (open) => !open && (shell.moving = null)}>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<div class="grid gap-4">
			<Dialog.Header>
				<Dialog.Title>
					{entries.length > 1
						? dialog_move_title_many({ count: entries.length })
						: dialog_move_title({ name: entry?.name ?? '' })}
				</Dialog.Title>
				<Dialog.Description>{dialog_move_description()}</Dialog.Description>
			</Dialog.Header>

			{#if picker}
				<nav aria-label={dialog_picker_label()} class="min-w-0">
					<ol class="flex flex-wrap items-center gap-0.5 text-sm text-muted-foreground">
						{#each [{ id: null as string | null, name: rootName }, ...picker.path] as crumb, index (index)}
							{const last = $derived(index === picker.path.length)}
							<li class="flex items-center gap-0.5">
								{#if last}
									<span
										class="px-1.5 py-1 font-semibold text-foreground"
										aria-current="location"
									>
										{crumb.name}
									</span>
								{:else}
									<button
										type="button"
										class="cursor-pointer rounded-md px-1.5 py-1 font-medium hover:bg-accent hover:text-foreground"
										onclick={() =>
											picker && void picker.go(picker.spaceId, crumb.id)}
									>
										{crumb.name}
									</button>
									<ChevronRightIcon class="size-3.5" aria-hidden="true" />
								{/if}
							</li>
						{/each}
					</ol>
				</nav>

				<div
					class="h-56 overflow-y-auto rounded-lg border p-1"
					role="group"
					aria-label={dialog_picker_label()}
				>
					{#if picker.status === 'loading'}
						<div role="status" class="grid gap-1 p-1">
							<span class="sr-only">{explorer_loading()}</span>
							{#each { length: 4 }, index (index)}
								<Skeleton class="h-10 w-full" />
							{/each}
						</div>
					{:else if picker.status === 'error'}
						<div role="alert" class="grid place-items-center gap-2 p-6 text-center">
							<p class="font-semibold">{explorer_error_title()}</p>
							<Button
								variant="secondary"
								onclick={() =>
									picker && void picker.go(picker.spaceId, picker.currentId)}
							>
								{action_retry()}
							</Button>
						</div>
					{:else if picker.folders.length === 0}
						<p class="p-6 text-center text-muted-foreground">{dialog_picker_empty()}</p>
					{:else}
						<ul class="grid gap-0.5">
							{#each picker.folders as folder (folder.id)}
								<li>
									<button
										type="button"
										aria-label={dialog_picker_open({ name: folder.name })}
										class="flex h-10 w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 text-start hover:bg-accent"
										onclick={() =>
											picker && void picker.go(picker.spaceId, folder.id)}
									>
										<FolderIcon
											class="size-[18px] shrink-0 text-primary-ink"
											aria-hidden="true"
										/>
										<span class="min-w-0 flex-1 truncate font-medium">
											{folder.name}
										</span>
										<ChevronRightIcon
											class="size-4 shrink-0 text-muted-foreground"
											aria-hidden="true"
										/>
									</button>
								</li>
							{/each}
						</ul>
					{/if}
				</div>
			{/if}

			{#if error}
				<p role="alert" class="text-sm text-destructive">{error}</p>
			{:else if hint}
				<p class="text-sm text-muted-foreground">{hint}</p>
			{/if}

			<Dialog.Footer>
				<Dialog.Close class={buttonVariants({ variant: 'ghost' })}>
					{action_cancel()}
				</Dialog.Close>
				<Button
					type="button"
					disabled={!entry || picker?.status !== 'ready' || block !== null || pending}
					onclick={confirm}
				>
					{action_move_here()}
				</Button>
			</Dialog.Footer>
		</div>
	</Dialog.Content>
</Dialog.Root>

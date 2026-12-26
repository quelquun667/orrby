<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import { untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { api } from '#lib/api/index.ts';
	import type { Space } from '#lib/api/types.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { FolderPicker } from '#lib/files/picker.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { maySaveAt, refusalOf } from './rules.ts';
	import type { DevicesStore } from './store.svelte.ts';

	/*
	 * "Save to...": the folder browser of "Move to...", for a file that was
	 * sent to this device. "Save here" adds the file to the folder on show, as
	 * the server does for an upload (a name already there becomes "name (2)").
	 */
	let { store }: { store: DevicesStore } = $props();

	const send = $derived(store.saving);

	let picker = $state<FolderPicker | null>(null);
	let spaces = $state.raw<Space[]>([]);
	let spaceId = $state<number | null>(null);
	let error = $state<string | null>(null);
	let busy = $state(false);

	// A new picker each time the dialog opens, at the root of the first space.
	$effect(() => {
		if (!send) {
			picker = null;
			return;
		}
		const next = new FolderPicker(api);
		picker = next;
		error = null;
		void untrack(async () => {
			try {
				spaces = (await api.listSpaces()).spaces;
			} catch {
				spaces = [];
			}
			if (picker !== next) return;
			const first = spaces.find((s) => s.kind === 'personal') ?? spaces[0];
			if (!first) {
				next.status = 'error';
				return;
			}
			spaceId = first.id;
			await next.go(first.id, null);
		});
	});

	const spaceName = (space: Space | null | undefined) =>
		!space || space.kind === 'personal' ? m.nav_my_files() : space.name;
	const rootName = $derived(spaceName(picker?.space));

	function go(id: string | null) {
		if (picker) void picker.go(picker.spaceId, id);
	}

	function chooseSpace(id: number) {
		spaceId = id;
		if (picker) void picker.go(id, null);
	}

	// "Save here" waits for a folder, except at the root of the person's own space.
	const mayHere = $derived(maySaveAt(picker?.space, picker?.currentId ?? null));

	async function confirm(): Promise<void> {
		if (!send || !picker || picker.status !== 'ready' || !mayHere || busy) return;
		// The root of the own space is "" for the server.
		const folderId = picker.currentId ?? '';
		busy = true;
		error = null;
		const folder = picker.path.at(-1)?.name ?? rootName;
		try {
			await store.save(send, folderId);
			toast.success(m.addon_devices_saved({ folder }));
			store.saving = null;
		} catch (failure) {
			if (refusalOf(failure) === 'gone') {
				store.gone(send);
				toast.error(m.addon_devices_gone());
				store.saving = null;
			} else {
				error = m.addon_devices_save_failed({ name: send.name });
			}
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open={() => store.saving !== null, (open) => !open && (store.saving = null)}>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<div class="grid gap-4">
			<Dialog.Header>
				<Dialog.Title class="break-words">
					{m.addon_devices_save_title({ name: send?.name ?? '' })}
				</Dialog.Title>
				<Dialog.Description>{m.addon_devices_save_description()}</Dialog.Description>
			</Dialog.Header>

			{#if spaces.length > 1}
				<label class="grid gap-1 text-sm font-medium">
					{m.addon_devices_save_space()}
					<select
						class="h-9 rounded-md border border-input bg-secondary px-2 text-foreground outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:h-11 pointer-coarse:text-base"
						value={String(spaceId)}
						onchange={(event) => chooseSpace(Number(event.currentTarget.value))}
					>
						{#each spaces as space (space.id)}
							<option value={String(space.id)}>{spaceName(space)}</option>
						{/each}
					</select>
				</label>
			{/if}

			{#if picker}
				<nav aria-label={m.dialog_picker_label()} class="min-w-0">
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
										onclick={() => go(crumb.id)}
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
					aria-label={m.dialog_picker_label()}
				>
					{#if picker.status === 'loading'}
						<div role="status" class="grid gap-1 p-1">
							<span class="sr-only">{m.explorer_loading()}</span>
							{#each { length: 4 }, index (index)}
								<Skeleton class="h-10 w-full" />
							{/each}
						</div>
					{:else if picker.status === 'error'}
						<div role="alert" class="grid place-items-center gap-2 p-6 text-center">
							<p class="font-semibold">{m.explorer_error_title()}</p>
							<Button
								type="button"
								variant="secondary"
								onclick={() =>
									picker && void picker.go(picker.spaceId, picker.currentId)}
							>
								{m.action_retry()}
							</Button>
						</div>
					{:else if picker.folders.length === 0}
						<p class="p-6 text-center text-muted-foreground">
							{m.dialog_picker_empty()}
						</p>
					{:else}
						<ul class="grid gap-0.5">
							{#each picker.folders as folder (folder.id)}
								<li>
									<button
										type="button"
										aria-label={m.dialog_picker_open({ name: folder.name })}
										class="flex h-10 w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 text-start hover:bg-accent"
										onclick={() => go(folder.id)}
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
			{:else if picker?.status === 'ready' && !mayHere}
				<p class="text-sm text-muted-foreground">{m.addon_devices_save_root()}</p>
			{/if}

			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button
					type="button"
					disabled={!send || picker?.status !== 'ready' || !mayHere || busy}
					onclick={confirm}
				>
					{m.addon_devices_save_here()}
				</Button>
			</Dialog.Footer>
		</div>
	</Dialog.Content>
</Dialog.Root>

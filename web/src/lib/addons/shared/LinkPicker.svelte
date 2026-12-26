<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import FileIcon from '@lucide/svelte/icons/file';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import { untrack } from 'svelte';
	import type { Api, FileNode, Space } from '#lib/api/types.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { FolderPicker } from '#lib/files/picker.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * "Link to a file or a folder": the folder browser of "Move to...", with
	 * the files of the folder shown as well. A folder is opened to look inside;
	 * "Link this folder" links the one on show, a click on a file picks it and
	 * the button links that file. A person with several spaces (their own, a
	 * team's, a mounted one) chooses where to look first.
	 */
	let {
		open = $bindable(false),
		api,
		onpick
	}: {
		open: boolean;
		/** The core API: spaces and folders. */
		api: Api;
		/** Links the item; resolves when done. A rejection leaves the dialog open. */
		onpick: (node: { id: string; name: string; isDir: boolean }) => Promise<void>;
	} = $props();

	let picker = $state<FolderPicker | null>(null);
	let spaces = $state.raw<Space[]>([]);
	let spaceId = $state<number | null>(null);
	let chosen = $state.raw<FileNode | null>(null);
	let busy = $state(false);

	// A new picker each time the dialog opens, at the root of the first space.
	$effect(() => {
		if (!open) {
			picker = null;
			return;
		}
		const next = new FolderPicker(api);
		picker = next;
		chosen = null;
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
	const atRoot = $derived(picker?.currentId === null);
	const here = $derived(picker?.path.at(-1) ?? null);

	function go(id: string | null) {
		chosen = null;
		if (picker) void picker.go(picker.spaceId, id);
	}

	function chooseSpace(id: number) {
		spaceId = id;
		chosen = null;
		if (picker) void picker.go(id, null);
	}

	async function confirm() {
		if (!picker || busy) return;
		const item = chosen ?? (here ? { id: here.id, name: here.name, isDir: true } : null);
		if (!item) return;
		busy = true;
		try {
			await onpick({ id: item.id, name: item.name, isDir: item.isDir });
			open = false;
		} catch {
			// The caller says what went wrong; the dialog stays so another item can be chosen.
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<div class="grid gap-4" data-slot="link-picker">
			<Dialog.Header>
				<Dialog.Title>{m.notes_link_picker_title()}</Dialog.Title>
				<Dialog.Description>{m.notes_link_picker_text()}</Dialog.Description>
			</Dialog.Header>

			{#if spaces.length > 1}
				<label class="grid gap-1 text-sm font-medium">
					{m.notes_link_picker_space()}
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
				<nav aria-label={m.notes_link_picker_path()} class="min-w-0">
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
					aria-label={m.notes_link_picker_items()}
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
								variant="secondary"
								onclick={() =>
									picker && void picker.go(picker.spaceId, picker.currentId)}
							>
								{m.action_retry()}
							</Button>
						</div>
					{:else if picker.folders.length === 0 && picker.files.length === 0}
						<p class="p-6 text-center text-muted-foreground">
							{m.notes_link_picker_empty()}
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
							{#each picker.files as file (file.id)}
								<li>
									<button
										type="button"
										aria-label={m.notes_link_picker_choose({ name: file.name })}
										aria-pressed={chosen?.id === file.id}
										class="flex h-10 w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 text-start hover:bg-accent aria-pressed:bg-accent aria-pressed:ring-2 aria-pressed:ring-ring"
										onclick={() =>
											(chosen = chosen?.id === file.id ? null : file)}
									>
										<FileIcon
											class="size-[18px] shrink-0 text-muted-foreground"
											aria-hidden="true"
										/>
										<span class="min-w-0 flex-1 truncate font-medium">
											{file.name}
										</span>
									</button>
								</li>
							{/each}
						</ul>
					{/if}
				</div>
			{/if}

			{#if atRoot && chosen === null && picker?.status === 'ready'}
				<p class="text-sm text-muted-foreground">{m.notes_link_picker_root()}</p>
			{/if}

			<Dialog.Footer>
				<Dialog.Close class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button
					type="button"
					disabled={busy || picker?.status !== 'ready' || (chosen === null && atRoot)}
					onclick={confirm}
				>
					{chosen
						? m.notes_link_picker_file({ name: chosen.name })
						: m.notes_link_picker_folder()}
				</Button>
			</Dialog.Footer>
		</div>
	</Dialog.Content>
</Dialog.Root>

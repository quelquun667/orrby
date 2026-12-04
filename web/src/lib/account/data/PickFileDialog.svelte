<script lang="ts">
	import { tick } from 'svelte';
	import FileArchiveIcon from '@lucide/svelte/icons/file-archive';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import { api } from '#lib/api/index.ts';
	import type { FileNode, PassageNode } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { isArchiveName } from './rules.ts';

	/*
	 * Choose an archive that is already in the personal space: its folders
	 * and its .zip or .zip.age files. Focus enters on the first control, Tab
	 * stays inside, Escape closes, and focus goes back to the button that
	 * opened it.
	 */
	let {
		open = $bindable(false),
		onpick
	}: { open?: boolean; onpick: (node: { id: string; name: string }) => void } = $props();

	let trail = $state<{ id: string; name: string }[]>([]);
	let items = $state<FileNode[]>([]);
	let loading = $state(false);
	let failed = $state(false);
	let noSpace = $state(false);
	let spaceId = $state<number | null>(null);
	let generation = 0;
	let content = $state<HTMLElement | null>(null);

	/** The list arrives after the dialog opened: the focus goes to its first entry (else to "Cancel"). */
	async function focusFirst() {
		await tick();
		const target =
			content?.querySelector<HTMLElement>('[data-pick-list] button') ??
			content?.querySelector<HTMLElement>('[data-pick-cancel]');
		target?.focus();
	}

	const isFile = (node: FileNode | PassageNode): node is FileNode => 'isDir' in node;

	async function load(folder: string | null) {
		const mine = ++generation;
		loading = true;
		failed = false;
		try {
			if (spaceId === null) {
				const spaces = await api.listSpaces();
				const personal = spaces.spaces.find((s) => s.kind === 'personal');
				if (!personal) {
					noSpace = true;
					items = [];
					return;
				}
				spaceId = personal.id;
			}
			const answer =
				folder === null ? await api.listRoot(spaceId) : await api.listFolder(folder);
			if (mine !== generation) return;
			items = answer.children
				.filter(isFile)
				.filter((node) => node.isDir || isArchiveName(node.name))
				.toSorted(
					(a, b) => Number(b.isDir) - Number(a.isDir) || a.name.localeCompare(b.name)
				);
		} catch {
			if (mine === generation) failed = true;
		} finally {
			if (mine === generation) {
				loading = false;
				void focusFirst();
			}
		}
	}

	$effect(() => {
		if (open) {
			trail = [];
			noSpace = false;
			void load(null);
		}
	});

	function enter(node: FileNode) {
		trail = [...trail, { id: node.id, name: node.name }];
		void load(node.id);
	}

	function back() {
		trail = trail.slice(0, -1);
		void load(trail.at(-1)?.id ?? null);
	}

	function pick(node: FileNode) {
		onpick({ id: node.id, name: node.name });
		open = false;
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content bind:ref={content}>
		<Dialog.Header>
			<Dialog.Title>{m.my_data_pick_title()}</Dialog.Title>
			<Dialog.Description>{m.my_data_pick_description()}</Dialog.Description>
		</Dialog.Header>
		<p class="text-sm font-semibold" data-trail>
			{[m.my_data_pick_root(), ...trail.map((t) => t.name)].join(' / ')}
		</p>
		{#if trail.length > 0}
			<div>
				<Button type="button" variant="ghost" size="sm" onclick={back}>
					{m.my_data_pick_back()}
				</Button>
			</div>
		{/if}
		{#if noSpace}
			<p class="text-sm text-muted-foreground">{m.my_data_pick_no_space()}</p>
		{:else if failed}
			<p role="alert" class="text-sm text-destructive">{m.my_data_pick_failed()}</p>
		{:else if !loading && items.length === 0}
			<p class="text-sm text-muted-foreground">{m.my_data_pick_empty()}</p>
		{:else}
			<ul
				class="max-h-72 overflow-y-auto rounded-md border border-border-strong"
				data-pick-list
			>
				{#each items as node (node.id)}
					<li>
						<button
							type="button"
							class="flex min-h-11 w-full items-center gap-2 px-3 py-2 text-start text-sm hover:bg-secondary focus-visible:bg-secondary focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring"
							aria-label={node.isDir
								? m.my_data_pick_open({ name: node.name })
								: m.my_data_pick_choose({ name: node.name })}
							onclick={() => (node.isDir ? enter(node) : pick(node))}
						>
							{#if node.isDir}
								<FolderIcon class="size-4 shrink-0" aria-hidden="true" />
							{:else}
								<FileArchiveIcon class="size-4 shrink-0" aria-hidden="true" />
							{/if}
							<span class="truncate">{node.name}</span>
						</button>
					</li>
				{/each}
			</ul>
		{/if}
		<Dialog.Footer>
			<Dialog.Close
				type="button"
				data-pick-cancel
				class="inline-flex h-10 items-center rounded-md px-4 text-sm font-medium hover:bg-secondary"
			>
				{m.action_cancel()}
			</Dialog.Close>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>

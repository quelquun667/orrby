<script lang="ts">
	import FileIcon from '@lucide/svelte/icons/file';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import LinkIcon from '@lucide/svelte/icons/link';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import { onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { ApiError } from '#lib/api/client.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import type { NotesFiles } from './files-port.ts';
	import LinkPicker from '../shared/LinkPicker.svelte';
	import type { NotesStore } from './store.svelte.ts';
	import type { NoteLink } from './types';

	/*
	 * The files and folders a note is linked to, under its title: each with the
	 * state the server gives it. A live link opens the item; one in the trash
	 * says so and offers "Restore" only when the caller may restore it (it is
	 * in their trash); one deleted for good, or one the caller lost access to,
	 * says only that, without a name. Every link can be removed.
	 */
	let { id, store, files }: { id: string; store: NotesStore; files: NotesFiles } = $props();

	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	let links = $state.raw<NoteLink[]>([]);
	let restorable = $state.raw<ReadonlySet<string>>(new Set());
	let picking = $state(false);
	let busy = $state<number | null>(null);

	async function load() {
		try {
			const { links: read } = await store.api.noteLinks(id);
			links = read;
			store.setLinks(id, read);
			phase = 'ready';
		} catch {
			phase = 'failed';
			return;
		}
		// Only the trash of the caller says what they may restore.
		let ids: ReadonlySet<string> = new Set();
		if (links.some((l) => l.state === 'trashed')) {
			try {
				ids = await files.restorable();
			} catch {
				// Without the answer nothing is offered: "Restore" must not fail on a click.
			}
		}
		restorable = ids;
	}
	onMount(() => void load());

	const nameOf = (link: NoteLink) => link.name ?? '';

	async function link(node: { id: string; name: string; isDir: boolean }) {
		try {
			await store.api.linkNote(id, node.id);
		} catch (error) {
			toast.error(
				error instanceof ApiError && error.code === 'notes_too_many_links'
					? m.notes_link_too_many()
					: m.notes_link_failed()
			);
			throw error;
		}
		toast.success(m.notes_link_done({ name: node.name }));
		await load();
	}

	async function unlink(item: NoteLink) {
		busy = item.linkId;
		try {
			await store.api.unlinkNote(id, item.linkId);
			links = links.filter((l) => l.linkId !== item.linkId);
			store.setLinks(id, links);
		} catch {
			toast.error(m.notes_unlink_failed());
		} finally {
			busy = null;
		}
	}

	async function restore(item: NoteLink) {
		if (item.nodeId === null) return;
		busy = item.linkId;
		try {
			await files.restore(item.nodeId);
			toast.success(m.notes_link_restored({ name: nameOf(item) }));
			await load();
		} catch {
			toast.error(m.notes_link_restore_failed());
		} finally {
			busy = null;
		}
	}

	async function open(item: NoteLink) {
		try {
			await files.open(item);
		} catch {
			toast.error(m.notes_link_open_failed());
		}
	}
</script>

<section class="flex flex-col gap-1.5" aria-label={m.notes_links_heading()} data-slot="note-links">
	<div class="flex items-center gap-2">
		<h2 class="flex-1 text-sm font-semibold text-muted-foreground">
			{m.notes_links_heading()}
		</h2>
		<Button variant="secondary" size="sm" onclick={() => (picking = true)}>
			<LinkIcon aria-hidden="true" />
			{m.notes_links_add()}
		</Button>
	</div>

	{#if phase === 'loading'}
		<p role="status" class="text-sm text-muted-foreground">{m.notes_links_loading()}</p>
	{:else if phase === 'failed'}
		<div class="flex items-center gap-2">
			<p role="alert" class="text-sm text-destructive">{m.notes_links_failed()}</p>
			<Button variant="secondary" size="sm" onclick={load}>{m.action_retry()}</Button>
		</div>
	{:else if links.length === 0}
		<p class="text-sm text-muted-foreground">{m.notes_links_empty()}</p>
	{:else}
		<ul class="flex max-h-56 flex-col gap-1 overflow-y-auto" data-slot="links">
			{#each links as item (item.linkId)}
				<li
					class="flex items-center gap-1 rounded-md bg-secondary ps-3 pe-1"
					data-link={item.linkId}
					data-state={item.state}
				>
					{#if item.state === 'live'}
						<button
							type="button"
							class="flex min-h-9 min-w-0 flex-1 cursor-pointer items-center gap-2 text-start outline-none focus-visible:underline pointer-coarse:min-h-11"
							aria-label={m.notes_link_open({ name: nameOf(item) })}
							onclick={() => open(item)}
						>
							{#if item.isDir}
								<FolderIcon
									class="size-4 shrink-0 text-primary-ink"
									aria-hidden="true"
								/>
							{:else}
								<FileIcon
									class="size-4 shrink-0 text-muted-foreground"
									aria-hidden="true"
								/>
							{/if}
							<span class="min-w-0">
								<span class="block truncate font-medium">{item.name}</span>
								<span class="block truncate text-xs text-muted-foreground">
									{item.path}
								</span>
							</span>
						</button>
					{:else if item.state === 'trashed'}
						<span
							class="flex min-h-9 min-w-0 flex-1 items-center gap-2 pointer-coarse:min-h-11"
						>
							{#if item.isDir}
								<FolderIcon
									class="size-4 shrink-0 text-muted-foreground"
									aria-hidden="true"
								/>
							{:else}
								<FileIcon
									class="size-4 shrink-0 text-muted-foreground"
									aria-hidden="true"
								/>
							{/if}
							<span class="min-w-0">
								<span class="block truncate font-medium">{item.name}</span>
								<span class="block truncate text-xs text-muted-foreground">
									<Trash2Icon
										class="me-1 inline size-3"
										aria-hidden="true"
									/>{m.notes_link_state_trashed()}
									· {item.path}
								</span>
							</span>
						</span>
						{#if item.nodeId !== null && restorable.has(item.nodeId)}
							<Button
								variant="ghost"
								size="sm"
								disabled={busy === item.linkId}
								aria-label={m.notes_link_restore({ name: nameOf(item) })}
								onclick={() => restore(item)}
							>
								{m.action_restore()}
							</Button>
						{/if}
					{:else}
						<span
							class="flex min-h-9 min-w-0 flex-1 items-center text-sm text-muted-foreground italic pointer-coarse:min-h-11"
						>
							{item.state === 'gone'
								? m.notes_link_state_gone()
								: m.notes_link_state_unavailable()}
						</span>
					{/if}
					<Button
						variant="ghost"
						size="icon"
						class="size-8 shrink-0 pointer-coarse:size-11"
						disabled={busy === item.linkId}
						aria-label={item.name === null
							? m.notes_unlink_anonymous()
							: m.notes_unlink({ name: item.name })}
						onclick={() => unlink(item)}
					>
						<XIcon aria-hidden="true" />
					</Button>
				</li>
			{/each}
		</ul>
	{/if}
</section>

<LinkPicker bind:open={picking} api={files.api} onpick={link} />

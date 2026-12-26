<script lang="ts">
	import FolderIcon from '@lucide/svelte/icons/folder';
	import PinIcon from '@lucide/svelte/icons/pin';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import SearchIcon from '@lucide/svelte/icons/search';
	import TagsIcon from '@lucide/svelte/icons/tags';
	import ExportButton from '../shared/ExportButton.svelte';
	import ExportHelp from '../shared/ExportHelp.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { formatRelativeTime } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import type { NotesFilter, NotesStore } from './store.svelte.ts';
	import type { NoteSummary } from './types';
	import { noteTitle, type NotesGroupBy, type NotesSort } from './view.ts';

	/*
	 * The list of notes: search, the filter, sort and grouping, and the rows.
	 * A search replaces the rows by its results (the server finds them in the
	 * title and the text); clearing the field brings the list back.
	 */
	let {
		store,
		selectedId,
		creating,
		onopen,
		oncreate,
		onmanage
	}: {
		store: NotesStore;
		selectedId: string | null;
		creating: boolean;
		onopen: (id: string) => void;
		oncreate: () => void;
		onmanage: () => void;
	} = $props();

	const now = () => new Date();
	const ago = (iso: string) => formatRelativeTime(new Date(iso), now(), getLocale());
	const notebookName = (id: number | null) =>
		id === null ? null : (store.notebooks.find((n) => n.id === id)?.name ?? null);
	const tagNames = (note: NoteSummary) =>
		note.tagIds.flatMap((id) => store.tags.find((t) => t.id === id)?.name ?? []);

	const selectClass =
		'h-9 min-w-0 flex-1 rounded-md border border-input bg-secondary px-2 text-sm text-foreground outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:h-11 pointer-coarse:text-base';

	/** The filter as one value of a select: `all`, `none`, `nb:3`, `tag:5`. */
	const filterValue = $derived(
		store.filter.kind === 'notebook'
			? `nb:${store.filter.id}`
			: store.filter.kind === 'tag'
				? `tag:${store.filter.id}`
				: store.filter.kind
	);
	function pickFilter(value: string) {
		const next: NotesFilter =
			value === 'none'
				? { kind: 'none' }
				: value.startsWith('nb:')
					? { kind: 'notebook', id: Number(value.slice(3)) }
					: value.startsWith('tag:')
						? { kind: 'tag', id: Number(value.slice(4)) }
						: { kind: 'all' };
		store.setFilter(next);
	}

	const heading = (kind: string, name: string | null) =>
		kind === 'pinned'
			? m.notes_pinned()
			: kind === 'none'
				? store.groupBy === 'notebook'
					? m.notes_no_notebook()
					: store.groupBy === 'tag'
						? m.notes_no_tag()
						: store.groupBy === 'folder'
							? m.notes_no_linked_folder()
							: // Without grouping, the notes under the pinned ones need a heading to tell them apart.
								store.groups.some((g) => g.kind === 'pinned')
								? m.notes_others()
								: null
				: name;
</script>

<div class="flex size-full min-h-0 flex-col" data-slot="note-list">
	<div class="flex shrink-0 items-center gap-2 px-4 pt-4 md:px-4">
		<h1 class="flex-1 text-2xl font-bold tracking-tight">{m.notes_title()}</h1>
		<Button variant="ghost" size="icon" aria-label={m.notes_manage()} onclick={onmanage}>
			<TagsIcon aria-hidden="true" />
		</Button>
		<ExportButton addon="notes" helpId="notes-export-help" iconOnly />
		<Button onclick={oncreate} disabled={creating}>
			<PlusIcon aria-hidden="true" />
			{m.notes_new()}
		</Button>
	</div>
	<ExportHelp id="notes-export-help" class="px-4 pt-1" />

	<div class="shrink-0 space-y-2 px-4 pt-3 pb-2">
		<div class="relative">
			<SearchIcon
				class="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground"
				aria-hidden="true"
			/>
			<Input
				type="search"
				class="ps-9"
				maxlength={200}
				aria-label={m.notes_search_label()}
				placeholder={m.notes_search_placeholder()}
				value={store.query}
				oninput={(event) => store.setQuery(event.currentTarget.value)}
			/>
		</div>
		{#if store.hits === null}
			<div class="flex gap-2">
				<select
					class={selectClass}
					aria-label={m.notes_filter_label()}
					value={filterValue}
					onchange={(event) => pickFilter(event.currentTarget.value)}
				>
					<option value="all">{m.notes_filter_all()}</option>
					<option value="none">{m.notes_no_notebook()}</option>
					{#if store.notebooks.length > 0}
						<optgroup label={m.notes_filter_notebooks()}>
							{#each store.notebooks as notebook (notebook.id)}
								<option value="nb:{notebook.id}">
									{notebook.name} ({notebook.notes})
								</option>
							{/each}
						</optgroup>
					{/if}
					{#if store.tags.length > 0}
						<optgroup label={m.notes_filter_tags()}>
							{#each store.tags as tag (tag.id)}
								<option value="tag:{tag.id}">{tag.name} ({tag.notes})</option>
							{/each}
						</optgroup>
					{/if}
				</select>
			</div>
			<div class="flex gap-2">
				<select
					class={selectClass}
					aria-label={m.notes_sort_label()}
					value={store.sort}
					onchange={(event) => store.setSort(event.currentTarget.value as NotesSort)}
				>
					<option value="updated">{m.notes_sort_updated()}</option>
					<option value="title">{m.notes_sort_title()}</option>
				</select>
				<select
					class={selectClass}
					aria-label={m.notes_group_label()}
					value={store.groupBy}
					onchange={(event) =>
						store.setGroupBy(event.currentTarget.value as NotesGroupBy)}
				>
					<option value="none">{m.notes_group_none()}</option>
					<option value="notebook">{m.notes_group_notebook()}</option>
					<option value="tag">{m.notes_group_tag()}</option>
					<option value="folder">{m.notes_group_folder()}</option>
				</select>
			</div>
		{/if}
	</div>

	<div
		class="min-h-0 flex-1 overflow-y-auto border-t"
		aria-label={m.notes_list_label()}
		role="region"
	>
		{#if store.hits !== null}
			{#if store.hits.length === 0}
				<p class="p-4 text-sm text-muted-foreground">
					{m.notes_search_none({ query: store.query.trim() })}
				</p>
			{:else}
				<ul data-slot="search-results">
					{#each store.hits as hit (hit.id)}
						<li>
							<button
								type="button"
								class="block w-full cursor-pointer border-b px-4 py-3 text-start outline-none hover:bg-accent focus-visible:bg-accent aria-[current=true]:bg-accent"
								aria-current={hit.id === selectedId}
								onclick={() => onopen(hit.id)}
							>
								<span class="block truncate font-semibold">
									{hit.title || m.notes_untitled()}
								</span>
								<span class="line-clamp-2 text-sm text-muted-foreground">
									{hit.snippet}
								</span>
							</button>
						</li>
					{/each}
				</ul>
			{/if}
		{:else if store.searchFailed}
			<p role="alert" class="p-4 text-sm text-destructive">{m.notes_search_failed()}</p>
		{:else if store.phase === 'loading' && store.notes.length === 0}
			<p role="status" class="p-4 text-sm text-muted-foreground">{m.notes_loading()}</p>
		{:else if store.phase === 'failed'}
			<div class="space-y-3 p-4">
				<p role="alert" class="text-sm text-destructive">{m.notes_load_failed()}</p>
				<Button variant="secondary" onclick={() => store.load()}>{m.action_retry()}</Button>
			</div>
		{:else if store.groups.length === 0}
			<p class="p-4 text-sm text-muted-foreground">
				{store.filter.kind === 'all' ? m.notes_empty() : m.notes_empty_filter()}
			</p>
		{:else}
			{#each store.groups as group (group.key)}
				{const label = $derived(heading(group.kind, group.name))}
				<section data-group={group.key}>
					{#if label}
						<h2
							class="sticky top-0 z-10 flex items-center gap-1.5 border-b bg-muted px-4 py-1.5 text-xs font-bold tracking-wide text-muted-foreground uppercase"
						>
							{#if group.kind === 'pinned'}
								<PinIcon class="size-3" aria-hidden="true" />
							{:else if group.kind === 'folder'}
								<FolderIcon class="size-3 shrink-0" aria-hidden="true" />
							{/if}
							<span class="min-w-0 truncate">{label}</span>
							{#if group.kind === 'folder' && group.trashed}
								<span class="shrink-0 font-medium tracking-normal normal-case">
									· {m.notes_link_state_trashed()}
								</span>
							{/if}
							{#if group.kind === 'folder' && group.detail}
								<span
									class="min-w-0 truncate font-medium tracking-normal normal-case opacity-80"
								>
									{group.detail}
								</span>
							{/if}
						</h2>
					{/if}
					<ul>
						{#each group.notes as note (note.id)}
							{const notebook = $derived(notebookName(note.notebookId))}
							{const names = $derived(tagNames(note))}
							<li>
								<button
									type="button"
									data-note={note.id}
									class="block w-full cursor-pointer border-b px-4 py-3 text-start outline-none hover:bg-accent focus-visible:bg-accent aria-[current=true]:bg-accent"
									aria-current={note.id === selectedId}
									onclick={() => onopen(note.id)}
								>
									<span class="flex items-baseline gap-2">
										<span class="min-w-0 flex-1 truncate font-semibold">
											{noteTitle(note, m.notes_untitled())}
										</span>
										<time
											class="shrink-0 text-xs text-muted-foreground"
											datetime={note.updated}
											title={note.updated}
										>
											{ago(note.updated)}
										</time>
									</span>
									{#if note.title.trim() !== '' && note.excerpt}
										<span class="line-clamp-2 text-sm text-muted-foreground">
											{note.excerpt}
										</span>
									{/if}
									{#if notebook || names.length > 0}
										<span class="mt-1 flex flex-wrap gap-1 text-xs">
											{#if notebook}
												<span
													class="rounded bg-muted px-1.5 py-0.5 font-medium"
												>
													{notebook}
												</span>
											{/if}
											{#each names as name (name)}
												<span
													class="rounded-full bg-accent px-2 py-0.5 text-accent-foreground"
												>
													{name}
												</span>
											{/each}
										</span>
									{/if}
								</button>
							</li>
						{/each}
					</ul>
				</section>
			{/each}
			{#if store.nextCursor !== null}
				<div class="p-3 text-center">
					{#if store.moreFailed}
						<p role="alert" class="mb-2 text-sm text-destructive">
							{m.notes_load_failed()}
						</p>
					{/if}
					<Button variant="secondary" onclick={() => store.loadMore()}>
						{m.notes_more()}
					</Button>
				</div>
			{/if}
		{/if}
	</div>
</div>

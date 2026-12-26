<script lang="ts">
	import LoaderCircleIcon from '@lucide/svelte/icons/loader-circle';
	import SearchIcon from '@lucide/svelte/icons/search';
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { session } from '#lib/auth/session.svelte.ts';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { explorer, files, isProvisional } from '#lib/files/explorer.svelte.ts';
	import { EXPLORER_ROUTES, folderHref, openFileHref } from '#lib/files/nav.ts';
	import { personalRoot, spaces } from '#lib/files/spaces.svelte.ts';
	import {
		action_retry,
		nav_my_files,
		palette_description,
		palette_empty_hint,
		palette_empty_files_title,
		palette_empty_title,
		palette_error,
		palette_footer_close,
		palette_footer_move,
		palette_footer_open,
		palette_group_commands,
		palette_group_files,
		palette_group_folders,
		palette_input_label,
		palette_loading,
		palette_more,
		palette_offline,
		palette_placeholder,
		palette_results_label,
		palette_short,
		palette_title,
		palette_unavailable,
		results_count
	} from '#lib/paraglide/messages.js';
	import { paletteCommands } from '#lib/palette/commands.ts';
	import {
		buildGroups,
		flatRows,
		isSearchable,
		moveActive,
		type LocalPlace,
		unavailableNames,
		type PaletteRow
	} from '#lib/palette/model.ts';
	import { paletteSearch, type PaletteSearch } from '#lib/palette/search.svelte.ts';
	import { connection } from '#lib/shell/online.svelte.ts';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * The Ctrl+K palette: a search field over live results (folders, files, one
	 * group per component) and the commands. The focus stays in the field the
	 * whole time; the arrow keys move a cursor over the rows, announced to
	 * screen readers by `aria-activedescendant`. On a phone it is a full-screen
	 * sheet. Loaded on first use (see PaletteHost).
	 */
	let { search = paletteSearch }: { search?: PaletteSearch } = $props();

	let input = $state<HTMLInputElement | null>(null);
	/**
	 * The cursor: the key of the row Enter opens, null for the first row. It is
	 * a key, not an index, so the server's rows arriving (or the commands moving
	 * down) leave it on the same row.
	 */
	let activeKey = $state<string | null>(null);
	/** Set when a row was chosen: the focus is not given back to what opened the palette. */
	let chosen = false;

	const onExplorer = $derived(EXPLORER_ROUTES.includes(page.route.id));
	const commands = $derived(
		paletteCommands({
			onExplorer,
			mayChange: explorer.mayChange,
			mayUpload: explorer.mayUpload,
			uploadRoot: personalRoot(spaces.list),
			added: session.addons
		})
	);
	/** What is on screen is searched at once, before (and whatever) the server says. */
	const local = $derived.by((): LocalPlace[] => {
		const space = explorer.space;
		// Only a loaded folder is a place worth offering: a folder that is gone (or
		// not yet loaded) would list rows that lead to a 404.
		if (!onExplorer || !space || explorer.status !== 'ready' || search.query.trim() === '') {
			return [];
		}
		const trail = explorer.path.map((item) => item.name);
		const here = [explorer.rootLabel, ...trail].join(' / ');
		const base = { spaceId: space.id, spaceKind: space.kind };
		const above = explorer.path.map((item, i): LocalPlace => ({
			...base,
			id: item.id,
			name: item.name,
			isDir: true,
			kind: 'folder',
			parentId: i === 0 ? null : explorer.path[i - 1].id,
			detail: [explorer.rootLabel, ...trail.slice(0, i)].join(' / ')
		}));
		// A new folder's provisional row has no page yet: it is not a place.
		const inside = files.entries
			.filter((entry) => !isProvisional(entry.id))
			.map((entry): LocalPlace => ({
				...base,
				id: entry.id,
				name: entry.name,
				isDir: entry.kind === 'folder',
				kind: entry.kind,
				parentId: entry.parentId,
				detail: here
			}));
		return [...inside, ...above];
	});
	const groups = $derived(
		buildGroups({
			local,
			response: search.response,
			query: search.query,
			commands,
			added: session.addons,
			labels: {
				folders: palette_group_folders(),
				files: palette_group_files(),
				commands: palette_group_commands(),
				myFiles: nav_my_files()
			}
		})
	);
	const rows = $derived(flatRows(groups));
	const cursor = $derived.by(() => {
		if (rows.length === 0) return -1;
		const kept = activeKey === null ? -1 : rows.findIndex((row) => row.key === activeKey);
		return kept >= 0 ? kept : 0;
	});
	const optionId = (index: number) => `palette-option-${index}`;
	/** The index of each row, so a group can number its options. */
	const indexOf = $derived(new Map(rows.map((row, index) => [row.key, index])));

	const searchable = $derived(isSearchable(search.query));
	/** What the search found, apart from the commands. */
	const found = $derived(rows.filter((row) => row.action.type !== 'command').length);
	const missing = $derived(unavailableNames(search.response, session.addons));
	const hasMore = $derived(search.response?.nextCursor != null);

	// Closing forgets the query and the answer: the next opening starts clean.
	$effect(() => {
		if (!shell.paletteOpen) {
			search.reset();
			activeKey = null;
		}
	});

	// The network coming back runs the search that was waiting for it.
	$effect(() => {
		if (connection.online && search.status === 'offline') search.retry();
	});

	// The row under the cursor stays on screen.
	$effect(() => {
		if (cursor < 0) return;
		void tick().then(() =>
			document.getElementById(optionId(cursor))?.scrollIntoView({ block: 'nearest' })
		);
	});

	function activate(row: PaletteRow): void {
		chosen = true;
		shell.paletteOpen = false;
		const { action } = row;
		// The helpers resolve the routes; an addon's path is checked by `addonPath`.
		/* eslint-disable svelte/no-navigation-without-resolve */
		switch (action.type) {
			case 'folder':
				void goto(folderHref(action.node.id));
				break;
			case 'file':
				void goto(
					openFileHref(
						{ id: action.node.spaceId, kind: action.node.spaceKind },
						action.node
					)
				);
				break;
			case 'addon':
				void goto(action.path);
				break;
			case 'command':
				void action.command.run();
				break;
		}
		/* eslint-enable svelte/no-navigation-without-resolve */
	}

	function onkeydown(event: KeyboardEvent): void {
		if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
			event.preventDefault();
			const next = moveActive(cursor, rows.length, event.key === 'ArrowDown' ? 1 : -1);
			activeKey = rows[next]?.key ?? null;
		} else if (event.key === 'Enter') {
			// Enter that picks a word of an input method is not "open".
			if (event.isComposing) return;
			event.preventDefault();
			if (cursor >= 0) activate(rows[cursor]);
		} else if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
			event.preventDefault();
			shell.paletteOpen = false;
		}
	}

	function oninput(event: Event & { currentTarget: HTMLInputElement }): void {
		search.setQuery(event.currentTarget.value);
		activeKey = null;
	}

	const mac = typeof navigator !== 'undefined' && /mac|iphone|ipad/i.test(navigator.platform);
</script>

<Dialog.Root bind:open={shell.paletteOpen}>
	<Dialog.Content
		showCloseButton={shell.isPhone}
		onOpenAutoFocus={(event) => {
			event.preventDefault();
			chosen = false;
			input?.focus();
		}}
		onCloseAutoFocus={(event) => {
			if (chosen) event.preventDefault();
		}}
		class={cn(
			'gap-0 overflow-hidden p-0 sm:p-0',
			shell.isPhone
				? 'top-0 left-0 flex h-dvh max-w-none translate-x-0 translate-y-0 flex-col rounded-none sm:max-w-none'
				: 'top-[12vh] max-w-[calc(100%-2rem)] translate-y-0 sm:max-w-2xl'
		)}
	>
		<Dialog.Title class="sr-only">{palette_title()}</Dialog.Title>
		<Dialog.Description class="sr-only">{palette_description()}</Dialog.Description>

		<div
			class={cn(
				'flex h-14 shrink-0 items-center gap-3 border-b px-4',
				shell.isPhone && 'pe-14'
			)}
		>
			<SearchIcon class="size-[18px] shrink-0 text-muted-foreground" aria-hidden="true" />
			<input
				bind:this={input}
				type="text"
				role="combobox"
				aria-label={palette_input_label()}
				aria-autocomplete="list"
				aria-expanded="true"
				aria-controls="palette-listbox"
				aria-activedescendant={cursor >= 0 ? optionId(cursor) : undefined}
				placeholder={palette_placeholder()}
				value={search.query}
				autocomplete="off"
				autocapitalize="off"
				spellcheck="false"
				enterkeyhint="go"
				class="h-full min-w-0 flex-1 bg-transparent text-base outline-none placeholder:text-muted-foreground"
				{oninput}
				{onkeydown}
			/>
			{#if search.status === 'loading'}
				<LoaderCircleIcon
					class="size-4 shrink-0 animate-spin text-muted-foreground motion-reduce:animate-none"
					aria-hidden="true"
				/>
			{/if}
		</div>

		<div
			class={cn(
				'min-h-0 overflow-y-auto p-2',
				shell.isPhone ? 'flex-1' : 'max-h-[min(26rem,60vh)]'
			)}
		>
			<!-- What is happening, said aloud: the count, or that it is loading. -->
			<div role="status" class="sr-only">
				{#if search.status === 'loading'}
					{palette_loading()}
				{:else if search.status === 'ready'}
					{results_count({ count: found })}
				{/if}
			</div>

			{#if !searchable}
				<p class="px-2 pt-1 pb-2 text-sm text-muted-foreground">{palette_short()}</p>
			{:else if search.status === 'offline'}
				<p role="alert" class="px-2 pt-1 pb-2 text-sm text-muted-foreground">
					{palette_offline()}
				</p>
			{:else if search.status === 'error'}
				<div role="alert" class="flex items-center gap-3 px-2 pt-1 pb-2">
					<p class="min-w-0 flex-1 text-sm text-destructive">{palette_error()}</p>
					<Button variant="secondary" size="sm" onclick={() => search.retry()}>
						{action_retry()}
					</Button>
				</div>
			{:else if search.status === 'loading' && search.response === null && rows.length === 0}
				<div class="grid gap-1 px-1 pb-2" aria-hidden="true">
					{#each [0, 1, 2] as n (n)}
						<Skeleton class="h-11 w-full" />
					{/each}
				</div>
			{:else if search.status === 'ready' && found === 0}
				<div class="px-2 pt-2 pb-3">
					<!-- A command that matches is listed below: only the files and folders are empty. -->
					<p class="font-semibold">
						{#if rows.length > 0}
							{palette_empty_files_title({ query: search.query.trim() })}
						{:else}
							{palette_empty_title({ query: search.query.trim() })}
						{/if}
					</p>
					<p class="text-sm text-muted-foreground">{palette_empty_hint()}</p>
				</div>
			{/if}

			<div id="palette-listbox" role="listbox" aria-label={palette_results_label()}>
				{#each groups as group (group.id)}
					<div role="group" aria-labelledby="palette-group-{group.id}" class="pb-1">
						<div
							id="palette-group-{group.id}"
							class="px-2 pt-2 pb-1 text-xs font-semibold tracking-wide text-muted-foreground uppercase"
						>
							{group.label}
						</div>
						{#each group.rows as row (row.key)}
							{const index = $derived(indexOf.get(row.key) ?? 0)}
							<!-- The focus stays in the field: a pointer press must not take it. -->
							<div
								id={optionId(index)}
								role="option"
								tabindex="-1"
								aria-selected={index === cursor}
								data-active={index === cursor ? '' : undefined}
								class="flex min-h-11 cursor-pointer items-center gap-3 rounded-md px-2 py-1.5 data-active:bg-accent"
								onmousedown={(event) => event.preventDefault()}
								onpointermove={() => (activeKey = row.key)}
								onclick={() => activate(row)}
								onkeydown={() => {}}
							>
								{#if row.fileKind}
									<FileIcon kind={row.fileKind} class="size-9" />
								{:else if row.icon}
									{const Icon = $derived(row.icon)}
									<span
										aria-hidden="true"
										class={cn(
											'grid size-9 shrink-0 place-items-center rounded-md',
											row.action.type === 'command'
												? 'bg-secondary text-muted-foreground'
												: 'bg-primary-soft text-primary-ink'
										)}
									>
										<Icon class="size-[18px]" aria-hidden="true" />
									</span>
								{/if}
								<span class="min-w-0 flex-1">
									<span class="block truncate font-medium">{row.label}</span>
									{#if row.detail}
										<span class="block truncate text-sm text-muted-foreground">
											{row.detail}
										</span>
									{/if}
								</span>
							</div>
						{/each}
					</div>
				{/each}
			</div>

			{#if hasMore}
				<p class="px-2 pt-1 pb-2 text-sm text-muted-foreground">{palette_more()}</p>
			{/if}
			{#if missing.length > 0}
				<p role="status" class="px-2 pt-1 pb-2 text-sm text-warning">
					{palette_unavailable({ names: missing.join(', ') })}
				</p>
			{/if}
		</div>

		{#if !shell.isPhone}
			<div
				class="flex shrink-0 items-center gap-4 border-t px-4 py-2 text-xs text-muted-foreground"
				aria-hidden="true"
			>
				<span>
					<kbd class="rounded-sm border bg-secondary px-1.5 py-0.5 font-sans">↑↓</kbd>
					{palette_footer_move()}
				</span>
				<span>
					<kbd class="rounded-sm border bg-secondary px-1.5 py-0.5 font-sans">↵</kbd>
					{palette_footer_open()}
				</span>
				<span>
					<kbd class="rounded-sm border bg-secondary px-1.5 py-0.5 font-sans">Esc</kbd>
					{palette_footer_close()}
				</span>
				<span class="ms-auto">
					<kbd class="rounded-sm border bg-secondary px-1.5 py-0.5 font-sans">
						{mac ? '⌘K' : 'Ctrl K'}
					</kbd>
				</span>
			</div>
		{/if}
	</Dialog.Content>
</Dialog.Root>

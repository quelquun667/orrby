<script lang="ts">
	import LinkIcon from '@lucide/svelte/icons/link';
	import PaperclipIcon from '@lucide/svelte/icons/paperclip';
	import StarIcon from '@lucide/svelte/icons/star';
	import { openEntry, pick } from '#lib/files/actions.ts';
	import { clipboard } from '#lib/files/clipboard.svelte.ts';
	import { DRAG_TYPE, drag, dropZone, rowTarget } from '#lib/files/drag.svelte.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import {
		exactDate,
		infoLabel,
		placeLabel,
		relativeDate,
		sizeLabel
	} from '#lib/files/labels.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import {
		clip_menu_cut_flag,
		flag_linked,
		flag_shared,
		flag_starred,
		nav_my_files
	} from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';
	import FileIcon from './FileIcon.svelte';
	import FileThumb from './FileThumb.svelte';

	/*
	 * One row of the file list. Its context menu belongs to the list (one menu
	 * for every row, FileList.svelte). In a long list only the rows near the
	 * screen are drawn: `at` puts the row at its offset, and `position` and
	 * `count` tell assistive technologies where it stands in the whole list.
	 */
	let {
		entry,
		layout,
		at: box,
		position,
		count,
		tabbable = true
	}: {
		entry: FileEntry;
		layout: 'rows' | 'tiles';
		at?: { top: number; left: number; width?: number };
		position?: number;
		count?: number;
		/** False for all rows but one in a list: Tab goes through the list as one stop. */
		tabbable?: boolean;
	} = $props();

	const selected = $derived(
		files.checkedIds.size > 0 ? files.checkedIds.has(entry.id) : files.selectedId === entry.id
	);
	const leaving = $derived(files.isLeaving(entry.id));
	// Cut, waiting for a Paste (Orrby's clipboard): half strength, and said to screen readers.
	const cut = $derived(clipboard.isCut(entry.id));
	const arrived = $derived(files.arrivedId === entry.id);
	const now = new Date();
	const isFolder = $derived(entry.kind === 'folder');
	// In a collection (recent files, favorites): where the entry is, under its name.
	const place = $derived(explorer.places[entry.id]);
	const where = $derived(place ? placeLabel(place, nav_my_files()) : '');

	/*
	 * A folder is also a place to drop: a row moves into it, files are sent
	 * into it. A file is not: it has no zone, what is dropped on it goes on to
	 * the page's (#174: one zone less per row to set up).
	 */
	// A passage (#321) takes nothing: no row moves into it, no file is sent into it.
	const moveTarget = $derived(entry.passage ? null : rowTarget(entry, explorer.path));
	const uploadTarget = $derived(
		entry.passage ? null : { spaceId: entry.spaceId, parentId: entry.id }
	);
	const zone = $derived({
		key: `row:${entry.id}`,
		// The gate of the past (#219) comes first.
		move: explorer.mayChange ? moveTarget : null,
		upload: explorer.mayUpload ? uploadTarget : null
	});
	const dropTarget = $derived(isFolder && drag.over?.key === `row:${entry.id}`);
	// Once for the row, whichever of its two places shows it (phone or wide screen).
	const modified = $derived(relativeDate(entry.modifiedAt, now));

	function open() {
		openEntry(entry);
	}

	/*
	 * A click puts the focus on the row before it is a click: pointerdown, then
	 * focus, then click. Focus picks the row (that is how the arrow keys select),
	 * which would take the row for the anchor of a range, or for the one to
	 * toggle, before Ctrl or Shift click read it. A press with one of those keys
	 * leaves the choice to the click.
	 */
	let modifiedPress = false;

	function onpointerdown(event: PointerEvent) {
		modifiedPress = event.ctrlKey || event.metaKey || event.shiftKey;
	}

	function onpointerend() {
		modifiedPress = false;
	}

	function onfocus() {
		if (!modifiedPress) files.focusRow(entry.id);
	}

	/** Enter opens the row that has the focus; Space keeps selecting it, as a button does. */
	function onkeydown(event: KeyboardEvent) {
		if (event.key !== 'Enter' || event.ctrlKey || event.metaKey || event.altKey) return;
		event.preventDefault();
		open();
	}

	function ondragstart(event: DragEvent) {
		if (!event.dataTransfer) return;
		drag.entry = entry;
		event.dataTransfer.setData(DRAG_TYPE, entry.id);
		event.dataTransfer.effectAllowed = 'move';
	}

	function ondragend() {
		drag.entry = null;
		drag.over = null;
	}
</script>

{#snippet flags()}
	{#if entry.starred}
		<StarIcon
			class="size-3.5 shrink-0 text-muted-foreground"
			role="img"
			aria-label={flag_starred()}
		/>
	{/if}
	{#if entry.linkedByMe}
		<PaperclipIcon
			class="size-3.5 shrink-0 text-muted-foreground"
			role="img"
			aria-label={flag_linked()}
			data-testid="linked-badge"
		/>
	{/if}
	{#if entry.shared}
		<LinkIcon
			class="size-3.5 shrink-0 text-muted-foreground"
			role="img"
			aria-label={flag_shared()}
		/>
	{/if}
{/snippet}

<li
	data-arrived={arrived || undefined}
	draggable={explorer.mayChange}
	{ondragstart}
	{ondragend}
	{@attach isFolder && dropZone(() => zone)}
	class={cn(
		'transition-[opacity,translate] duration-200 ease-out motion-reduce:transition-opacity',
		// A long press opens the menu: the browser's own text-selection callout must stay out of it.
		'pointer-coarse:select-none pointer-coarse:[-webkit-touch-callout:none]',
		layout === 'rows' && 'mt-0.5',
		// A cut row waits at half strength for its Paste.
		cut && 'opacity-50',
		leaving && 'pointer-events-none -translate-x-4 opacity-0 motion-reduce:translate-x-0',
		box && 'absolute'
	)}
	style:top={box ? `${box.top}px` : undefined}
	style:left={box ? `${box.left}px` : undefined}
	style:width={box ? (box.width === undefined ? '100%' : `${box.width}px`) : undefined}
	aria-posinset={position}
	aria-setsize={count}
>
	{#if layout === 'rows'}
		<!-- svelte-ignore a11y_role_supports_aria_props_implicit -->
		<button
			type="button"
			aria-pressed={selected}
			data-file-row
			tabindex={tabbable ? 0 : -1}
			data-entry-id={entry.id}
			aria-description={cut ? clip_menu_cut_flag() : undefined}
			data-drop={dropTarget}
			onclick={(event) => pick(entry.id, event)}
			ondblclick={open}
			{onkeydown}
			{onfocus}
			{onpointerdown}
			onpointerup={onpointerend}
			onpointercancel={onpointerend}
			class="grid h-14 w-full cursor-pointer grid-cols-[minmax(0,1fr)] items-center gap-x-4 rounded-md px-2.5 text-start transition-colors duration-(--duration-fast) hover:bg-accent aria-pressed:bg-primary-soft data-[drop=true]:bg-primary-soft data-[drop=true]:ring-2 data-[drop=true]:ring-primary md:h-12 md:grid-cols-[minmax(0,1fr)_100px_120px]"
		>
			<span class="flex min-w-0 items-center gap-3">
				<FileIcon
					kind={entry.kind}
					class="size-10 rounded-lg md:size-8 md:rounded-md"
					iconClass="size-5 md:size-[18px]"
				/>
				<span class="flex min-w-0 flex-col md:flex-row md:items-center md:gap-2">
					<span
						class={cn(
							'truncate',
							entry.kind === 'folder' ? 'font-semibold' : 'font-medium'
						)}
						title={entry.name}
					>
						{entry.name}
					</span>
					<span class="flex items-center gap-1.5 md:contents">
						<span class="truncate text-sm text-muted-foreground md:hidden">
							{where || infoLabel(entry)}, {modified}
						</span>
						{@render flags()}
					</span>
					{#if where}
						<span
							class="truncate text-sm text-muted-foreground max-md:hidden"
							title={where}
							data-place
						>
							{where}
						</span>
					{/if}
				</span>
			</span>
			<span class="hidden text-end text-sm text-muted-foreground tabular-nums md:block">
				{sizeLabel(entry)}
			</span>
			<span
				class="hidden text-sm text-muted-foreground tabular-nums md:block"
				title={entry.modifiedAt ? exactDate(entry.modifiedAt) : undefined}
			>
				{modified}
			</span>
		</button>
	{:else}
		<!-- svelte-ignore a11y_role_supports_aria_props_implicit -->
		<button
			type="button"
			aria-pressed={selected}
			data-file-row
			tabindex={tabbable ? 0 : -1}
			data-entry-id={entry.id}
			aria-description={cut ? clip_menu_cut_flag() : undefined}
			data-drop={dropTarget}
			onclick={(event) => pick(entry.id, event)}
			ondblclick={open}
			{onkeydown}
			{onfocus}
			{onpointerdown}
			onpointerup={onpointerend}
			onpointercancel={onpointerend}
			class="flex w-full cursor-pointer flex-col overflow-hidden rounded-lg border bg-card text-start transition-colors duration-(--duration-fast) hover:border-border-strong hover:bg-accent aria-pressed:border-primary aria-pressed:bg-primary-soft data-[drop=true]:border-primary data-[drop=true]:bg-primary-soft data-[drop=true]:ring-2 data-[drop=true]:ring-primary"
		>
			<FileThumb {entry} class="h-22 w-full" />
			<span class="flex min-w-0 items-center gap-1.5 px-3 pt-2.5">
				<span
					class={cn(
						'truncate',
						entry.kind === 'folder' ? 'font-semibold' : 'font-medium'
					)}
					title={entry.name}
				>
					{entry.name}
				</span>
				{@render flags()}
			</span>
			<span class="px-3 pb-3 text-sm text-muted-foreground tabular-nums">
				{infoLabel(entry)}
			</span>
		</button>
	{/if}
</li>

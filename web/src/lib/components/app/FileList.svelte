<script lang="ts" module>
	/*
	 * The line height measured last, by layout: a place opened next starts
	 * from it, without reading a row's height again before its first frame
	 * (a read there makes the browser lay out the new rows at once, #174).
	 */
	let lastMeasured: { key: string; stride: number } | null = null;
</script>

<script lang="ts">
	import ArrowUpIcon from '@lucide/svelte/icons/arrow-up';
	import { flushSync, tick, untrack } from 'svelte';
	import { page } from '$app/state';
	import * as ContextMenu from '#lib/components/ui/context-menu/index.ts';
	import { keepsBrowserMenu } from '#lib/files/empty-menu.ts';
	import { nextSort, type FileEntry, type SortKey } from '#lib/files/model.ts';
	import { drag } from '#lib/files/drag.svelte.ts';
	import { explorer, files, isProvisional, rowKey } from '#lib/files/explorer.svelte.ts';
	import { EXPLORER_ROUTES } from '#lib/files/nav.ts';
	import {
		TILE_GAP,
		VIRTUAL_MIN,
		gridColumns,
		itemBox,
		listHeight,
		mountedIndexes,
		visibleRange
	} from '#lib/files/virtual.ts';
	import {
		col_modified,
		col_name,
		explorer_loading,
		col_size,
		sort_by_date,
		sort_by_name,
		sort_by_size,
		sort_columns_label,
		recent_loading_more,
		recent_more,
		sort_order_asc,
		sort_order_desc
	} from '#lib/paraglide/messages.js';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { fileErrorMessage } from '#lib/files/errors.ts';
	import { afterPaint, whenIdle } from '#lib/shell/idle.ts';
	import {
		arrowTarget,
		inFileArea,
		inOverlay,
		shortcutApplies,
		shortcutFor
	} from '#lib/shell/keys.ts';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { cn } from '#lib/utils.ts';
	import EmptyMenu from './EmptyMenu.svelte';
	import EmptyState from './EmptyState.svelte';
	import FileItem from './FileItem.svelte';
	import FileMenu from './FileMenu.svelte';

	const COLUMNS: { key: SortKey; label: () => string; action: () => string; end?: boolean }[] = [
		{ key: 'name', label: col_name, action: sort_by_name },
		{ key: 'size', label: col_size, action: sort_by_size, end: true },
		{ key: 'date', label: col_modified, action: sort_by_date }
	];

	const list = $derived(shell.view === 'list');
	const layout = $derived<'rows' | 'tiles'>(list ? 'rows' : 'tiles');

	function more() {
		explorer.loadMore().catch((error) => toast.error(fileErrorMessage(error)));
	}

	/** What a click on the column does, with the order it will give. */
	function actionLabel(column: (typeof COLUMNS)[number]): string {
		const { direction } = nextSort(files.sort, column.key);
		return (direction === 'asc' ? sort_order_asc : sort_order_desc)({
			action: column.action()
		});
	}

	/*
	 * A long folder (issue #174) draws only the rows near the screen: from
	 * VIRTUAL_MIN rows on, each row is placed at its offset in a box as tall
	 * as the whole list, and scrolling swaps the rows that are drawn. The row
	 * that has the focus, the selected row, the dragged row and the row of the
	 * open menu stay drawn wherever they are, so the focus, the drag and the
	 * menu never lose their element. A shorter list is drawn as before.
	 */
	const virtual = $derived(files.visible.length >= VIRTUAL_MIN);
	const indexById = $derived(new Map(files.visible.map((entry, index) => [entry.id, index])));

	let listEl = $state<HTMLElement | null>(null);
	/** The part of the list on screen, in pixels from the top of its first row. */
	let view = $state({ top: 0, bottom: typeof window === 'undefined' ? 900 : window.innerHeight });
	/** The width the tiles share, and the list's own padding (the tiles' margin). */
	let width = $state(0);
	let pad = $state({ top: 0, left: 0 });
	/** The height of one line as drawn, once a row is there to be measured. */
	let measured = $state<{ key: string; stride: number } | null>(lastMeasured);
	let focusedId = $state<string | null>(null);
	/** The row an arrow key goes to, kept drawn until it has the focus. */
	let pendingId = $state<string | null>(null);

	const strideKey = $derived(`${layout}:${shell.isPhone}`);
	// Before the first measure: h-12 (h-14 on a phone) and the mt-0.5 above; a tile is about 158 px.
	const stride = $derived(
		measured?.key === strideKey
			? measured.stride
			: layout === 'rows'
				? shell.isPhone
					? 58
					: 50
				: 158 + TILE_GAP
	);
	const grid = $derived(
		layout === 'tiles' ? gridColumns(width) : { columns: 1, columnWidth: width }
	);
	const gap = $derived(layout === 'tiles' ? TILE_GAP : 0);
	/*
	 * A place just opened draws the rows on screen only; the screen above and
	 * below it is drawn once that first frame is painted and the browser is
	 * idle (or the list scrolled), so the folder shows up sooner and
	 * scrolling still finds its rows drawn (#174).
	 */
	let widenedFor = $state(-1);
	const overscan = $derived(widenedFor === explorer.place ? 1 : 0);
	$effect(() => {
		const place = explorer.place;
		if (!virtual || widenedFor === place) return;
		// Once painted, and when the browser has a moment: the frame after it stays light.
		let cancelIdle = () => {};
		const cancelPaint = afterPaint(() => {
			cancelIdle = whenIdle(() => (widenedFor = place), 300);
		});
		return () => {
			cancelPaint();
			cancelIdle();
		};
	});
	const range = $derived(
		virtual
			? visibleRange({
					top: view.top,
					bottom: view.bottom,
					stride,
					columns: grid.columns,
					count: files.visible.length,
					overscan
				})
			: { start: 0, end: 0 }
	);
	// Plain numbers: scrolling within the same rows draws nothing again.
	const start = $derived(range.start);
	const end = $derived(range.end);

	let menuOpen = $state(false);
	/** The row the menu was opened on; the menu is drawn once one was asked for. */
	let menuEntry = $state.raw<FileEntry | null>(null);
	/** What the menu is about: a row, or the empty part of the list (#98). */
	let menuKind = $state<'row' | 'empty'>('row');
	let menuCandidate: FileEntry | null = null;
	/** What had the focus when the menu of the empty part opened, to give it back. */
	let emptyOpener: HTMLElement | null = null;
	/** The element the menu is opened on in a folder with nothing in it (the list's own is `scroller`). */
	let emptyZone = $state<HTMLElement | null>(null);

	const mounted = $derived.by(() => {
		if (!virtual) return [];
		const keep: number[] = [];
		for (const id of [
			focusedId,
			pendingId,
			files.selectedId,
			drag.entry?.id ?? null,
			menuOpen && menuKind === 'row' ? (menuEntry?.id ?? null) : null
		]) {
			const index = id === null ? undefined : indexById.get(id);
			if (index !== undefined) keep.push(index);
		}
		return mountedIndexes({ start, end }, keep, files.visible.length);
	});

	/** The rows to draw, by index: the whole list, or in a long one the rows near the screen. */
	const drawn = $derived(virtual ? mounted : files.visible.map((_, index) => index));

	/*
	 * One row of the list is in the Tab order (a "roving" tab stop): Tab leaves
	 * the list from it, the arrow keys move inside. It is the row that has the
	 * focus, else the selected row, else the first row drawn: always a row that
	 * is in the page, whatever part of a long list is on screen.
	 */
	const tabStopId = $derived.by(() => {
		for (const id of [focusedId, files.selectedId]) {
			// The focused and the selected rows are always drawn (see `mounted`).
			if (id !== null && indexById.has(id)) return id;
		}
		const first = drawn[0];
		return first === undefined ? null : files.visible[first].id;
	});

	function boxOf(index: number): { top: number; left: number; width?: number } {
		const { top, left } = itemBox(index, { ...grid, stride, gap });
		return layout === 'tiles'
			? { top: pad.top + top, left: pad.left + left, width: grid.columnWidth }
			: { top, left: 0 };
	}

	/** Reads which part of the list is on screen, whichever element scrolls (the list or the page). */
	function measureView() {
		const ul = listEl;
		if (!ul) return;
		const rect = ul.getBoundingClientRect();
		const clip = ul.parentElement?.getBoundingClientRect();
		let clipTop = Math.max(0, clip?.top ?? 0);
		let clipBottom = Math.min(window.innerHeight, clip?.bottom ?? window.innerHeight);
		// No layout (a test page): the window stands for the screen.
		if (!(clipBottom > clipTop)) [clipTop, clipBottom] = [0, window.innerHeight];
		const top = clipTop - rect.top - pad.top;
		const bottom = clipBottom - rect.top - pad.top;
		if (top !== view.top || bottom !== view.bottom) view = { top, bottom };
	}

	/*
	 * The list stays on screen from one place to the next (#199): a new place
	 * starts at its top, as a list drawn anew did. The part on screen moves to
	 * the top before the rows are drawn (so the right rows are drawn), and the
	 * scroll is put back once they are, before the frame is painted.
	 */
	let scroller = $state<HTMLElement | null>(null);
	/** The list was scrolled down (read from its scroll events, not from the layout). */
	let scrolled = false;
	/** A new place was put back at its top: its scroll event is not someone scrolling. */
	let rewinding = false;
	let rewind = false;
	let shownPlace = untrack(() => explorer.place);
	$effect.pre(() => {
		const place = explorer.place;
		if (place === shownPlace) return;
		shownPlace = place;
		if (!scrolled) return;
		scrolled = false;
		rewind = true;
		untrack(() => {
			const height = view.bottom - view.top;
			view = { top: -pad.top, bottom: height - pad.top };
		});
	});
	$effect(() => {
		void explorer.place;
		if (!rewind) return;
		rewind = false;
		const element = untrack(() => scroller);
		if (!element) return;
		rewinding = true;
		element.scrollTop = 0;
	});

	function onListScroll(event: Event) {
		scrolled = (event.currentTarget as HTMLElement).scrollTop > 0;
	}

	function measureBox() {
		const ul = listEl;
		if (!ul) return;
		const style = getComputedStyle(ul);
		const left = parseFloat(style.paddingLeft) || 0;
		const top = parseFloat(style.paddingTop) || 0;
		if (left !== pad.left || top !== pad.top) pad = { top, left };
		width = Math.max(0, ul.clientWidth - left - (parseFloat(style.paddingRight) || 0));
		measureView();
	}

	$effect(() => {
		if (!virtual || !listEl) return;
		const ul = listEl;
		let frame = 0;
		const onscroll = () => {
			// Scrolling: the first frame is long painted, the margin is drawn at once.
			// Not when a new place is put back at its top: its first frame is the one to paint.
			if (rewinding) rewinding = false;
			else widenedFor = explorer.place;
			if (frame) return;
			frame = requestAnimationFrame(() => {
				frame = 0;
				measureView();
			});
		};
		const observer = new ResizeObserver(measureBox);
		observer.observe(ul);
		if (ul.parentElement) observer.observe(ul.parentElement);
		measureBox();
		// Scroll events do not bubble: a capture listener on the window hears every one.
		window.addEventListener('scroll', onscroll, { capture: true, passive: true });
		window.addEventListener('resize', onscroll);
		return () => {
			observer.disconnect();
			window.removeEventListener('scroll', onscroll, { capture: true });
			window.removeEventListener('resize', onscroll);
			if (frame) cancelAnimationFrame(frame);
		};
	});

	/*
	 * The line height as drawn (the phone rows are taller). Measured once for
	 * each layout, whichever place shows it (#174).
	 */
	$effect(() => {
		if (!virtual || !listEl || mounted.length === 0 || measured?.key === strideKey) return;
		const row = listEl.querySelector('li');
		const height = row?.offsetHeight ?? 0;
		if (!row || height === 0) return;
		const next =
			layout === 'rows'
				? height + (parseFloat(getComputedStyle(row).marginTop) || 0)
				: height + TILE_GAP;
		// Kept even when it matches the first guess: it is not measured again.
		measured = lastMeasured = { key: strideKey, stride: next };
	});

	function rowElement(id: string): HTMLElement | null {
		return listEl?.querySelector<HTMLElement>(`[data-entry-id="${CSS.escape(id)}"]`) ?? null;
	}

	// A row picked from elsewhere (a new folder, ?open=, the viewer) comes on screen.
	let shownFor: string | null = null;
	$effect(() => {
		const id = files.selectedId;
		if (id === null) shownFor = null;
		if (!virtual || id === null || id === shownFor || !indexById.has(id)) return;
		shownFor = id;
		void tick().then(() => rowElement(id)?.scrollIntoView({ block: 'nearest' }));
	});

	/** The arrow keys of a long list: the next row may not be drawn yet. */
	function moveFocus(key: 'up' | 'down' | 'left' | 'right') {
		const active = document.activeElement as HTMLElement | null;
		const row = active?.closest<HTMLElement>('[data-file-row]');
		const id = row?.dataset.entryId ?? (active === document.body ? files.selectedId : null);
		const current = id === null ? -1 : (indexById.get(id) ?? -1);
		const columns = layout === 'tiles' ? grid.columns : 1;
		const next = arrowTarget(key, current, files.visible.length, columns);
		if (next === null) return;
		const nextId = files.visible[next].id;
		// Drawn now, not at the next tick: a held key must not skip a beat.
		pendingId = nextId;
		flushSync();
		const target = rowElement(nextId);
		target?.focus();
		target?.scrollIntoView({ block: 'nearest' });
		if (pendingId === nextId) pendingId = null;
	}

	// Ahead of the shell's own arrow keys, which only know the rows that are drawn.
	$effect(() => {
		if (!virtual) return;
		const onkeydown = (event: KeyboardEvent) => {
			const shortcut = shortcutFor({
				key: event.key,
				ctrlKey: event.ctrlKey,
				metaKey: event.metaKey,
				altKey: event.altKey,
				shiftKey: event.shiftKey,
				defaultPrevented: event.defaultPrevented,
				target: event.target,
				modalOpen:
					document.querySelector(
						'[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"]'
					) !== null
			});
			if (
				(shortcut !== 'up' &&
					shortcut !== 'down' &&
					shortcut !== 'left' &&
					shortcut !== 'right') ||
				!shortcutApplies(shortcut, EXPLORER_ROUTES.includes(page.route.id))
			)
				return;
			event.preventDefault();
			moveFocus(shortcut);
		};
		window.addEventListener('keydown', onkeydown, true);
		return () => window.removeEventListener('keydown', onkeydown, true);
	});

	function onfocusin(event: FocusEvent) {
		const row = (event.target as HTMLElement).closest<HTMLElement>('[data-file-row]');
		focusedId = row?.dataset.entryId ?? null;
	}

	function onfocusout(event: FocusEvent) {
		const to = event.relatedTarget;
		if (!(to instanceof Node) || !listEl?.contains(to)) focusedId = null;
	}

	/**
	 * What a right click or a long press opens: the menu of the row under it
	 * (kept as the candidate), the menu of the empty part of the list, or
	 * nothing (a text field keeps the browser's menu, a phone has no menu of
	 * the empty part, a new folder the server has not made yet has nothing to
	 * act on).
	 */
	function menuTarget(event: Event): 'row' | 'empty' | null {
		menuCandidate = null;
		if (keepsBrowserMenu(event.target)) return null;
		const row = (event.target as Element | null)?.closest?.<HTMLElement>('[data-entry-id]');
		const id = row?.dataset.entryId;
		if (id) {
			const index = isProvisional(id) ? undefined : indexById.get(id);
			if (index === undefined) return null;
			menuCandidate = files.visible[index];
			return 'row';
		}
		return shell.isPhone ? null : 'empty';
	}

	/** The menu trigger's props, on the whole list area: a right click or a long press on a row opens it. */
	function triggerProps(props: Record<string, unknown>): Record<string, unknown> {
		// The list itself takes no focus: a click between tiles leaves it on the page, as before.
		const { tabindex, oncontextmenu, onpointerdown, ...rest } = props as {
			tabindex?: number;
			oncontextmenu: (event: MouseEvent) => void;
			onpointerdown: (event: PointerEvent) => void;
		};
		void tabindex;
		return {
			...rest,
			oncontextmenu: (event: MouseEvent) => {
				if (menuTarget(event) !== null) oncontextmenu(event);
			},
			onpointerdown: (event: PointerEvent) => {
				// A long press opens the menu of a row only: the empty part has none on a phone.
				if (menuTarget(event) === 'row') onpointerdown(event);
			}
		};
	}

	function onOpenChange(open: boolean) {
		if (!open) return;
		menuKind = menuCandidate ? 'row' : 'empty';
		if (menuCandidate) menuEntry = menuCandidate;
		else {
			const active = document.activeElement;
			emptyOpener = active instanceof HTMLElement && active !== document.body ? active : null;
		}
	}

	/*
	 * The Menu key and Shift+F10 open the menu of the row that has the focus,
	 * or of the empty part (at the top left of the list) when it is nowhere in
	 * particular. The browser would send a contextmenu event itself, from a
	 * place of its own choosing: the key is taken here, and the same event is
	 * sent from the row or the list.
	 */
	$effect(() => {
		const onkeydown = (event: KeyboardEvent) => {
			if (event.key !== 'ContextMenu' && !(event.key === 'F10' && event.shiftKey)) return;
			if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey) return;
			if (
				keepsBrowserMenu(event.target) ||
				inOverlay(event.target) ||
				!inFileArea(event.target)
			)
				return;
			if (
				document.querySelector(
					'[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"]'
				)
			)
				return;
			const row = (event.target as Element | null)?.closest?.<HTMLElement>('[data-file-row]');
			const zone = row ?? scroller ?? emptyZone;
			if (!zone) return;
			event.preventDefault();
			const box = zone.getBoundingClientRect();
			zone.dispatchEvent(
				new MouseEvent('contextmenu', {
					bubbles: true,
					cancelable: true,
					clientX: box.left + (row ? Math.min(box.width / 2, 120) : 8),
					clientY: box.top + (row ? box.height / 2 : 8)
				})
			);
		};
		window.addEventListener('keydown', onkeydown);
		return () => window.removeEventListener('keydown', onkeydown);
	});

	/** The menu's row as the list has it now (a star or a name changed while it is open). */
	const menuRow = $derived.by(() => {
		if (!menuEntry) return null;
		const index = indexById.get(menuEntry.id);
		return index === undefined ? menuEntry : files.visible[index];
	});

	// The row leaves the list while its menu is open (trashed, moved, gone at a refresh): the menu goes too.
	$effect(() => {
		if (menuOpen && menuKind === 'row' && menuEntry && !indexById.has(menuEntry.id))
			menuOpen = false;
	});

	/** Back from the menu: the focus goes to its row, unless an action put it somewhere. */
	function onCloseAutoFocus(event: Event) {
		event.preventDefault();
		const active = document.activeElement;
		if (
			active &&
			active !== document.body &&
			active !== listEl &&
			active.isConnected &&
			active.closest('[role="menu"]') === null
		)
			return;
		if (menuKind === 'empty') {
			// Back where it was (a row), else on the row the list lets Tab reach.
			const back = emptyOpener?.isConnected ? emptyOpener : null;
			const stop = tabStopId === null ? null : rowElement(tabStopId);
			(back ?? stop)?.focus();
			return;
		}
		if (!menuEntry) return;
		// Its row gone (an action took it away): the focus goes to the row picked in its place.
		const row = indexById.has(menuEntry.id) ? rowElement(menuEntry.id) : null;
		const next = row ?? (files.selectedId === null ? null : rowElement(files.selectedId));
		next?.focus();
	}
</script>

{#if explorer.status === 'loading'}
	<div role="status" aria-busy="true" class="min-h-0 flex-1 overflow-hidden">
		<span class="sr-only">{explorer_loading()}</span>
		<ul aria-hidden="true" class="flex flex-col gap-0.5">
			{#each { length: 8 }, index (index)}
				<li class="flex h-14 items-center gap-3 px-2.5 md:h-12">
					<Skeleton class="size-10 rounded-lg md:size-8 md:rounded-md" />
					<Skeleton class="h-4 w-1/3 max-md:w-1/2" />
				</li>
			{/each}
		</ul>
	</div>
{:else if files.entries.length === 0}
	<!-- A folder with nothing in it has the menu of its empty part too: Paste is most wanted here. -->
	<ContextMenu.Root bind:open={menuOpen} {onOpenChange}>
		<ContextMenu.Trigger>
			{#snippet child({ props })}
				<div
					{...triggerProps(props)}
					bind:this={emptyZone}
					class="min-h-0 flex-1 overflow-y-auto"
				>
					<EmptyState searching={false} />
				</div>
			{/snippet}
		</ContextMenu.Trigger>
		<EmptyMenu {onCloseAutoFocus} onClose={() => (menuOpen = false)} />
	</ContextMenu.Root>
{:else}
	{#if list}
		<!-- The sort headers are a table of one row, so that columnheader and aria-sort are valid. -->
		<div role="table" aria-label={sort_columns_label()} class="hidden shrink-0 md:block">
			<div
				role="row"
				class="grid h-8 grid-cols-[minmax(0,1fr)_100px_120px] items-center gap-x-4 px-2.5 text-sm font-medium text-muted-foreground"
			>
				{#each COLUMNS as column (column.key)}
					{const on = $derived(files.sort.key === column.key)}
					<div
						role="columnheader"
						aria-sort={on
							? files.sort.direction === 'asc'
								? 'ascending'
								: 'descending'
							: 'none'}
						class={cn('flex', column.end && 'justify-self-end')}
					>
						<button
							type="button"
							aria-label={actionLabel(column)}
							data-on={on}
							class={cn(
								'group inline-flex h-7 w-max cursor-pointer items-center gap-1 rounded-md px-2 hover:bg-accent hover:text-foreground data-[on=true]:text-foreground',
								column.end ? '-me-2' : '-ms-2'
							)}
							onclick={() => files.sortBy(column.key)}
						>
							{column.label()}
							<ArrowUpIcon
								aria-hidden="true"
								class={cn(
									'size-3.5 opacity-0 transition-[opacity,transform] duration-(--duration-fast) ease-out group-hover:opacity-45 group-data-[on=true]:opacity-100 motion-reduce:transition-opacity',
									on && files.sort.direction === 'desc' && 'rotate-180'
								)}
							/>
						</button>
					</div>
				{/each}
			</div>
		</div>
	{/if}
	<ContextMenu.Root bind:open={menuOpen} {onOpenChange}>
		<ContextMenu.Trigger>
			{#snippet child({ props })}
				<div
					{...triggerProps(props)}
					bind:this={scroller}
					onscroll={onListScroll}
					class="min-h-0 flex-1 overflow-y-auto pb-28"
				>
					{#if files.visible.length === 0}
						<EmptyState searching />
					{:else}
						<ul
							bind:this={listEl}
							{onfocusin}
							{onfocusout}
							data-virtual={virtual || undefined}
							style:height={virtual
								? `${pad.top + listHeight(files.visible.length, grid.columns, stride, gap)}px`
								: undefined}
							class={cn(
								virtual
									? list
										? 'relative'
										: 'relative pt-1 md:px-2.5'
									: list
										? 'flex flex-col'
										: 'grid grid-cols-[repeat(auto-fill,minmax(164px,1fr))] content-start gap-3 pt-1 md:px-2.5'
							)}
						>
							<!-- One block for both modes: crossing VIRTUAL_MIN only changes where the rows sit, so a row keeps its element (and its focus). -->
							{#each drawn as index (rowKey(files.visible[index].id))}
								<FileItem
									entry={files.visible[index]}
									{layout}
									at={virtual ? boxOf(index) : undefined}
									position={virtual ? index + 1 : undefined}
									count={virtual ? files.visible.length : undefined}
									tabbable={files.visible[index].id === tabStopId}
								/>
							{/each}
						</ul>
					{/if}
					{#if explorer.nextCursor !== null}
						<div class="flex justify-center pt-4">
							<Button
								variant="secondary"
								class="max-md:h-12"
								disabled={explorer.loadingMore}
								aria-busy={explorer.loadingMore}
								onclick={more}
							>
								{explorer.loadingMore ? recent_loading_more() : recent_more()}
							</Button>
						</div>
					{/if}
				</div>
			{/snippet}
		</ContextMenu.Trigger>
		{#if menuKind === 'empty'}
			<EmptyMenu {onCloseAutoFocus} onClose={() => (menuOpen = false)} />
		{:else if menuRow}
			<FileMenu entry={menuRow} {onCloseAutoFocus} />
		{/if}
	</ContextMenu.Root>
{/if}

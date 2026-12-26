<script lang="ts">
	import { tick } from 'svelte';
	import type { Space, StorageItem } from '#lib/api/types.ts';
	import { openFileHref } from '#lib/files/nav.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { formatShare } from '#lib/storage/page-model.ts';
	import { mapItems, neighbour, squarify, type Direction } from '#lib/storage/treemap.ts';

	/*
	 * The folders of the current folder as a map: one rectangle per child, its
	 * area the size it holds, the same data as the list under it (which stays
	 * the plain equivalent). A click or Enter on a folder goes down into it, a
	 * file opens in the explorer. The arrow keys move between rectangles (one
	 * Tab stop for the whole map), Home and End go to the biggest and the
	 * smallest. This file is loaded on demand, only by the Storage page.
	 */
	let {
		items,
		whole,
		space,
		rootFiles = null,
		busy = false,
		ongo
	}: {
		items: StorageItem[];
		/** What the shares are of. */
		whole: number;
		space: Pick<Space, 'id' | 'kind'>;
		/** The files directly at the root of the space, drawn as a rectangle that does nothing. */
		rootFiles?: { files: number; bytes: number } | null;
		/** The next folder is on its way: the map shows the old one, dimmed and still. */
		busy?: boolean;
		ongo: (id: string) => void;
	} = $props();

	// What jsdom and a first paint know before the box is measured.
	const FALLBACK_WIDTH = 640;
	const GAP = 2;
	const ROOT_ID = '\u0000root-files';

	const locale = $derived(getLocale());
	let measured = $state(0);
	const width = $derived(measured > 0 ? measured : FALLBACK_WIDTH);
	const height = $derived(width < 560 ? 380 : 340);

	interface Entry {
		id: string;
		name: string;
		totalBytes: number;
		item: StorageItem | null;
	}
	const entries = $derived<Entry[]>([
		...items.map((item) => ({
			id: item.id,
			name: item.name,
			totalBytes: item.totalBytes,
			item
		})),
		...(rootFiles && rootFiles.bytes > 0
			? [{ id: ROOT_ID, name: m.stp_root_files(), totalBytes: rootFiles.bytes, item: null }]
			: [])
	]);
	const drawn = $derived(mapItems(entries));
	const rects = $derived(
		squarify(
			drawn.shown.map((e) => ({ id: e.id, value: e.totalBytes })),
			width,
			height
		)
	);
	const byId = $derived(new Map(drawn.shown.map((e) => [e.id, e])));
	const biggest = $derived(drawn.shown[0]?.totalBytes ?? 1);
	const focusable = $derived(rects.filter((r) => r.id !== ROOT_ID));

	let active = $state<string | null>(null);
	// The one Tab stop: the rectangle last on, or the biggest.
	const stop = $derived(
		focusable.some((r) => r.id === active) ? active : (focusable[0]?.id ?? null)
	);
	let box = $state<HTMLElement>();
	let refocus = false;

	const percent = (part: number) => formatShare(part, whole, locale, 1);

	function name(entry: Entry): string {
		const args = {
			name: entry.name,
			size: formatBytes(entry.totalBytes, locale),
			share: percent(entry.totalBytes)
		};
		if (entry.item === null) return m.stp_map_plain(args);
		return entry.item.isDir ? m.stp_map_folder(args) : m.stp_map_file(args);
	}

	async function focusCell(id: string) {
		active = id;
		await tick();
		box?.querySelector<HTMLElement>(`[data-map-id="${CSS.escape(id)}"]`)?.focus();
	}

	// After going down, the map shows the new folder: the keyboard lands on its biggest rectangle.
	$effect(() => {
		void items;
		if (refocus && !busy && focusable.length > 0) {
			refocus = false;
			void focusCell(focusable[0].id);
		}
	});

	const KEYS: Record<string, Direction> = {
		ArrowLeft: 'left',
		ArrowRight: 'right',
		ArrowUp: 'up',
		ArrowDown: 'down'
	};

	function onkeydown(event: KeyboardEvent) {
		if (event.altKey || event.ctrlKey || event.metaKey) return;
		const current = (event.target as HTMLElement).closest<HTMLElement>('[data-map-id]')?.dataset
			.mapId;
		if (current === undefined) return;
		let next: string | undefined;
		if (event.key in KEYS) next = neighbour(focusable, current, KEYS[event.key]);
		else if (event.key === 'Home') next = focusable[0]?.id;
		else if (event.key === 'End') next = focusable.at(-1)?.id;
		if (next === undefined) return;
		event.preventDefault();
		void focusCell(next);
	}

	const pct = (n: number, of: number) => `${(n / of) * 100}%`;
	// What a rectangle has room to say, from its size on screen.
	const showName = (w: number, h: number) => w >= 64 && h >= 34;
	const showSize = (w: number, h: number) => w >= 76 && h >= 56;
	const showShare = (w: number, h: number) => w >= 140 && h >= 84;
</script>

<div class="flex flex-col gap-1.5 md:px-2.5">
	<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
	<div
		bind:this={box}
		bind:clientWidth={measured}
		role="group"
		aria-label={m.stp_map_label()}
		aria-busy={busy}
		class={[
			'relative w-full overflow-hidden rounded-lg transition-opacity',
			busy && 'pointer-events-none opacity-60'
		]}
		style:height={`${height}px`}
		data-map
		{onkeydown}
	>
		{#each rects as rect (rect.id)}
			{const entry = $derived(byId.get(rect.id)!)}
			{const w = $derived(rect.w - GAP)}
			{const h = $derived(rect.h - GAP)}
			{const classes = $derived([
				'absolute flex min-w-0 flex-col justify-between gap-1 overflow-hidden rounded-md p-2 text-start text-foreground no-underline',
				entry.item
					? 'cursor-pointer bg-[color-mix(in_oklab,var(--primary)_var(--k),var(--card))] outline-offset-[-2px] hover:shadow-[inset_0_0_0_2px_var(--primary)]'
					: 'border bg-secondary text-muted-foreground'
			])}
			{const place = $derived({
				left: pct(rect.x + GAP / 2, width),
				top: pct(rect.y + GAP / 2, height),
				width: pct(Math.max(w, 1), width),
				height: pct(Math.max(h, 1), height)
			})}
			{#snippet label()}
				{#if showName(w, h)}
					<span class="block truncate text-sm leading-tight font-bold">{entry.name}</span>
				{/if}
				{#if showSize(w, h)}
					<span class="block text-base leading-tight font-bold tabular-nums">
						{formatBytes(entry.totalBytes, locale)}
						{#if showShare(w, h)}
							<span class="text-sm font-medium text-muted-foreground">
								· {percent(entry.totalBytes)}
							</span>
						{/if}
					</span>
				{/if}
			{/snippet}
			{#if entry.item === null}
				<div
					role="img"
					aria-label={name(entry)}
					title={`${entry.name}, ${formatBytes(entry.totalBytes, locale)}`}
					class={classes}
					style:left={place.left}
					style:top={place.top}
					style:width={place.width}
					style:height={place.height}
					data-map-static
				>
					{@render label()}
				</div>
			{:else if entry.item.isDir}
				<button
					type="button"
					aria-label={name(entry)}
					title={`${entry.name}, ${formatBytes(entry.totalBytes, locale)}`}
					tabindex={stop === rect.id ? 0 : -1}
					class={classes}
					style:left={place.left}
					style:top={place.top}
					style:width={place.width}
					style:height={place.height}
					style:--k={`${Math.round(12 + 34 * (entry.totalBytes / biggest))}%`}
					data-map-id={rect.id}
					onfocus={() => (active = rect.id)}
					onclick={() => {
						if (busy) return;
						refocus = true;
						ongo(rect.id);
					}}
				>
					{@render label()}
				</button>
			{:else}
				<!-- The address comes from the explorer's helper, which resolves it. -->
				<!-- eslint-disable svelte/no-navigation-without-resolve -->
				<a
					href={openFileHref(space, entry.item)}
					aria-label={name(entry)}
					title={`${entry.name}, ${formatBytes(entry.totalBytes, locale)}`}
					tabindex={stop === rect.id ? 0 : -1}
					class={classes}
					style:left={place.left}
					style:top={place.top}
					style:width={place.width}
					style:height={place.height}
					style:--k={`${Math.round(12 + 34 * (entry.totalBytes / biggest))}%`}
					data-map-id={rect.id}
					onfocus={() => (active = rect.id)}
				>
					{@render label()}
				</a>
				<!-- eslint-enable svelte/no-navigation-without-resolve -->
			{/if}
		{/each}
	</div>
	<p class="text-xs text-muted-foreground">
		<span class="max-md:hidden">{m.stp_map_hint()}</span>
		{#if drawn.left > 0}
			{m.stp_map_small()}
		{/if}
	</p>
</div>

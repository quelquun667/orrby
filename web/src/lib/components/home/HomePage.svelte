<script lang="ts">
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import FolderOpenIcon from '@lucide/svelte/icons/folder-open';
	import SlidersHorizontalIcon from '@lucide/svelte/icons/sliders-horizontal';
	import { tick } from 'svelte';
	import { resolve } from '$app/paths';
	import { api } from '#lib/api/index.ts';
	import type { HomeBlockId, HomeLayout, HomeResponse } from '#lib/api/types.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { HomeState } from '#lib/home/home.svelte.ts';
	import {
		blockSpans,
		layoutOf,
		shownBlocks,
		unavailableBlocks,
		type BlockSpan
	} from '#lib/home/layout.ts';
	import { capacityOf, homeView, shareOf } from '#lib/home/model.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { sourceText, stateText } from '#lib/admin/quota-text.ts';
	import { afterPaint, whenIdle } from '#lib/shell/idle.ts';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { CATEGORY_COLORS, CATEGORY_LABELS, storageHref } from '#lib/storage/page-labels.ts';
	import RecentFiles from './RecentFiles.svelte';
	import StackBox, { type StackRow } from './StackBox.svelte';

	/*
	 * The home page: the blocks of the account's layout (#138), in its order,
	 * the hidden ones left out. Without a saved layout, the setup's audience
	 * picks the template: "Space", Recent and Favorites for a personal
	 * install; "Team spaces", "My quota", Recent and Favorites for a team.
	 * "Customize" is loaded when pressed (./customize), so the opening of the
	 * app does not carry it, nor the glide of the blocks when one moves; every
	 * change waits for "Save". The Favorites block loads its own list after
	 * the page is drawn, so its code comes with that request, not before the
	 * first screen (the JavaScript budget of the opening, PLAN 9.2).
	 */
	const home = new HomeState();
	$effect(() => {
		void home.load();
	});

	type Customize = typeof import('./customize/index.ts');
	let customize = $state.raw<Customize | null>(null);
	let draft = $state.raw<InstanceType<Customize['LayoutDraft']> | null>(null);
	let editing = $state(false);
	let opening = $state(false);
	type Favorites = typeof import('./FavoritesBlock.svelte').default;
	let Favorites = $state.raw<Favorites | null>(null);
	let favoritesFailed = $state(false);
	/** Loads the Favorites block once, when the layout first shows it. */
	function loadFavorites(): void {
		if (Favorites || favoritesFailed) return;
		import('./FavoritesBlock.svelte').then(
			(module) => (Favorites = module.default),
			() => (favoritesFailed = true)
		);
	}

	type DevicesBlock = typeof import('./DevicesBlock.svelte').default;
	let DevicesBlock = $state.raw<DevicesBlock | null>(null);
	let devicesFailed = $state(false);
	/** Loads the Devices block once, when the layout shows it (its 3D code is its own chunk). */
	function loadDevices(): void {
		if (DevicesBlock || devicesFailed) return;
		import('./DevicesBlock.svelte').then(
			(module) => (DevicesBlock = module.default),
			() => (devicesFailed = true)
		);
	}

	/** The blocks of a component that is not added: not drawn, not offered in Customize. */
	const unavailable = $derived(unavailableBlocks(session.addons));

	async function startCustomize(data: HomeResponse): Promise<void> {
		opening = true;
		try {
			customize ??= await import('./customize/index.ts');
			draft ??= new customize.LayoutDraft(layoutOf(data), api, unavailable);
			// A phone's sheet takes a while to draw (its focus trap, every block):
			// the busy button is painted first, so the tap is answered at once (#174).
			if (shell.isPhone) await new Promise<void>((resolve) => afterPaint(resolve));
			editing = true;
		} finally {
			opening = false;
		}
	}

	async function stopCustomize(): Promise<void> {
		editing = false;
		await tick();
		document.getElementById('home-customize')?.focus();
	}

	/** The layout drawn: the one being customized, else the server's. */
	const layout = $derived(
		draft ? draft.layout : home.data ? layoutOf(home.data, unavailable) : null
	);
	const shown = $derived(layout ? shownBlocks(layout) : []);
	const spans = $derived(blockSpans(shown));
	$effect(() => {
		if (shown.includes('favorites')) loadFavorites();
		if (shown.includes('devices')) loadDevices();
	});
	const SPAN: Record<BlockSpan, string> = {
		2: 'lg:col-span-2',
		3: 'lg:col-span-3',
		4: 'lg:col-span-4',
		6: 'lg:col-span-6'
	};
	/** Customize on a wide screen: the blocks are drawn with their tools on top. */
	const editingInPlace = $derived(
		editing && !shell.isPhone && customize !== null && draft !== null
	);

	const now = new Date();
	const view = $derived(homeView(home.status, home.data));

	// Once the page is drawn and the browser is idle, Customize's code is fetched
	// (not run), so pressing the button finds it in the cache and the panel opens
	// without waiting. It is not in the JavaScript of the opening.
	$effect(() => {
		if (view !== 'ready') return;
		return whenIdle(() => void import('./customize/index.ts').catch(() => {}), 400);
	});
	const locale = $derived(getLocale());

	const TEAM_COLORS = ['#3a6fd8', '#d6407a', '#9e6d00', '#5d7285', '#8a63d2', '#1f8a65'];
	const today = $derived.by(() => {
		const text = new Intl.DateTimeFormat(locale, {
			weekday: 'long',
			day: 'numeric',
			month: 'long'
		}).format(now);
		return text.charAt(0).toLocaleUpperCase(locale) + text.slice(1);
	});

	function bytes(value: number): string {
		return formatBytes(value, locale);
	}
	function percent(share: number): string {
		return new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 0 }).format(
			share
		);
	}

	/** The personal box: one row per category that holds something, the free room, the figure. */
	function personal(data: HomeResponse) {
		const usage = data.usage;
		const capacity = capacityOf(usage, data.disk);
		const rows: StackRow[] = usage.categories
			.filter((c) => c.bytes > 0)
			.map((c) => ({
				id: c.category,
				label: CATEGORY_LABELS[c.category](),
				bytes: c.bytes,
				color: CATEGORY_COLORS[c.category],
				size: bytes(c.bytes),
				percent: percent(shareOf(c.bytes, usage.usedBytes))
			}));
		const free =
			capacity.freeBytes === null
				? null
				: { label: m.home_free(), size: bytes(capacity.freeBytes) };
		// An account with a quota sees its quota only; the server's free space comes
		// with the admin setting, as one small line.
		const note =
			capacity.source === 'quota' && data.disk
				? m.home_server_free({ size: bytes(data.disk.freeBytes) })
				: null;
		const tag =
			capacity.source === 'quota'
				? m.home_tag_quota({ total: bytes(capacity.bytes ?? 0) })
				: data.disk
					? m.home_tag_disk({
							total: bytes(data.disk.totalBytes),
							percent: percent(
								shareOf(
									data.disk.totalBytes - data.disk.freeBytes,
									data.disk.totalBytes
								)
							)
						})
					: m.home_tag_s3();
		const figure = (active: string | null) => {
			if (active === 'free' && capacity.freeBytes !== null) {
				return {
					big: bytes(capacity.freeBytes),
					sub: capacity.source === 'quota' ? m.home_free_sub() : m.home_free_disk_sub()
				};
			}
			const row = rows.find((r) => r.id === active);
			if (row) {
				return {
					big: row.size,
					sub: m.home_cat_share({ name: row.label, percent: row.percent })
				};
			}
			const big = bytes(usage.usedBytes);
			if (capacity.overBytes > 0)
				return { big, sub: m.home_over_quota({ over: bytes(capacity.overBytes) }) };
			if (capacity.source === 'quota') {
				return {
					big,
					sub: m.home_used_quota({
						total: bytes(capacity.bytes ?? 0),
						percent: percent(shareOf(usage.usedBytes, capacity.bytes ?? 0))
					})
				};
			}
			if (capacity.source === 'disk')
				return { big, sub: m.home_used_disk({ free: bytes(capacity.freeBytes ?? 0) }) };
			return { big, sub: m.home_used_plain() };
		};
		return { rows, free, note, tag, capacity: capacity.bytes, figure };
	}

	/** The team box: one layer per team space or mounted folder, no glass. */
	function team(data: HomeResponse) {
		// A space without a figure (null: the caller reaches only part of it, and
		// the total is not known) counts for nothing and shows a dash.
		const total = data.spaces.reduce((sum, s) => sum + (s.usedBytes ?? 0), 0);
		const rows: StackRow[] = data.spaces.map((s, i) => ({
			id: `space-${s.id}`,
			label: s.name,
			bytes: s.usedBytes ?? 0,
			color: TEAM_COLORS[i % TEAM_COLORS.length] ?? '#5d7285',
			size: s.usedBytes === null ? '—' : bytes(s.usedBytes),
			percent: s.usedBytes === null ? '' : percent(shareOf(s.usedBytes, total))
		}));
		const unknown = new Set(
			data.spaces.filter((s) => s.usedBytes === null).map((s) => `space-${s.id}`)
		);
		const tag = data.disk
			? m.home_tag_disk({
					total: bytes(data.disk.totalBytes),
					percent: percent(
						shareOf(data.disk.totalBytes - data.disk.freeBytes, data.disk.totalBytes)
					)
				})
			: // No disk: S3, or an account with a quota that is not shown the disk.
				data.usage.quotaBytes !== null
				? m.home_tag_quota({ total: bytes(data.usage.quotaBytes) })
				: m.home_tag_s3();
		const figure = (active: string | null) => {
			const row = rows.find((r) => r.id === active);
			if (row && active !== null && unknown.has(active))
				return { big: row.size, sub: row.label };
			if (row)
				return {
					big: row.size,
					sub: m.home_team_share({ name: row.label, percent: row.percent })
				};
			return { big: bytes(total), sub: m.home_team_total() };
		};
		return { rows, tag, figure };
	}

	const BLOCK = 'rounded-xl border bg-card p-4 md:p-5';
</script>

<svelte:head>
	<title>{m.nav_home()} · Orrby</title>
</svelte:head>

<!-- Escape leaves Customize on a wide screen; the sheet of a phone closes on its own. -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div
	class="home min-w-0 flex-1 overflow-y-auto px-4 pt-5 pb-8 md:px-7 md:pt-7"
	data-home-page
	onkeydown={(e) => {
		if (editingInPlace && e.key === 'Escape' && !e.defaultPrevented) void stopCustomize();
	}}
>
	<header class="mb-5">
		{#if editingInPlace && customize && draft}
			<customize.EditHeader {draft} ondone={() => void stopCustomize()} />
		{:else}
			<div class="flex flex-wrap items-end gap-3">
				<div class="min-w-0 flex-1">
					<p class="text-sm text-muted-foreground">{today}</p>
					<h1 class="text-[26px] font-bold tracking-tight">
						{m.home_greeting({ name: session.user?.username ?? '' })}
					</h1>
				</div>
				{#if view === 'ready' && home.data}
					{const data = $derived(home.data)}
					<Button
						id="home-customize"
						variant="secondary"
						loading={opening}
						aria-haspopup={shell.isPhone ? 'dialog' : undefined}
						onclick={() => void startCustomize(data)}
					>
						<SlidersHorizontalIcon aria-hidden="true" />
						{m.home_customize()}
					</Button>
				{/if}
			</div>
		{/if}
	</header>

	{#if view === 'loading'}
		<div class="grid gap-4 lg:grid-cols-3" aria-busy="true">
			<div class={`${BLOCK} lg:col-span-3`}>
				<Skeleton class="mb-3 h-5 w-24" />
				<Skeleton class="mb-6 h-9 w-40" />
				<div class="flex gap-6">
					<div class="flex w-[276px] flex-col gap-3 max-md:hidden">
						{#each [0, 1, 2, 3] as i (i)}<Skeleton class="h-6 w-full" />{/each}
					</div>
					<Skeleton class="h-[260px] flex-1 rounded-xl" />
				</div>
			</div>
			<div class={`${BLOCK} lg:col-span-3`}>
				<Skeleton class="mb-3 h-5 w-24" />
				<div class="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
					{#each [0, 1, 2, 3, 4, 5] as i (i)}<Skeleton
							class="h-[150px] rounded-xl"
						/>{/each}
				</div>
			</div>
		</div>
	{:else if view === 'error'}
		<div class={`${BLOCK} flex flex-col items-start gap-3`} role="alert">
			<p class="font-semibold">{m.home_error()}</p>
			<Button variant="secondary" onclick={() => void home.load()}>
				<RefreshCwIcon aria-hidden="true" />
				{m.action_retry()}
			</Button>
		</div>
	{:else if view === 'empty'}
		<div class={`${BLOCK} flex flex-col items-start gap-2`}>
			<h2 class="text-lg font-bold">{m.home_empty_title()}</h2>
			<p class="text-muted-foreground">{m.home_empty_body()}</p>
			<Button class="mt-2" href={resolve('/(app)/files')}>
				<FolderOpenIcon aria-hidden="true" />
				{m.home_empty_action()}
			</Button>
		</div>
	{:else if home.data}
		{const data = $derived(home.data)}
		<div class="grid gap-4 lg:grid-cols-6">
			{#each shown as id (id)}
				<div
					class={[
						BLOCK,
						SPAN[spans.get(id) ?? 6],
						id === 'quota' && 'self-start',
						editingInPlace &&
							'relative min-h-[170px] border-dashed border-primary/60 transition-colors'
					]}
					data-block={id}
				>
					<div
						class={editingInPlace
							? 'pointer-events-none opacity-30 select-none'
							: 'contents'}
						inert={editingInPlace}
					>
						{@render block(id, data)}
					</div>
					{#if editingInPlace && customize && draft}
						<customize.BlockTools {draft} {id} />
					{/if}
				</div>
			{/each}
		</div>
	{/if}

	{#if customize && draft}
		<customize.CustomizeHost
			{draft}
			bind:editing
			phone={shell.isPhone}
			onsaved={(saved: HomeLayout) => {
				if (home.data) home.data.layout = saved;
			}}
		/>
	{/if}
</div>

{#snippet block(id: HomeBlockId, data: HomeResponse)}
	{#if id === 'space'}
		{const box = $derived(personal(data))}
		<StackBox
			title={m.home_space_title()}
			hint={shell.isPhone ? m.home_space_hint_touch() : m.home_space_hint()}
			legendLabel={m.home_space_legend()}
			rows={box.rows}
			capacity={box.capacity}
			free={box.free}
			note={box.note}
			tag={box.tag}
			figure={box.figure}
			more={{ href: storageHref(), label: m.home_space_details() }}
		/>
	{:else if id === 'devices'}
		{#if DevicesBlock}
			<DevicesBlock />
		{:else if devicesFailed}
			<p class="text-sm text-muted-foreground">{m.home_devices_error()}</p>
		{:else}
			<Skeleton class="h-5 w-24" />
			<Skeleton class="mt-3 h-[260px] w-full rounded-xl" />
		{/if}
	{:else if id === 'teamSpaces'}
		{const box = $derived(team(data))}
		{#if box.rows.length}
			<StackBox
				title={m.home_team_title()}
				hint={shell.isPhone ? m.home_team_hint_touch() : m.home_team_hint()}
				legendLabel={m.home_team_legend()}
				rows={box.rows}
				capacity={null}
				tag={box.tag}
				figure={box.figure}
			/>
		{:else}
			<h2 class="text-base font-bold">{m.home_team_title()}</h2>
			<p class="mt-1 text-sm text-muted-foreground">{m.home_team_none()}</p>
		{/if}
	{:else if id === 'quota'}
		<div class="flex flex-col gap-3">
			<h2 class="text-base font-bold">{m.home_quota_title()}</h2>
			{#if data.usage.quotaBytes !== null}
				<p class="text-sm text-muted-foreground">
					{m.home_quota_of({
						used: bytes(data.usage.usedBytes),
						total: bytes(data.usage.quotaBytes)
					})}
				</p>
				<Progress
					value={Math.min(
						100,
						Math.round(shareOf(data.usage.usedBytes, data.usage.quotaBytes) * 100)
					)}
					class="h-1.5"
				/>
				{#if data.usage.effectiveQuota}
					<p class="text-xs text-muted-foreground">
						{m.quotas_home_source({ source: sourceText(data.usage.effectiveQuota) })}
					</p>
					{#if stateText(data.usage.effectiveQuota.state)}
						<p
							class={[
								'text-xs font-medium',
								data.usage.effectiveQuota.state === 'alert'
									? 'text-amber-700 dark:text-amber-400'
									: 'text-destructive'
							]}
							role="status"
						>
							{stateText(data.usage.effectiveQuota.state)}
						</p>
					{/if}
				{/if}
			{:else}
				<p class="text-sm text-muted-foreground">
					{m.home_quota_none({ used: bytes(data.usage.usedBytes) })}
				</p>
			{/if}
		</div>
	{:else if id === 'recent'}
		<RecentFiles files={data.recent} {now} />
	{:else if id === 'favorites'}
		{#if Favorites}
			<Favorites />
		{:else if favoritesFailed}
			<p class="text-sm text-muted-foreground">{m.home_favorites_error()}</p>
		{:else}
			<Skeleton class="h-5 w-24" />
		{/if}
	{/if}
{/snippet}

<style>
	.home {
		--home-floor: rgb(20 30 50 / 0.26);
		--home-plate: #d6dde8;
		--home-plate-2: #c3ccd9;
		--home-plate-3: #b3bdcc;
		--home-glass-line: #cdd4df;
	}
	:global(.dark) .home {
		--home-floor: rgb(0 0 0 / 0.6);
		--home-plate: #2b3544;
		--home-plate-2: #222b38;
		--home-plate-3: #1b2330;
		--home-glass-line: #344052;
	}
</style>

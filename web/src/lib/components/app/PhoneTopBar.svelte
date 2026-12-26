<script lang="ts">
	import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
	import HistoryIcon from '@lucide/svelte/icons/history';
	import LayoutGridIcon from '@lucide/svelte/icons/layout-grid';
	import ListIcon from '@lucide/svelte/icons/list';
	import MenuIcon from '@lucide/svelte/icons/menu';
	import MoonIcon from '@lucide/svelte/icons/moon';
	import SearchIcon from '@lucide/svelte/icons/search';
	import SunIcon from '@lucide/svelte/icons/sun';
	import UploadIcon from '@lucide/svelte/icons/upload';
	import XIcon from '@lucide/svelte/icons/x';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import { pickFilesTo } from '#lib/files/actions-gate.ts';
	import { folderHref, spaceHref } from '#lib/files/nav.ts';
	import { historyAvailability } from '#lib/history/availability.ts';
	import { timeMachine } from '#lib/history/mode.svelte.ts';
	import { personalRoot, spaces } from '#lib/files/spaces.svelte.ts';
	import {
		action_send,
		history_button,
		history_unavailable_mounted,
		menu_open,
		search_close,
		search_label,
		search_open,
		search_placeholder_in,
		theme_switch_to_dark,
		theme_switch_to_light,
		view_grid,
		view_list
	} from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { theme } from '#lib/theme/theme.svelte.ts';
	import AddonParts from './AddonParts.svelte';
	import SearchEntry from './SearchEntry.svelte';
	import SendMenu from './SendMenu.svelte';

	// With a title, the bar is a plain page header (admin pages): menu and title.
	// With `home`, it is the home page's: the name, theme, "Upload" (to "My files"), and the search below.
	let { title, home = false }: { title?: string; home?: boolean } = $props();

	const dark = $derived(theme.resolved === 'dark');
	const homeTarget = $derived(personalRoot(spaces.list));

	// The bar names the folder, with the one above it as the way back.
	const current = $derived(explorer.title);
	const parent = $derived.by(() => {
		const { path } = explorer;
		if (path.length === 0) return null;
		if (path.length === 1) return { name: explorer.rootLabel, href: spaceHref(explorer.space) };
		const above = path[path.length - 2];
		return { name: above.name, href: folderHref(above.id) };
	});
	const grid = $derived(shell.view === 'grid');
	const clock = $derived(
		historyAvailability(session.addons, {
			collection: explorer.collection,
			space: explorer.space,
			ready: explorer.status === 'ready'
		})
	);

	function closeSearch() {
		shell.searching = false;
		files.query = '';
	}
</script>

{#if home}
	<header class="shrink-0 border-b bg-card px-2 pb-2">
		<div class="flex h-15 items-center gap-0.5 pb-0">
			<Button
				variant="ghost"
				size="icon"
				class="size-11"
				aria-label={menu_open()}
				onclick={() => (shell.drawerOpen = true)}
			>
				<MenuIcon class="size-[22px]" aria-hidden="true" />
			</Button>
			<span
				class="min-w-0 flex-1 truncate px-2 text-lg leading-tight font-bold tracking-tight"
			>
				Orrby
			</span>
			<AddonParts slot="topBar" phone />
			<Button
				variant="secondary"
				size="icon"
				class="size-11"
				aria-label={dark ? theme_switch_to_light() : theme_switch_to_dark()}
				onclick={() => theme.set(dark ? 'light' : 'dark')}
			>
				{#if dark}
					<SunIcon class="size-[22px]" aria-hidden="true" />
				{:else}
					<MoonIcon class="size-[22px]" aria-hidden="true" />
				{/if}
			</Button>
			<Button
				size="icon"
				class="ms-1 size-11"
				aria-label={action_send()}
				disabled={!homeTarget}
				onclick={() => pickFilesTo(homeTarget)}
			>
				<UploadIcon class="size-[22px]" aria-hidden="true" />
			</Button>
			<SendMenu target={homeTarget} disabled={!homeTarget} class="size-11" />
		</div>
		<SearchEntry class="h-11" />
	</header>
{:else}
	<header class="flex h-15 shrink-0 items-center gap-0.5 border-b bg-card px-2">
		{#if title !== undefined}
			<Button
				variant="ghost"
				size="icon"
				class="size-11"
				aria-label={menu_open()}
				onclick={() => (shell.drawerOpen = true)}
			>
				<MenuIcon class="size-[22px]" aria-hidden="true" />
			</Button>
			<span
				class="min-w-0 flex-1 truncate px-2 text-lg leading-tight font-bold tracking-tight"
			>
				{title}
			</span>
			<AddonParts slot="topBar" phone />
		{:else if shell.searching}
			<div class="relative min-w-0 flex-1">
				<label class="sr-only" for="search-phone">{search_label()}</label>
				<SearchIcon
					class="pointer-events-none absolute start-3 top-1/2 size-[18px] -translate-y-1/2 text-muted-foreground"
					aria-hidden="true"
				/>
				<Input
					id="search-phone"
					type="search"
					bind:ref={shell.searchInput}
					bind:value={files.query}
					placeholder={search_placeholder_in({ folder: current })}
					autocomplete="off"
					class="ps-10 [&::-webkit-search-cancel-button]:hidden"
					onkeydown={(event) => {
						if (event.key === 'Escape') closeSearch();
					}}
					{@attach (node) => node.focus()}
				/>
			</div>
			<Button
				variant="ghost"
				size="icon"
				class="size-11"
				aria-label={search_close()}
				onclick={closeSearch}
			>
				<XIcon class="size-[22px]" aria-hidden="true" />
			</Button>
		{:else}
			<Button
				variant="ghost"
				size="icon"
				class="size-11"
				aria-label={menu_open()}
				onclick={() => (shell.drawerOpen = true)}
			>
				<MenuIcon class="size-[22px]" aria-hidden="true" />
			</Button>
			<svelte:element
				this={parent ? 'a' : 'div'}
				href={parent?.href}
				class="flex h-11 min-w-0 flex-1 flex-col justify-center rounded-lg px-2 transition-colors duration-(--duration-fast) {parent
					? 'hover:bg-accent'
					: ''}"
			>
				{#if parent}
					<span
						class="-ms-1 flex items-center text-xs leading-none font-medium text-muted-foreground"
					>
						<ChevronLeftIcon class="size-3.5" aria-hidden="true" />{parent.name}
					</span>
				{/if}
				<span class="truncate text-lg leading-tight font-bold tracking-tight">
					{current}
				</span>
			</svelte:element>
			<Button
				variant="ghost"
				size="icon"
				class="size-11"
				aria-label={search_open()}
				onclick={() => (shell.searching = true)}
			>
				<SearchIcon class="size-[22px]" aria-hidden="true" />
			</Button>
			{#if clock !== 'hidden'}
				<Button
					variant="ghost"
					size="icon"
					class="size-11 {clock === 'unavailable' ? 'opacity-50' : ''}"
					aria-label={history_button()}
					aria-pressed={timeMachine.open}
					aria-disabled={clock === 'unavailable' || undefined}
					title={clock === 'unavailable' ? history_unavailable_mounted() : undefined}
					onclick={() => clock === 'ready' && timeMachine.toggle()}
				>
					<HistoryIcon class="size-[22px]" aria-hidden="true" />
				</Button>
			{/if}
			<AddonParts slot="topBar" phone />
			<Button
				variant="ghost"
				size="icon"
				class="size-11"
				aria-label={grid ? view_list() : view_grid()}
				onclick={() => shell.toggleView()}
			>
				{#if grid}
					<ListIcon class="size-[22px]" aria-hidden="true" />
				{:else}
					<LayoutGridIcon class="size-[22px]" aria-hidden="true" />
				{/if}
			</Button>
		{/if}
	</header>
{/if}

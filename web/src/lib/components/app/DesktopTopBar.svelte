<script lang="ts">
	import HistoryIcon from '@lucide/svelte/icons/history';
	import LayoutGridIcon from '@lucide/svelte/icons/layout-grid';
	import ListIcon from '@lucide/svelte/icons/list';
	import MoonIcon from '@lucide/svelte/icons/moon';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import SearchIcon from '@lucide/svelte/icons/search';
	import SunIcon from '@lucide/svelte/icons/sun';
	import UploadIcon from '@lucide/svelte/icons/upload';
	import XIcon from '@lucide/svelte/icons/x';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import { pickFiles, pickFilesTo, startCreateFolder } from '#lib/files/actions-gate.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import { personalRoot, spaces } from '#lib/files/spaces.svelte.ts';
	import {
		action_new,
		action_send,
		history_button,
		history_unavailable_mounted,
		search_clear,
		search_label,
		search_placeholder,
		theme_switch_to_dark,
		theme_switch_to_light,
		view_grid,
		view_label,
		view_list
	} from '#lib/paraglide/messages.js';
	import { historyAvailability } from '#lib/history/availability.ts';
	import { timeMachine } from '#lib/history/mode.svelte.ts';
	import { searchHint } from '#lib/shell/keys.ts';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { theme } from '#lib/theme/theme.svelte.ts';
	import AddonParts from './AddonParts.svelte';
	import Breadcrumb from './Breadcrumb.svelte';
	import SearchEntry from './SearchEntry.svelte';
	import SendMenu from './SendMenu.svelte';

	/*
	 * The explorer's bar. With `home`, the same bar on the home page: no
	 * breadcrumb, a search that leads to "My files", no view switch and no
	 * "New"; "Upload" puts the files at the root of "My files".
	 */
	let { home = false }: { home?: boolean } = $props();

	const homeTarget = $derived(personalRoot(spaces.list));

	const dark = $derived(theme.resolved === 'dark');
	const hint = searchHint(navigator.platform);

	// The clock: shown with the History component, in a managed space; greyed out, with the reason, in a mounted one.
	const clock = $derived(
		historyAvailability(session.addons, {
			collection: explorer.collection,
			space: explorer.space,
			ready: explorer.status === 'ready'
		})
	);

	// Where the reason is when the buttons are greyed out (a mounted space that is read-only or offline).
	const blockedBy = $derived(explorer.space?.kind === 'mounted' ? 'space-banner' : undefined);
</script>

<header class="flex h-16 shrink-0 items-center gap-2.5 border-b px-5">
	{#if home}
		<SearchEntry {hint} class="w-105" />
		<div class="flex-1"></div>
	{:else}
		<Breadcrumb />

		<div class="relative w-70">
			<label class="sr-only" for="search">{search_label()}</label>
			<SearchIcon
				class="pointer-events-none absolute start-3 top-1/2 size-[18px] -translate-y-1/2 text-muted-foreground"
				aria-hidden="true"
			/>
			<Input
				id="search"
				type="search"
				bind:ref={shell.searchInput}
				bind:value={files.query}
				placeholder={search_placeholder()}
				autocomplete="off"
				class="ps-10 pe-16 [&::-webkit-search-cancel-button]:hidden"
				onkeydown={(event) => {
					if (event.key === 'Escape') {
						files.query = '';
						event.currentTarget.blur();
					}
				}}
			/>
			{#if files.query}
				<button
					type="button"
					aria-label={search_clear()}
					class="absolute end-1.5 top-1/2 grid size-7 -translate-y-1/2 cursor-pointer place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
					onclick={() => {
						files.query = '';
						shell.searchInput?.focus();
					}}
				>
					<XIcon class="size-4" aria-hidden="true" />
				</button>
			{:else}
				<kbd
					class="pointer-events-none absolute end-2.5 top-1/2 -translate-y-1/2 rounded-sm border bg-card px-1.5 py-0.5 font-sans text-xs text-muted-foreground"
					aria-hidden="true"
				>
					/
				</kbd>
			{/if}
		</div>

		<div
			role="group"
			aria-label={view_label()}
			class="flex gap-0.5 rounded-md bg-secondary p-[3px]"
		>
			{#each [{ mode: 'list', label: view_list, icon: ListIcon }, { mode: 'grid', label: view_grid, icon: LayoutGridIcon }] as const as option (option.mode)}
				<Tooltip.Root>
					<Tooltip.Trigger>
						{#snippet child({ props })}
							<button
								{...props}
								type="button"
								aria-label={option.label()}
								aria-pressed={shell.view === option.mode}
								class="grid h-[34px] w-9 cursor-pointer place-items-center rounded-sm text-muted-foreground transition-[color,background-color,transform] duration-(--duration-fast) ease-out hover:text-foreground active:scale-[0.96] aria-pressed:bg-card aria-pressed:text-foreground aria-pressed:shadow-raised"
								onclick={() => shell.setView(option.mode)}
							>
								<option.icon class="size-[18px]" aria-hidden="true" />
							</button>
						{/snippet}
					</Tooltip.Trigger>
					<Tooltip.Content>{option.label()}</Tooltip.Content>
				</Tooltip.Root>
			{/each}
		</div>
	{/if}

	{#if !home && clock !== 'hidden'}
		<Tooltip.Root>
			<Tooltip.Trigger>
				{#snippet child({ props })}
					<Button
						{...props}
						variant="secondary"
						size="icon"
						aria-label={history_button()}
						aria-pressed={timeMachine.open}
						aria-disabled={clock === 'unavailable' || undefined}
						aria-describedby={clock === 'unavailable'
							? 'history-unavailable'
							: undefined}
						class={clock === 'unavailable'
							? 'opacity-50 aria-disabled:pointer-events-auto'
							: undefined}
						onclick={() => clock === 'ready' && timeMachine.toggle()}
					>
						<HistoryIcon class="size-[18px]" aria-hidden="true" />
					</Button>
				{/snippet}
			</Tooltip.Trigger>
			<Tooltip.Content>
				{clock === 'unavailable' ? history_unavailable_mounted() : history_button()}
			</Tooltip.Content>
		</Tooltip.Root>
		{#if clock === 'unavailable'}<span id="history-unavailable" class="sr-only">
				{history_unavailable_mounted()}
			</span>{/if}
	{/if}
	<AddonParts slot="topBar" />
	<Button
		variant="secondary"
		size="icon"
		aria-label={dark ? theme_switch_to_light() : theme_switch_to_dark()}
		onclick={() => theme.set(dark ? 'light' : 'dark')}
	>
		{#if dark}
			<SunIcon class="size-[18px]" aria-hidden="true" />
		{:else}
			<MoonIcon class="size-[18px]" aria-hidden="true" />
		{/if}
	</Button>
	{#if !home}
		<Button
			variant="secondary"
			disabled={!explorer.mayChange}
			aria-describedby={explorer.mayChange ? undefined : blockedBy}
			onclick={startCreateFolder}
		>
			<PlusIcon class="size-[18px]" aria-hidden="true" />
			{action_new()}
		</Button>
		<Button
			disabled={!explorer.mayUpload}
			aria-describedby={explorer.mayUpload ? undefined : blockedBy}
			onclick={pickFiles}
		>
			<UploadIcon class="size-[18px]" aria-hidden="true" />
			{action_send()}
		</Button>
		<SendMenu disabled={!explorer.mayUpload} describedby={blockedBy} class="-ms-1.5" />
	{:else}
		<Button disabled={!homeTarget} onclick={() => pickFilesTo(homeTarget)}>
			<UploadIcon class="size-[18px]" aria-hidden="true" />
			{action_send()}
		</Button>
		<SendMenu target={homeTarget} disabled={!homeTarget} class="-ms-1.5" />
	{/if}
</header>

<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { tick } from 'svelte';
	import { page } from '$app/state';
	import { api, type EntraStatus } from '#lib/api/index.ts';
	import { AddonEditor } from '#lib/addons/addon-editor.svelte.ts';
	import { AddonsList } from '#lib/addons/admin-list.svelte.ts';
	import {
		CATEGORIES,
		inCategory,
		searchAddon,
		searchTexts,
		type Category,
		type SearchHit
	} from '#lib/addons/catalog.ts';
	import { takeLastOpened } from '#lib/addons/last-opened.ts';
	import { cardStatus, directoryBlocked, isAdded, split } from '#lib/addons/model.ts';
	import type { AdminAddon } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import AddonCard from '#lib/components/admin/AddonCard.svelte';
	import CatalogFilters from '#lib/components/admin/CatalogFilters.svelte';
	import ToolsUnneeded from '#lib/components/admin/ToolsUnneeded.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Components: the catalogue of the components compiled
	 * into Orrby, those that are added and those that are available, with a
	 * search and category chips. "Add" only marks a choice; the "Save" bar
	 * applies the adds in one call (POST /admin/addons/apply), and leaving with
	 * changes opens the leave dialog, as on the other settings pages. Settings,
	 * "Who can use it" and removal are on the page of each component. The
	 * list and the save live in AddonsList and AddonEditor.
	 */
	const source: AddonsList = new AddonsList({ lost: (): boolean => editor.total > 0 });
	const editor: AddonEditor = new AddonEditor(source, {
		ids: () => true,
		actions: ['add']
	});

	const list = $derived(source.list);
	const status = $derived(source.status);

	// What is searched and which chip is pressed: read from the address once, written back by CatalogFilters.
	const CATEGORY_VALUES: readonly string[] = CATEGORIES;
	const arrivedCategory = page.url.searchParams.get('cat') ?? '';
	let query = $state(page.url.searchParams.get('q') ?? '');
	let category = $state<Category | 'all'>(
		CATEGORY_VALUES.includes(arrivedCategory) ? (arrivedCategory as Category) : 'all'
	);

	/** The components the search finds, each with why (the name, the description or a keyword). */
	const found = $derived.by(() => {
		const rows: { addon: AdminAddon; hit: SearchHit }[] = [];
		for (const addon of source.addons) {
			const hit = searchAddon(searchTexts(addon), query);
			if (hit) rows.push({ addon, hit });
		}
		return rows;
	});
	const shown = $derived(found.filter((row) => inCategory(row.addon.id, category)));
	const hits = $derived(new Map(shown.map((row) => [row.addon.id, row.hit])));
	// The chips count what the search finds, whatever chip is pressed.
	const counts = $derived.by(() => {
		const all: Record<Category | 'all', number> = {
			all: found.length,
			personal: 0,
			files: 0,
			accounts: 0,
			tools: 0
		};
		for (const category of CATEGORIES) {
			all[category] = found.filter((row) => inCategory(row.addon.id, category)).length;
		}
		return all;
	});
	const lists = $derived(split(shown.map((row) => row.addon)));
	const filtered = $derived(query.trim() !== '' || category !== 'all');

	// Entra ID asks for the single sign-on, which is neither added nor being added.
	const ssoCovered = $derived(
		editor.choices['sso']?.action === 'add' ||
			source.addons.some((a) => a.id === 'sso' && isAdded(a))
	);

	// The Entra ID client secret, read only when Entra ID is added (administrators only, as its banner).
	const entraAdded = $derived(source.addons.some((a) => a.id === 'entra' && isAdded(a)));
	let entra = $state.raw<EntraStatus | null>(null);
	$effect(() => {
		if (!entraAdded || session.user?.isAdmin !== true) {
			entra = null;
			return;
		}
		let live = true;
		void api.directory
			.entraStatus()
			// A warning never gets in the way: no answer, none shown.
			.then((next) => live && (entra = next))
			.catch(() => live && (entra = null));
		return () => {
			live = false;
		};
	});
	const secret = $derived(
		entraAdded && entra && entra.secretExpiry !== ''
			? {
					kind: entra.secretExpiry,
					date: entra.secretExpiresOn
						? new Intl.DateTimeFormat(getLocale(), {
								dateStyle: 'long',
								timeZone: 'UTC'
							}).format(new Date(`${entra.secretExpiresOn}T00:00:00Z`))
						: ''
				}
			: null
	);

	/** The link of a card (its name or "Settings"), never the first control that comes: that can be "Copy". */
	function cardTarget(id: string): HTMLElement | null {
		return document.querySelector<HTMLElement>(
			`[data-addon="${CSS.escape(id)}"] [data-addon-link]`
		);
	}

	// Back from a component's page: the focus goes to its card, once.
	let returned = false;
	$effect(() => {
		if (status !== 'ready' || returned) return;
		returned = true;
		const id = takeLastOpened();
		if (id) void tick().then(() => cardTarget(id)?.focus());
	});

	/**
	 * Save. When exactly one component was added, its "Settings" link takes the
	 * focus: the card moved to Added, and the Save bar that had it is gone.
	 */
	async function save(): Promise<boolean> {
		const adding = Object.keys(editor.choices).filter(
			(id) => editor.choices[id]?.action === 'add'
		);
		const saved = await editor.save();
		if (adding.length !== 1) return saved;
		const [id] = adding;
		await tick();
		if (
			editor.choices[id] === undefined &&
			source.addons.some((a) => a.id === id && isAdded(a))
		) {
			cardTarget(id)?.focus();
		}
		return saved;
	}

	$effect(() =>
		pending.register({
			get count() {
				return editor.total;
			},
			save,
			discard: () => editor.discard()
		})
	);
</script>

<section class="max-w-5xl" aria-labelledby="addons-title">
	<h2 id="addons-title" class="text-xl font-bold">{m.addons_title()}</h2>
	<p class="mt-1 max-w-3xl text-muted-foreground">{m.addons_intro()}</p>
	<!-- Always there, so a screen reader announces what changes in it: the check of the Tools service, then its result (#344). -->
	<p class="sr-only" role="status" data-tools-status>{source.toolsAnnouncement}</p>

	{#if editor.failure?.kind === 'cancelled'}
		<!-- Closing the confirmation is a choice, not a failure: a plain note, as the settings of this page and the other pages say it. -->
		<p
			role="status"
			data-failure="cancelled"
			data-save-refusal
			class="mt-4 rounded-lg border border-border bg-secondary p-3 text-sm"
		>
			{m.confirm_cancelled_note()}
		</p>
	{:else if editor.failure}
		<div
			role="alert"
			data-save-refusal
			data-failure={editor.failure.kind}
			class="mt-4 flex flex-col gap-1 rounded-lg border border-destructive/40 bg-destructive-soft p-3"
		>
			<p class="flex items-center gap-2 font-semibold text-destructive">
				<CircleAlertIcon class="size-4 shrink-0" aria-hidden="true" />
				{editor.failure.kind === 'busy'
					? m.addons_save_busy_title()
					: m.addons_save_failed_title()}
			</p>
			{#if editor.failure.kind === 'busy'}
				<p>{m.addons_save_busy()}</p>
			{:else if editor.failure.kind === 'server'}
				<!-- The server's text is English only: a translated sentence comes first, then it as it is. -->
				<p>{m.addons_save_server()}</p>
				<p class="break-words whitespace-pre-line">{editor.failure.message}</p>
				<p class="text-sm text-muted-foreground">{m.addons_save_failed_hint()}</p>
			{:else if editor.failure.kind === 'mismatch'}
				<p>{m.addons_save_mismatch()}</p>
			{:else if editor.failure.kind === 'not_found'}
				<p>{m.addons_save_not_found()}</p>
			{:else if editor.failure.kind === 'no_data'}
				<p>
					{editor.failure.names.length > 0
						? m.addons_save_no_data({ names: editor.failure.names.join(', ') })
						: m.addons_save_no_data_other()}
				</p>
			{:else if editor.failure.kind === 'changed'}
				<p>
					{editor.failure.names.length > 0
						? m.addons_save_changed({ names: editor.failure.names.join(', ') })
						: m.addons_save_changed_other()}
				</p>
			{:else if editor.failure.kind === 'unknown_tables'}
				<p>{m.addons_save_unknown_tables()}</p>
			{:else if editor.failure.kind === 'settings'}
				<p>{m.addons_save_settings()}</p>
			{:else if editor.failure.kind === 'access'}
				<p>{m.addons_save_access()}</p>
			{:else if editor.failure.kind === 'one_directory'}
				<p data-one-directory>{m.addon_one_directory()}</p>
			{:else if editor.failure.kind === 'bad_request'}
				<p>{m.addons_save_bad_request()}</p>
			{:else if editor.failure.kind === 'network'}
				<p>{m.err_network()}</p>
			{:else if editor.failure.kind === 'other'}
				<p>{m.err_generic()}</p>
			{/if}
		</div>
	{/if}

	{#if status === 'loading'}
		<div class="mt-4 flex flex-col gap-3" aria-busy="true">
			<Skeleton class="h-28 w-full" />
			<Skeleton class="h-28 w-full" />
		</div>
	{:else if status === 'error' || !list}
		<div
			class="mt-4 flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3"
		>
			<p role="alert" class="flex-1">{m.addons_load_error()}</p>
			<Button variant="secondary" size="sm" onclick={() => source.load()}>
				{m.action_retry()}
			</Button>
		</div>
	{:else}
		{#if list.toolsUnneeded}
			<ToolsUnneeded />
		{/if}
		<CatalogFilters bind:query bind:category {counts} total={shown.length} />
		{#each [{ id: 'added', title: m.addons_added_title(), empty: m.addons_added_empty(), items: lists.added }, { id: 'available', title: m.addons_available_title(), empty: m.addons_available_empty(), items: lists.available }] as group (group.id)}
			<!-- A group with nothing to show is hidden while a filter is on; with none, it says why it is empty. -->
			{#if group.items.length > 0 || !filtered}
				<section class="mt-6" aria-labelledby="addons-{group.id}">
					<h3 id="addons-{group.id}" class="mb-2 text-lg font-bold">
						{group.title}
						<span class="font-normal text-muted-foreground tabular-nums">
							· {group.items.length}
						</span>
					</h3>
					{#if group.items.length === 0}
						<p
							class="rounded-lg border border-dashed border-border p-4 text-muted-foreground"
						>
							{group.empty}
						</p>
					{:else}
						<ul class="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
							{#each group.items as addon (addon.id)}
								<AddonCard
									{addon}
									status={cardStatus(addon, editor.choices)}
									busy={pending.saving}
									toolsChecking={list?.toolsChecking ?? false}
									toolsAnswered={list?.toolsAnswered ?? false}
									toolsStalled={source.stalled}
									{query}
									hit={hits.get(addon.id) ?? null}
									blocked={directoryBlocked(addon, list.addons, editor.choices)}
									needsSso={addon.id === 'entra' && !ssoCovered}
									secret={addon.id === 'entra' ? secret : null}
									onadd={() => editor.add(addon)}
									onundo={() => editor.undo(addon)}
								/>
							{/each}
						</ul>
					{/if}
				</section>
			{/if}
		{/each}
	{/if}
</section>

<SaveBar />

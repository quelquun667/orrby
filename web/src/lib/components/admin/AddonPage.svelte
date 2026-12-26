<script lang="ts" module>
	import type { AddonId, AdminAddon } from '#lib/api/types.ts';
	import type { EditorAction, EditorScope } from '#lib/addons/addon-editor.svelte.ts';
	import { countChanges, isAdded } from '#lib/addons/model.ts';

	/**
	 * What the page of a component holds and sends: its own id only, so a
	 * refusal always comes back to the page that sent it. It removes, erases,
	 * and adds while the component is not added (read when asked: a removal
	 * saved makes it addable again).
	 */
	export function pageScope(id: () => AddonId, addons: () => readonly AdminAddon[]): EditorScope {
		return {
			ids: (other) => other === id(),
			get actions(): readonly EditorAction[] {
				const addon = addons().find((a) => a.id === id());
				return addon && !isAdded(addon) ? ['add', 'remove', 'erase'] : ['remove', 'erase'];
			}
		};
	}
</script>

<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import HourglassIcon from '@lucide/svelte/icons/hourglass';
	import SlidersHorizontalIcon from '@lucide/svelte/icons/sliders-horizontal';
	import { onMount, tick } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { AddonEditor } from '#lib/addons/addon-editor.svelte.ts';
	import { AddonsList } from '#lib/addons/admin-list.svelte.ts';
	import { rememberOpened } from '#lib/addons/last-opened.ts';
	import {
		cardStatus,
		countFor,
		directoryBlocked,
		entraGate,
		showsAccess,
		TOOLS_COMMAND
	} from '#lib/addons/model.ts';
	import { settingsFormFor } from '#lib/addons/registry.ts';
	import { sectionsOf } from '#lib/addons/sections.ts';
	import { textOf } from '#lib/addons/text.ts';
	import { copyText } from '#lib/clipboard.ts';
	import AddonAccessBlock from '#lib/components/admin/AddonAccessBlock.svelte';
	import AddonHeader from '#lib/components/admin/AddonHeader.svelte';
	import AddonRemoveDialog from '#lib/components/admin/AddonRemoveDialog.svelte';
	import AddonRemoveSection from '#lib/components/admin/AddonRemoveSection.svelte';
	import AddonSectionsNav, { goToSection } from '#lib/components/admin/AddonSectionsNav.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { barOf } from '#lib/forms/changed-fields.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The page of one component (Administration > Components > <name>): its
	 * header, the shortcuts to its sections, then "Add" (not added), its
	 * settings form, "Who can use it" and "Remove", with its own Save bar.
	 * What it sends goes in today's order, for its id only: the list first
	 * (a component added with a list is never open to everyone, even for an
	 * instant, so the list of a component being added is offered here before
	 * the add), then the add, removal or erase, then the settings. A refusal
	 * of the add or the removal shows in the banner at the top, which takes
	 * the focus. The page reads the list itself, and checks the Tools service
	 * as the catalogue does. [id]/+page.svelte mounts it in {#key}: each
	 * component's page starts from an empty state.
	 */
	let { id }: { id: AddonId } = $props();

	const source: AddonsList = new AddonsList({ lost: (): boolean => editor.total > 0 });
	const editor: AddonEditor = new AddonEditor(
		source,
		pageScope(
			() => id,
			() => source.addons
		)
	);

	const list = $derived(source.list);
	const addon = $derived(source.addons.find((a) => a.id === id) ?? null);
	const status = $derived(
		addon ? cardStatus(addon, editor.choices, editor.settings, editor.access) : null
	);
	// Does not depend on the choices: a new promise would mount the form again and lose its draft.
	const loader = $derived(settingsFormFor(id));
	const sections = $derived(
		addon && status ? sectionsOf(addon, status, loader !== undefined) : []
	);
	// "Settings" without a form is a line, not a section; a short page needs no shortcuts.
	const shortcuts = $derived(sections.filter((s) => s !== 'reglages' || loader !== undefined));
	const changing = $derived(
		status === 'will_add' || status === 'will_remove' || status === 'will_erase'
	);
	const blocked = $derived(
		addon && list ? directoryBlocked(addon, list.addons, editor.choices) : null
	);
	const count = $derived(addon && isAdded(addon) ? countFor(addon) : null);
	const name = $derived(addon ? textOf(addon.nameKey, addon.id) : textOf(`addon_${id}_name`, id));
	// Without a component to name, never the raw identifier (it goes in the sentence only): the name of one this version knows, while the list is read, or a generic title.
	const unavailableTitle = $derived(
		list && !addon
			? m.addon_page_unknown_title()
			: textOf(`addon_${id}_name`, '') || m.addon_page_generic_title()
	);

	let removeOpen = $state(false);
	/** The button that opened the dialog. */
	let opener: HTMLElement | null = null;

	function askRemove() {
		opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
		if (addon && editor.askRemove(addon)) removeOpen = true;
	}

	/**
	 * The dialog gives the focus back to the button that opened it. "Erase the
	 * data" of a removed component is gone once the erase is chosen: the focus
	 * then goes to the page's action button, which reads Undo.
	 */
	async function focusBack(event: Event) {
		const from = opener;
		if (!from || from.dataset.action !== 'erase') return;
		event.preventDefault();
		await tick();
		(from.isConnected
			? from
			: document.querySelector<HTMLElement>('[data-addon-page] [data-addon-action]')
		)?.focus();
	}

	let copied = $state(false);
	async function copyCommand() {
		if (await copyText(TOOLS_COMMAND)) {
			copied = true;
			toast.success(m.addons_tools_copied());
			setTimeout(() => (copied = false), 2000);
		} else {
			toast.error(m.addons_tools_copy_failed());
		}
	}

	onMount(() => rememberOpened(id));

	/*
	 * On arrival, once the list is read: the focus on the page's title, or,
	 * for an address with an anchor (/admin/components/entra#reglages), the
	 * page scrolls to that section and focuses its title. The section may not
	 * be there yet (the settings form is loaded on demand, and SvelteKit has
	 * already tried to scroll when it was not): a few renders are given to it.
	 */
	let arrived = false;
	async function arrive() {
		const anchor = decodeURIComponent(page.url.hash.slice(1));
		if (anchor !== '') {
			await loader?.().catch(() => undefined);
			for (let i = 0; i < 10; i++) {
				await tick();
				if (document.getElementById(anchor)) break;
				await new Promise((resolve) => setTimeout(resolve, 0));
			}
			if (goToSection(anchor)) return;
		}
		await tick();
		document.getElementById('addon-page-title')?.focus();
	}
	$effect(() => {
		if (source.status === 'loading' || arrived) return;
		arrived = true;
		void arrive();
	});

	// A refused save: the banner at the top takes the focus, so it is read first.
	let banner = $state<HTMLElement | null>(null);
	$effect(() => {
		if (editor.failure && editor.failure.kind !== 'cancelled') banner?.focus();
	});

	// The bar says the same in its number and in its names: one name per setting changed, and the list.
	const bar = $derived(
		barOf(editor.total, editor.settings[id], {
			choices: countChanges(editor.choices),
			list: editor.access[id] ? m.addon_page_section_access() : null
		})
	);

	$effect(() =>
		pending.register({
			get count() {
				return bar.count;
			},
			get detail() {
				return bar.detail;
			},
			save: () => editor.save(),
			discard: () => editor.discard()
		})
	);
</script>

<section
	class="max-w-4xl"
	aria-labelledby="addon-page-title"
	data-addon-page={id}
	data-addon={id}
	data-status={status ?? undefined}
>
	<!-- Always there, so a screen reader announces what changes in it: the check of the Tools service, then its result (#344). -->
	<p class="sr-only" role="status" data-tools-status>{source.toolsAnnouncement}</p>

	{#if addon && status}
		<AddonHeader
			{addon}
			{status}
			toolsChecking={list?.toolsChecking ?? false}
			toolsAnswered={list?.toolsAnswered ?? false}
		/>
	{:else}
		<!-- No component to name (still loading, not read, or an id this version does not have): a title that never repeats the identifier, and the way back. -->
		<nav aria-label={m.addon_page_breadcrumb()} class="mb-4 hidden md:block" data-breadcrumb>
			<ol class="flex items-center gap-1.5 text-sm">
				<li>
					<a
						href={resolve('/(app)/admin/components')}
						class="inline-flex items-center gap-1 font-semibold text-primary-ink hover:underline"
					>
						<ChevronLeftIcon class="size-4" aria-hidden="true" />
						{m.addons_title()}
					</a>
				</li>
				<li aria-hidden="true">
					<ChevronRightIcon class="size-4 text-muted-foreground" />
				</li>
				<li aria-current="page" class="text-muted-foreground">{unavailableTitle}</li>
			</ol>
		</nav>
		<h2 id="addon-page-title" tabindex="-1" class="text-xl font-bold outline-none">
			{unavailableTitle}
		</h2>
	{/if}

	{#if editor.failure?.kind === 'cancelled'}
		<!-- Closing the confirmation is a choice, not a failure: a plain note. -->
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
			tabindex="-1"
			bind:this={banner}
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

	{#if source.status === 'loading'}
		<div class="mt-4 flex flex-col gap-3" aria-busy="true">
			<Skeleton class="h-24 w-full" />
			<Skeleton class="h-40 w-full" />
		</div>
	{:else if source.status === 'error' || !list}
		<div
			class="mt-4 flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3"
		>
			<p role="alert" class="flex-1">{m.addons_load_error()}</p>
			<Button variant="secondary" size="sm" onclick={() => source.load()}>
				{m.action_retry()}
			</Button>
		</div>
	{:else if !addon || !status}
		<!-- An address of a component this version does not have (an old link, a newer server's id). -->
		<div class="mt-4 flex flex-col items-start gap-3" data-unknown>
			<p role="alert">{m.addon_page_unknown({ id })}</p>
			<a
				href={resolve('/(app)/admin/components')}
				class="font-semibold text-primary-ink underline"
			>
				{m.addon_page_back()}
			</a>
		</div>
	{:else}
		{#if shortcuts.length >= 3}
			<AddonSectionsNav
				sections={shortcuts}
				labels={addon.state === 'removed' ? { retirer: m.addon_page_erase_title() } : {}}
			/>
		{/if}

		{#if status === 'error'}
			<div
				role="alert"
				data-addon-error
				class="mt-5 flex flex-col gap-1.5 rounded-md border border-destructive/40 bg-destructive-soft p-3 text-sm"
			>
				<p class="flex items-center gap-2 font-semibold text-destructive">
					<CircleAlertIcon class="size-4 shrink-0" aria-hidden="true" />
					{m.addons_error_title()}
				</p>
				<p>{m.addons_error_text()}</p>
				<p class="rounded bg-card px-2 py-1.5 font-mono text-[0.8125rem] break-words">
					{addon.lastError ?? ''}
				</p>
				<p class="text-muted-foreground">{m.addons_error_hint()}</p>
			</div>
		{:else if status === 'waiting_tools' && list.toolsChecking && !list.toolsAnswered}
			<div
				data-tools-checking
				class="mt-5 flex flex-col gap-2 rounded-md border border-border bg-secondary p-3 text-sm"
			>
				<p class="flex items-center gap-2 font-semibold">
					<HourglassIcon class="size-4 shrink-0" aria-hidden="true" />
					{m.addons_tools_checking_title()}
				</p>
				<p>
					{source.stalled
						? m.addons_tools_checking_stalled()
						: m.addons_tools_checking_text()}
				</p>
			</div>
		{:else if status === 'waiting_tools'}
			<div
				data-tools-waiting
				class="mt-5 flex flex-col gap-2 rounded-md border border-warning/40 bg-warning-soft p-3 text-sm"
			>
				<p class="flex items-center gap-2 font-semibold text-warning">
					<HourglassIcon class="size-4 shrink-0" aria-hidden="true" />
					{m.addons_tools_title()}
				</p>
				<p>{m.addons_tools_text()}</p>
				<div class="flex flex-wrap items-center gap-2">
					<code
						class="rounded min-w-0 bg-card px-2 py-1.5 font-mono text-[0.8125rem] break-all"
					>
						{TOOLS_COMMAND}
					</code>
					<Button variant="secondary" size="sm" onclick={copyCommand}>
						{#if copied}
							<CheckIcon aria-hidden="true" />
						{:else}
							<CopyIcon aria-hidden="true" />
						{/if}
						{m.addons_tools_copy()}
					</Button>
				</div>
			</div>
		{/if}

		{#if sections.includes('ajouter')}
			<section
				id="ajouter"
				aria-labelledby="ajouter-title"
				class="mt-5 rounded-lg border border-border bg-card p-5"
			>
				<h3 id="ajouter-title" tabindex="-1" class="text-lg font-bold outline-none">
					{m.addon_page_section_add()}
				</h3>
				<p class="mt-2 max-w-prose text-muted-foreground">{m.addon_page_add_text()}</p>
				{#if status === 'removed' || (status === 'will_add' && addon.state === 'removed')}
					<p class="mt-2 text-sm text-muted-foreground" data-removed-note>
						{m.addons_removed_note()}
					</p>
				{/if}
				<div class="mt-4 flex flex-col items-start gap-2">
					<!-- One button for Add and Undo: the focus stays on it when the choice changes. -->
					<Button
						variant={changing ? 'secondary' : 'primary'}
						data-addon-action
						aria-label={changing
							? m.addons_action_undo_named({ name })
							: m.addons_action_add_named({ name })}
						aria-describedby={blocked && !changing ? 'addon-page-blocked' : undefined}
						disabled={pending.saving || (blocked !== null && !changing)}
						onclick={() => (changing ? editor.undo(addon) : editor.add(addon))}
					>
						{changing ? m.addons_action_undo() : m.addons_action_add()}
					</Button>
					{#if blocked && !changing}
						<p id="addon-page-blocked" class="text-sm text-muted-foreground">
							{blocked === 'entra'
								? m.addons_catalog_not_with_entra()
								: m.addons_catalog_not_with_ldap()}
						</p>
					{/if}
				</div>
			</section>
		{/if}

		{#if addon.state === 'added' && (status === 'running' || status === 'will_configure')}
			{#if loader}
				<!-- The form renders its own cards (Settings, Test, Sync): the page stacks them with the spacing of its other sections, and does not wrap them in another. -->
				<div class="mt-5 flex flex-col gap-5" data-settings-slot>
					{#await loader() then loaded}
						<loaded.default
							addonId={addon.id}
							onchange={(change) => editor.configure(addon.id, change)}
							refusal={editor.refusals[addon.id] ?? null}
							generation={editor.generations[addon.id] ?? 0}
							disabled={pending.saving}
							directoryGate={entraGate(list.addons, editor.choices)}
						/>
					{/await}
				</div>
			{:else}
				<p
					class="mt-5 flex items-center gap-2 text-sm text-muted-foreground"
					data-no-settings
				>
					<SlidersHorizontalIcon class="size-4 shrink-0" aria-hidden="true" />
					{m.addon_page_no_settings()}
				</p>
			{/if}
		{/if}

		{#if showsAccess(addon, status)}
			<!-- Who can use it: for a component that serves people, added or being added (before the add: #78). -->
			<section
				id="acces"
				aria-labelledby="acces-title"
				class="mt-5 rounded-lg border border-border bg-card p-5"
			>
				<h3 id="acces-title" tabindex="-1" class="text-lg font-bold outline-none">
					{m.addon_page_section_access()}
				</h3>
				<div class="mt-3">
					<AddonAccessBlock
						bare
						{addon}
						draft={editor.access[addon.id] ?? null}
						kept={editor.kept[addon.id] ?? null}
						onreload={() => void editor.reread()}
						refusal={editor.accessRefusals[addon.id] ?? null}
						disabled={pending.saving}
						onchange={(draft) => editor.setList(addon, draft)}
					/>
				</div>
				<!-- A chosen list says its own count (or that nobody is in it) inside the block:
				     only "everyone", where the block says nothing, is said here. -->
				{#if count?.everyone && editor.access[addon.id] == null}
					<p class="mt-3 text-sm text-muted-foreground" data-people-count>
						{m.addon_page_everyone()}
					</p>
				{/if}
			</section>
		{/if}

		{#if sections.includes('retirer')}
			<AddonRemoveSection
				{addon}
				{status}
				busy={pending.saving}
				onremove={askRemove}
				onerase={askRemove}
				onundo={() => editor.undo(addon)}
			/>
		{/if}
	{/if}
</section>

<AddonRemoveDialog
	bind:open={removeOpen}
	addon={editor.removing}
	onconfirm={(data, typed) => editor.confirmRemove(data, typed)}
	oncloseautofocus={focusBack}
/>
<SaveBar />

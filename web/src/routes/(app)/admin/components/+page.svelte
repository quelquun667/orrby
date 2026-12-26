<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { tick } from 'svelte';
	import type { AdminAddon } from '#lib/api/index.ts';
	import { AddonEditor } from '#lib/addons/addon-editor.svelte.ts';
	import { AddonsList } from '#lib/addons/admin-list.svelte.ts';
	import { cardStatus, entraGate, showsAccess, split } from '#lib/addons/model.ts';
	import { settingsFormFor } from '#lib/addons/registry.ts';
	import AddonAccessBlock from '#lib/components/admin/AddonAccessBlock.svelte';
	import AddonCard from '#lib/components/admin/AddonCard.svelte';
	import AddonRemoveDialog from '#lib/components/admin/AddonRemoveDialog.svelte';
	import ToolsUnneeded from '#lib/components/admin/ToolsUnneeded.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Components: the components compiled into Orrby, those
	 * that are added and those that are available. "Add" and "Remove" only
	 * mark a change; the "Save" bar applies all of them in one call
	 * (POST /admin/addons/apply), and leaving with changes opens the leave
	 * dialog, as on the other settings pages. The settings of a component
	 * (its form under the card) are pending changes too: "Save" sends them
	 * (PUT /admin/addons/{id}/settings) after the adds and the removals. "Who can
	 * use it" (#78) is a pending change too, and its lists are sent FIRST
	 * (PUT /admin/addons/{id}/access), before the adds: a component added with a
	 * list is never open to everyone, even for an instant. Only a
	 * running component has a form, so there is nothing to order between a
	 * component added and its settings in the same save; removing a component
	 * drops its pending settings. Removing asks what becomes of
	 * the data (keep, or erase after typing the identifier). A component
	 * removed with its data kept can have it erased later, through the same
	 * dialog (#173). The list and the save live in AddonsList and AddonEditor.
	 */
	const source: AddonsList = new AddonsList({ lost: (): boolean => editor.total > 0 });
	const editor: AddonEditor = new AddonEditor(source, {
		ids: () => true,
		actions: ['add', 'remove', 'erase']
	});

	let removeOpen = $state(false);

	const list = $derived(source.list);
	const status = $derived(source.status);
	const lists = $derived(split(source.addons));

	/** The button that opened the dialog. */
	let opener: HTMLElement | null = null;

	function askRemove(addon: AdminAddon) {
		opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
		if (editor.askRemove(addon)) removeOpen = true;
	}

	/**
	 * The dialog gives the focus back to the button that opened it. "Erase the
	 * data" of a removed card is gone once the erase is chosen: the focus then
	 * goes to the card's first button, which reads Undo.
	 */
	async function focusBack(event: Event) {
		const from = opener;
		const id = editor.removing?.id;
		if (!from || !id || from.dataset.action !== 'erase') return;
		event.preventDefault();
		await tick();
		const card = document.querySelector<HTMLElement>(`[data-addon="${CSS.escape(id)}"]`);
		(from.isConnected ? from : card?.querySelector<HTMLElement>('button'))?.focus();
	}

	$effect(() =>
		pending.register({
			get count() {
				return editor.total;
			},
			save: () => editor.save(),
			discard: () => editor.discard()
		})
	);
</script>

<section class="max-w-3xl" aria-labelledby="addons-title">
	<h2 id="addons-title" class="text-xl font-bold">{m.addons_title()}</h2>
	<p class="mt-1 text-muted-foreground">{m.addons_intro()}</p>
	<!-- Always there, so a screen reader announces what changes in it: the check of the Tools service, then its result (#344). -->
	<p class="sr-only" role="status" data-tools-status>{source.toolsAnnouncement}</p>

	{#if editor.failure?.kind === 'cancelled'}
		<!-- Closing the confirmation is a choice, not a failure: a plain note, as the settings of this page and the other pages say it. -->
		<p
			role="status"
			data-failure="cancelled"
			class="mt-4 rounded-lg border border-border bg-secondary p-3 text-sm"
		>
			{m.confirm_cancelled_note()}
		</p>
	{:else if editor.failure}
		<div
			role="alert"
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
		{#each [{ id: 'added', title: m.addons_added_title(), empty: m.addons_added_empty(), items: lists.added }, { id: 'available', title: m.addons_available_title(), empty: m.addons_available_empty(), items: lists.available }] as group (group.id)}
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
					<ul class="grid gap-3">
						{#each group.items as addon (addon.id)}
							<AddonCard
								{addon}
								status={cardStatus(
									addon,
									editor.choices,
									editor.settings,
									editor.access
								)}
								busy={pending.saving}
								toolsChecking={list?.toolsChecking ?? false}
								toolsStalled={source.stalled}
								onadd={() => editor.add(addon)}
								onremove={() => askRemove(addon)}
								onerase={() => askRemove(addon)}
								onundo={() => editor.undo(addon)}
							>
								{@const shown = cardStatus(
									addon,
									editor.choices,
									editor.settings,
									editor.access
								)}
								{@const loader =
									addon.state === 'added' ? settingsFormFor(addon.id) : undefined}
								<!-- Who can use it: for a component that serves people, added or being added. -->
								{#if showsAccess(addon, shown)}
									<AddonAccessBlock
										{addon}
										draft={editor.access[addon.id] ?? null}
										kept={editor.kept[addon.id] ?? null}
										onreload={() => void editor.reread()}
										refusal={editor.accessRefusals[addon.id] ?? null}
										disabled={pending.saving}
										onchange={(draft) => editor.setList(addon, draft)}
									/>
								{/if}
								<!-- Its settings, loaded when the card shows them (never for Notes and video previews). -->
								{#if loader && (shown === 'running' || shown === 'will_configure')}
									<!-- `loader` does not depend on the choices: a new promise would mount the form again and lose its draft. -->
									{#await loader() then loaded}
										<loaded.default
											addonId={addon.id}
											onchange={(change) =>
												editor.configure(addon.id, change)}
											refusal={editor.refusals[addon.id] ?? null}
											generation={editor.generations[addon.id] ?? 0}
											disabled={pending.saving}
											directoryGate={entraGate(list.addons, editor.choices)}
										/>
									{/await}
								{/if}
							</AddonCard>
						{/each}
					</ul>
				{/if}
			</section>
		{/each}
	{/if}
</section>

<AddonRemoveDialog
	bind:open={removeOpen}
	addon={editor.removing}
	onconfirm={(data, typed) => editor.confirmRemove(data, typed)}
	oncloseautofocus={focusBack}
/>
<SaveBar />

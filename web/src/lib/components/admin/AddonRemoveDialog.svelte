<script lang="ts">
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { api } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import type { AddonImpact, AdminAddon } from '#lib/api/types.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { canErase, confirmMatches } from '#lib/addons/model.ts';
	import { countText, textOf } from '#lib/addons/text.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The removal of a component: keep its data (the default) or erase it.
	 * The counts and warnings come from the server when the dialog opens.
	 * Erasing is confirmed by typing the component's identifier ("notes"),
	 * compared exactly: it is not its translated name, and the dialog says
	 * so. Nothing is sent from here: "Remove" only adds the choice to the
	 * page's pending changes; "Save" applies them.
	 *
	 * For a component removed with its data kept (#173), the same dialog
	 * erases only: no keep/erase choice (keeping is what it does already),
	 * the same counts, the same typed identifier, the same wait for the
	 * counts before erasing.
	 */
	let {
		open = $bindable(false),
		addon,
		onconfirm,
		oncloseautofocus
	}: {
		open?: boolean;
		addon: AdminAddon | null;
		onconfirm: (data: 'keep' | 'erase', typed: string) => void;
		/** Where the focus goes once closed; without preventDefault, back to the button that opened it. */
		oncloseautofocus?: (event: Event) => void;
	} = $props();

	let data = $state<'keep' | 'erase'>('keep');
	let typed = $state('');
	let impact = $state<AddonImpact | null>(null);
	let impactStatus = $state<'loading' | 'ready' | 'error'>('loading');

	const id = $derived(addon?.id ?? '');
	const name = $derived(addon ? textOf(addon.nameKey, addon.id) : '');
	/** Removed with its data kept: the dialog only erases. */
	const eraseOnly = $derived(addon !== null && canErase(addon));
	const erasing = $derived(eraseOnly || data === 'erase');
	// Erasing waits for the counts: nobody erases without having seen what is deleted.
	const counted = $derived(impactStatus === 'ready' && impact !== null);
	const ready = $derived(!erasing || (counted && confirmMatches(id, typed)));
	const wrong = $derived(erasing && typed !== '' && !confirmMatches(id, typed));

	/** The last count asked for: an older answer (a retry, a dialog reopened) is dropped. */
	let asked = 0;
	function loadImpact(wanted: string) {
		const mine = ++asked;
		impact = null;
		impactStatus = 'loading';
		api.addonImpact(wanted).then(
			(result) => {
				if (mine !== asked) return;
				impact = result;
				impactStatus = 'ready';
			},
			() => {
				if (mine === asked) impactStatus = 'error';
			}
		);
	}

	// A fresh dialog each time: the keep choice (erase for a removed component),
	// an empty field, the count read again.
	$effect(() => {
		if (!open || !addon) return;
		data = canErase(addon) ? 'erase' : 'keep';
		typed = '';
		loadImpact(addon.id);
		return () => {
			asked++;
		};
	});

	function submit(event: Event) {
		event.preventDefault();
		if (!ready) return;
		onconfirm(erasing ? 'erase' : 'keep', typed);
		open = false;
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirstControl} onCloseAutoFocus={oncloseautofocus}>
		<form class="grid gap-4" onsubmit={submit}>
			<Dialog.Header>
				<Dialog.Title>
					{eraseOnly ? m.addons_erase_title({ name }) : m.addons_remove_title({ name })}
				</Dialog.Title>
				<Dialog.Description>
					{eraseOnly ? m.addons_erase_text() : m.addons_remove_text()}
				</Dialog.Description>
				<p class="text-sm text-muted-foreground" data-export-note>
					{session.canExport ? m.addons_remove_export_on() : m.addons_remove_export_off()}
				</p>
			</Dialog.Header>

			{#if !eraseOnly}
				<fieldset class="grid gap-2">
					<legend class="mb-1 font-semibold">{m.addons_remove_choice()}</legend>
					<label
						class="flex cursor-pointer items-start gap-3 rounded-md border border-border p-3 has-[:checked]:border-primary has-[:checked]:bg-primary-soft"
					>
						<input
							type="radio"
							name="addon-data"
							value="keep"
							bind:group={data}
							class="mt-1 size-4 accent-primary"
						/>
						<span>
							<span class="block font-semibold">{m.addons_remove_keep()}</span>
							<span class="block text-sm text-muted-foreground">
								{m.addons_remove_keep_text()}
							</span>
						</span>
					</label>
					<label
						class="flex cursor-pointer items-start gap-3 rounded-md border border-border p-3 has-[:checked]:border-destructive has-[:checked]:bg-destructive-soft"
					>
						<input
							type="radio"
							name="addon-data"
							value="erase"
							bind:group={data}
							class="mt-1 size-4 accent-destructive"
						/>
						<span>
							<span class="block font-semibold">{m.addons_remove_erase()}</span>
							<span class="block text-sm text-muted-foreground">
								{m.addons_remove_erase_text()}
							</span>
						</span>
					</label>
				</fieldset>
			{/if}

			<section aria-labelledby="addon-impact-title" aria-live="polite" class="text-sm">
				<h3 id="addon-impact-title" class="mb-1 font-semibold">
					{m.addons_impact_title()}
				</h3>
				{#if impactStatus === 'loading'}
					<p class="text-muted-foreground">{m.addons_impact_loading()}</p>
				{:else if impactStatus === 'error' || !impact}
					<div
						role="alert"
						class="flex flex-wrap items-center gap-2 text-muted-foreground"
					>
						<p class="flex-1">
							{eraseOnly ? m.addons_erase_impact_error() : m.addons_impact_error()}
						</p>
						<Button
							type="button"
							variant="secondary"
							size="sm"
							onclick={() => loadImpact(id)}
						>
							{m.action_retry()}
						</Button>
					</div>
				{:else}
					{#if impact.counts.length === 0}
						<p class="text-muted-foreground">{m.addons_impact_empty()}</p>
					{:else}
						<ul class="list-inside list-disc">
							{#each impact.counts as count (count.labelKey)}
								<li class="tabular-nums">
									{countText(count.labelKey, count.count)}
								</li>
							{/each}
						</ul>
					{/if}
					{#each impact.warnings as warning (warning)}
						<p class="mt-2 flex items-start gap-2 text-warning">
							<TriangleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
							<span>{textOf(warning, warning)}</span>
						</p>
					{/each}
				{/if}
			</section>

			{#if erasing}
				<Field
					id="addon-confirm"
					label={m.addons_confirm_label()}
					bind:value={typed}
					hint={m.addons_confirm_hint({ id })}
					error={wrong ? m.addons_confirm_wrong({ id }) : null}
					autocomplete="off"
					autocapitalize="off"
					spellcheck={false}
				/>
			{/if}

			<Dialog.Footer>
				<!-- type="button": inside the form, a bare button would submit it and keep the data. -->
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button
					type="submit"
					variant={erasing ? 'destructive' : 'primary'}
					disabled={!ready}
				>
					{eraseOnly
						? m.addons_action_erase()
						: erasing
							? m.addons_remove_confirm_erase()
							: m.addons_remove_confirm_keep()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

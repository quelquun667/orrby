<script lang="ts">
	import { quotaSettingsOf, type QuotaChoice, type QuotaDraft } from '#lib/admin/quotas.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The quota of a group or of a team space, in its page's draft (v0.6,
	 * #274): no quota of its own, a limit in gigabytes with its alert and
	 * its mode at 100 %, or (a group only) no limit at all. It only edits
	 * the draft; the page sends it on "Save" (#lib/admin/teams-pending.ts).
	 */
	let {
		draft = $bindable(),
		id,
		title,
		noneLabel,
		unlimited = false,
		disabled = false
	}: {
		draft: QuotaDraft;
		/** Prefix of the controls' ids, unique on the page. */
		id: string;
		title: string;
		noneLabel: string;
		/** Offer "No limit" (a group; never a team space). */
		unlimited?: boolean;
		disabled?: boolean;
	} = $props();

	const input =
		'h-9 rounded-md border border-border-strong bg-background px-2 text-sm disabled:opacity-70';
	const invalid = $derived(quotaSettingsOf(draft) === null);
</script>

<fieldset {disabled} class="grid gap-2">
	<legend class="mb-1 text-sm font-semibold">{title}</legend>
	<div class="flex flex-wrap items-center gap-2">
		<label class="sr-only" for="{id}-choice">{title}</label>
		<select
			id="{id}-choice"
			class={input}
			value={draft.choice}
			onchange={(e) => (draft = { ...draft, choice: e.currentTarget.value as QuotaChoice })}
		>
			<option value="inherit">{noneLabel}</option>
			<option value="limit">{m.quotas_user_limit()}</option>
			{#if unlimited || draft.choice === 'unlimited'}
				<option value="unlimited">{m.quotas_user_unlimited()}</option>
			{/if}
		</select>
		{#if draft.choice === 'limit'}
			<span class="inline-flex items-center gap-1">
				<input
					id="{id}-gb"
					class={[input, 'w-24']}
					inputmode="decimal"
					aria-label={m.quotas_gb_label()}
					aria-invalid={invalid ? 'true' : undefined}
					aria-describedby={invalid ? `${id}-error` : undefined}
					value={draft.gb}
					oninput={(e) => (draft = { ...draft, gb: e.currentTarget.value })}
				/>
				<span class="text-sm">{m.quotas_gb()}</span>
			</span>
			<label class="inline-flex items-center gap-1 text-sm">
				<span>{m.quotas_alert_label()}</span>
				<input
					id="{id}-alert"
					class={[input, 'w-16']}
					inputmode="numeric"
					placeholder="%"
					value={draft.alert}
					oninput={(e) => (draft = { ...draft, alert: e.currentTarget.value })}
				/>
			</label>
			<label class="sr-only" for="{id}-mode">{m.quotas_mode_label()}</label>
			<select
				id="{id}-mode"
				class={input}
				value={draft.mode}
				onchange={(e) =>
					(draft = { ...draft, mode: e.currentTarget.value as QuotaDraft['mode'] })}
			>
				<option value="">{m.quotas_mode_server()}</option>
				<option value="block">{m.quotas_mode_block()}</option>
				<option value="warn">{m.quotas_mode_warn()}</option>
			</select>
		{/if}
	</div>
	{#if invalid}
		<p id="{id}-error" class="text-sm text-destructive">{m.quotas_bytes_invalid()}</p>
	{/if}
</fieldset>

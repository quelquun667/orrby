<script lang="ts">
	import { SvelteMap } from 'svelte/reactivity';
	import {
		bytesFromGb,
		gbFromBytes,
		limitText,
		sameSettings,
		sourceText,
		stateText
	} from '#lib/admin/quotas.ts';
	import type { QuotaFullMode, QuotaSettings, User } from '#lib/api/types.ts';
	import type { UserSection } from '#lib/admin/user-sections.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Users page, v0.6 (#274): the quota of each person. "Inherited" takes
	 * their groups' (the largest), else the server's default; a limit in
	 * gigabytes, or no limit at all. The alert threshold and the mode at
	 * 100 % apply with the person's own limit. It keeps its own pending
	 * changes and hands them to the page through `section` (see
	 * #lib/admin/user-sections.ts): left undefined, it sends nothing.
	 */
	let { users, section = $bindable() }: { users: readonly User[]; section?: UserSection } =
		$props();

	type Choice = 'inherit' | 'limit' | 'unlimited';
	interface Draft {
		choice: Choice;
		gb: string;
		alert: string;
		mode: '' | QuotaFullMode;
	}

	const drafts = new SvelteMap<number, Draft>();
	const input =
		'h-8 rounded-md border border-input bg-background px-2 text-sm focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none';

	const ownOf = (u: User): QuotaSettings =>
		u.quota ?? { bytes: u.quotaBytes, unlimited: false, alertPercent: null, fullMode: null };

	function draftOf(u: User): Draft {
		const own = ownOf(u);
		return (
			drafts.get(u.id) ?? {
				choice: own.unlimited ? 'unlimited' : own.bytes === null ? 'inherit' : 'limit',
				gb: gbFromBytes(own.bytes, getLocale()),
				alert: own.alertPercent === null ? '' : String(own.alertPercent),
				mode: own.fullMode ?? ''
			}
		);
	}

	/** The settings a draft sends, or null while it is not valid. */
	function settingsOf(d: Draft): QuotaSettings | null {
		if (d.choice !== 'limit') {
			return {
				bytes: null,
				unlimited: d.choice === 'unlimited',
				alertPercent: null,
				fullMode: null
			};
		}
		const bytes = bytesFromGb(d.gb);
		const alert = d.alert.trim() === '' ? null : Number(d.alert);
		if (
			bytes === null ||
			(alert !== null && (!Number.isInteger(alert) || alert < 1 || alert > 100))
		)
			return null;
		return {
			bytes,
			unlimited: false,
			alertPercent: alert,
			fullMode: d.mode === '' ? null : d.mode
		};
	}

	function edit(u: User, change: Partial<Draft>) {
		drafts.set(u.id, { ...draftOf(u), ...change });
	}

	/** The people whose quota changed (or does not read yet). */
	const changed = $derived(
		users.filter((u) => {
			const d = drafts.get(u.id);
			if (!d) return false;
			const s = settingsOf(d);
			return s === null || !sameSettings(s, ownOf(u));
		})
	);

	$effect(() => {
		const count = changed.length;
		section =
			count === 0
				? undefined
				: {
						count,
						patchFor(userId) {
							const u = users.find((x) => x.id === userId);
							const d = drafts.get(userId);
							if (!u || !d) return undefined;
							const s = settingsOf(d);
							// An unreadable draft is sent as it is: the server answers 422.
							if (s === null)
								return {
									quota: {
										bytes: -1,
										unlimited: false,
										alertPercent: null,
										fullMode: null
									}
								};
							return sameSettings(s, ownOf(u)) ? undefined : { quota: s };
						},
						settle(userIds) {
							for (const id of userIds) drafts.delete(id);
						},
						discard() {
							drafts.clear();
						}
					};
	});
</script>

<section class="flex flex-col gap-3 rounded-xl border bg-card p-4" aria-labelledby="user-quotas">
	<div>
		<h2 id="user-quotas" class="text-base font-bold">{m.quotas_user_title()}</h2>
		<p class="text-sm text-muted-foreground">{m.quotas_user_help()}</p>
	</div>
	<ul class="flex flex-col divide-y">
		{#each users as u (u.id)}
			{const d = $derived(draftOf(u))}
			{const invalid = $derived(drafts.has(u.id) && settingsOf(d) === null)}
			<li class="flex flex-col gap-2 py-2 sm:flex-row sm:items-center sm:gap-3">
				<div class="min-w-0 sm:w-44">
					<p class="truncate text-sm font-medium">{u.username}</p>
					{#if u.effectiveQuota}
						<p class="text-xs text-muted-foreground">
							{m.quotas_user_effective({
								limit: limitText(u.effectiveQuota),
								source: sourceText(u.effectiveQuota)
							})}
						</p>
						{#if stateText(u.effectiveQuota.state)}
							<p class="text-xs text-destructive">
								{stateText(u.effectiveQuota.state)}
							</p>
						{/if}
					{/if}
				</div>
				<div class="flex flex-wrap items-center gap-2">
					<select
						class={input}
						aria-label={m.quotas_user_choice({ name: u.username })}
						value={d.choice}
						onchange={(e) => edit(u, { choice: e.currentTarget.value as Choice })}
					>
						<option value="inherit">{m.quotas_user_inherit()}</option>
						<option value="limit">{m.quotas_user_limit()}</option>
						<option value="unlimited">{m.quotas_user_unlimited()}</option>
					</select>
					{#if d.choice === 'limit'}
						<input
							class={[input, 'w-20']}
							inputmode="decimal"
							aria-label={m.quotas_gb_label()}
							aria-invalid={invalid ? 'true' : undefined}
							value={d.gb}
							oninput={(e) => edit(u, { gb: e.currentTarget.value })}
						/>
						<span class="text-sm">{m.quotas_gb()}</span>
						<input
							class={[input, 'w-16']}
							inputmode="numeric"
							placeholder="%"
							aria-label={m.quotas_alert_label()}
							value={d.alert}
							oninput={(e) => edit(u, { alert: e.currentTarget.value })}
						/>
						<select
							class={input}
							aria-label={m.quotas_mode_label()}
							value={d.mode}
							onchange={(e) =>
								edit(u, { mode: e.currentTarget.value as Draft['mode'] })}
						>
							<option value="">{m.quotas_mode_server()}</option>
							<option value="block">{m.quotas_mode_block()}</option>
							<option value="warn">{m.quotas_mode_warn()}</option>
						</select>
					{/if}
				</div>
				{#if invalid}
					<p class="text-sm text-destructive">{m.quotas_bytes_invalid()}</p>
				{/if}
			</li>
		{/each}
	</ul>
</section>

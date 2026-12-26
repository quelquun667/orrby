<script lang="ts">
	import { passwordChangeCount } from '#lib/admin/password-changes.ts';
	import { api } from '#lib/api/index.ts';
	import { ApiError } from '#lib/api/client.ts';
	import type { AdminPasswordRules, PasswordRule } from '#lib/api/types.ts';
	import {
		RULE_MIN_KINDS_HIGH,
		RULE_MIN_LENGTH_HIGH,
		RULE_MIN_LENGTH_LOW,
		ruleFromDirectory,
		setPasswordRules,
		type PasswordKind
	} from '#lib/auth/rules.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import type { PendingGroup } from '#lib/forms/pending-group.svelte.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Security, the password rules of accounts and links
	 * (#275). Every change waits for the Save bar of the app shell (owner's
	 * decision, 2026-11-15): leaving with changes asks first. A rule applies
	 * to the passwords set from now on; an older one is flagged at its next
	 * sign-in, never refused.
	 *
	 * The accounts' rule can follow the directory's (#307): the case is
	 * grey without a directory component, and while it is ticked the rule
	 * shown is the one read from the directory, read-only. The links' rule
	 * never follows it.
	 */

	/** The page's group of pending changes (1.8: Orrby's address shares the save bar); alone, the panel registers itself. */
	let { group }: { group?: PendingGroup } = $props();

	type RuleName = 'accounts' | 'links';
	const RULES: { name: RuleName; title: () => string; hint: () => string }[] = [
		{ name: 'accounts', title: m.passwords_accounts_title, hint: m.passwords_accounts_hint },
		{ name: 'links', title: m.passwords_links_title, hint: m.passwords_links_hint }
	];
	const KINDS: { kind: PasswordKind; label: () => string }[] = [
		{ kind: 'upper', label: m.passwords_kind_upper },
		{ kind: 'lower', label: m.passwords_kind_lower },
		{ kind: 'digit', label: m.passwords_kind_digit },
		{ kind: 'special', label: m.passwords_kind_special }
	];
	const KIND_COUNTS = Array.from({ length: RULE_MIN_KINDS_HIGH + 1 }, (_, n) => n);
	const field =
		'h-10 w-full rounded-md border border-input bg-secondary px-2 text-base outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:cursor-not-allowed disabled:opacity-60 pointer-coarse:h-11';

	let saved = $state<AdminPasswordRules | null>(null);
	let draft = $state<AdminPasswordRules | null>(null);
	/** The minimum lengths as typed. */
	let lengths = $state<Record<RuleName, string>>({ accounts: '', links: '' });
	let errors = $state<Record<string, string>>({});
	let failed = $state(false);

	function load(rules: AdminPasswordRules) {
		saved = structuredClone(rules);
		draft = structuredClone(rules);
		lengths = {
			accounts: String(rules.accounts.minLength),
			links: String(rules.links.minLength)
		};
		errors = {};
	}

	$effect(() => {
		api.teams.passwords.adminRules().then(load, () => (failed = true));
	});

	/** The accounts' rule is the directory's: shown, not editable. */
	const following = $derived(draft?.followDirectory ?? false);

	function setFollow(on: boolean) {
		if (!draft || !saved) return;
		draft.followDirectory = on;
		if (on) {
			// What it will be once saved: the last rule read, when there is one.
			if (draft.directory)
				draft.accounts = ruleFromDirectory(
					draft.directory.minLength,
					draft.directory.complex
				);
		} else if (!saved.followDirectory) {
			draft.accounts = structuredClone($state.snapshot(saved.accounts));
		}
		lengths.accounts = String(draft.accounts.minLength);
	}

	function typedLength(name: RuleName): number {
		const text = lengths[name].trim();
		return /^\d{1,3}$/.test(text) ? Number(text) : NaN;
	}

	function differs(a: PasswordRule, b: PasswordRule, typed: number): boolean {
		return (
			typed !== b.minLength ||
			a.minKinds !== b.minKinds ||
			KINDS.some(({ kind }) => a[kind] !== b[kind])
		);
	}

	const count = $derived.by(() => {
		if (!saved || !draft) return 0;
		return passwordChangeCount(
			{
				accounts: differs(draft.accounts, saved.accounts, typedLength('accounts')),
				links: differs(draft.links, saved.links, typedLength('links')),
				flagOutsideRule: draft.flagOutsideRule !== saved.flagOutsideRule,
				followDirectory: draft.followDirectory !== saved.followDirectory
			},
			draft.followDirectory
		);
	});

	async function save() {
		if (!draft) return;
		const next = structuredClone($state.snapshot(draft)) as AdminPasswordRules;
		const local: Record<string, string> = {};
		for (const { name } of RULES) {
			// A followed rule is the directory's: the server sets it.
			if (name === 'accounts' && next.followDirectory) continue;
			const n = typedLength(name);
			if (!(n >= RULE_MIN_LENGTH_LOW && n <= RULE_MIN_LENGTH_HIGH))
				local[`${name}.minLength`] = 'invalid';
			next[name].minLength = n;
		}
		errors = local;
		if (Object.keys(local).length > 0) {
			pending.nudge();
			throw new Error('invalid');
		}
		try {
			const rules = await api.teams.passwords.saveRules({
				accounts: next.accounts,
				links: next.links,
				flagOutsideRule: next.flagOutsideRule,
				followDirectory: next.followDirectory
			});
			setPasswordRules({
				accounts: rules.accounts,
				links: rules.links,
				flagOutsideRule: rules.flagOutsideRule
			});
			load(rules);
		} catch (error) {
			if (error instanceof ApiError && error.fields) errors = { ...error.fields };
			throw error;
		}
	}

	function discard() {
		if (saved) load(saved);
	}

	$effect(() => {
		const source = {
			get count() {
				return count;
			},
			save,
			discard
		};
		return group ? group.add(source) : pending.register(source);
	});

	function kindsLabel(n: number): string {
		if (n === 0) return m.passwords_min_kinds_none();
		return n === 1 ? m.passwords_min_kinds_one() : m.passwords_min_kinds_n({ count: n });
	}

	function readLine(rule: NonNullable<AdminPasswordRules['directory']>): string {
		const params = {
			date: formatExactDate(new Date(rule.readAt), getLocale()),
			length: rule.minLength
		};
		return rule.complex
			? m.passwords_follow_read_complex(params)
			: m.passwords_follow_read_simple(params);
	}
</script>

<section aria-labelledby="passwords-title" class="flex flex-col gap-4">
	<div>
		<h2 id="passwords-title" class="text-lg font-semibold">{m.passwords_title()}</h2>
		<p class="text-sm text-muted-foreground">{m.passwords_intro()}</p>
	</div>

	{#if failed}
		<p role="alert" class="text-sm text-destructive">{m.err_generic()}</p>
	{:else if !draft}
		<Skeleton class="h-48 w-full" />
	{:else}
		<div class="flex items-start gap-3 rounded-lg border p-4" data-follow-directory>
			<Switch
				checked={draft.followDirectory}
				onCheckedChange={setFollow}
				disabled={!draft.directoryAvailable && !draft.followDirectory}
				aria-labelledby="passwords-follow"
				aria-describedby="passwords-follow-hint"
			/>
			<div>
				<span id="passwords-follow" class="font-medium">{m.passwords_follow_label()}</span>
				<p id="passwords-follow-hint" class="text-sm text-muted-foreground">
					{m.passwords_follow_hint()}
				</p>
				{#if !draft.directoryAvailable}
					<p class="mt-1 text-sm text-muted-foreground" data-follow-unavailable>
						{m.passwords_follow_unavailable()}
					</p>
				{/if}
				{#if draft.directory}
					<p class="mt-1 text-sm" data-follow-read>{readLine(draft.directory)}</p>
				{:else if draft.directoryAvailable}
					<p class="mt-1 text-sm text-muted-foreground" data-follow-read>
						{m.passwords_follow_unread()}
					</p>
				{/if}
			</div>
		</div>
		<div class="grid gap-4 lg:grid-cols-2">
			{#each RULES as { name, title, hint } (name)}
				{const locked = $derived(name === 'accounts' && following)}
				<div class="flex flex-col gap-4 rounded-lg border p-4" data-rule={name}>
					<div>
						<h3 class="font-semibold">{title()}</h3>
						<p class="text-sm text-muted-foreground">{hint()}</p>
						{#if locked}
							<p class="mt-1 text-sm text-muted-foreground" data-rule-locked>
								{m.passwords_follow_locked()}
							</p>
						{/if}
					</div>
					<Field
						id="passwords-{name}-min"
						label={m.passwords_min_length()}
						bind:value={lengths[name]}
						inputmode="numeric"
						disabled={locked}
						error={errors[`${name}.minLength`]
							? m.passwords_err_min_length({
									low: RULE_MIN_LENGTH_LOW,
									high: RULE_MIN_LENGTH_HIGH
								})
							: undefined}
						hint={m.passwords_min_length_hint({
							low: RULE_MIN_LENGTH_LOW,
							high: RULE_MIN_LENGTH_HIGH
						})}
					/>
					<div class="flex flex-col gap-1">
						<label for="passwords-{name}-kinds" class="text-sm font-medium">
							{m.passwords_min_kinds_label()}
						</label>
						<select
							id="passwords-{name}-kinds"
							class={field}
							bind:value={draft[name].minKinds}
							disabled={locked}
							aria-describedby="passwords-{name}-kinds-hint"
						>
							{#each KIND_COUNTS as n (n)}
								<option value={n}>{kindsLabel(n)}</option>
							{/each}
						</select>
						<p id="passwords-{name}-kinds-hint" class="text-sm text-muted-foreground">
							{m.passwords_min_kinds_hint()}
						</p>
					</div>
					<fieldset class="flex flex-col gap-3">
						<legend class="mb-2 text-sm font-medium">
							{m.passwords_kinds_legend()}
						</legend>
						{#each KINDS as { kind, label } (kind)}
							<div class="flex items-center gap-3">
								<Switch
									bind:checked={draft[name][kind]}
									disabled={locked}
									aria-labelledby="passwords-{name}-{kind}"
								/>
								<span id="passwords-{name}-{kind}">{label()}</span>
							</div>
						{/each}
					</fieldset>
				</div>
			{/each}
		</div>
		<div class="flex items-start gap-3 rounded-lg border p-4">
			<Switch bind:checked={draft.flagOutsideRule} aria-labelledby="passwords-flag" />
			<div>
				<span id="passwords-flag" class="font-medium">{m.passwords_flag_label()}</span>
				<p class="text-sm text-muted-foreground">{m.passwords_flag_hint()}</p>
			</div>
		</div>
	{/if}
</section>

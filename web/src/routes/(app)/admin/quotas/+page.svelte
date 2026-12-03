<script lang="ts">
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import { toast } from 'svelte-sonner';
	import {
		bytesFromGb,
		gbFromBytes,
		normalPattern,
		ruleKey,
		rulesChanges,
		type RuleInput
	} from '#lib/admin/quotas.ts';
	import {
		api,
		ApiError,
		type FieldCode,
		type FileTypeEffect,
		type FileTypeMatch,
		type QuotaDefaults,
		type QuotaFullMode,
		type Space
	} from '#lib/api/index.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Quotas and filtering (#274): the server's default
	 * quota, its alert threshold and what happens at 100 %, and the file type
	 * rules. Every change waits for the "Save" bar (owner's decision,
	 * 2026-11-15); leaving with changes opens the leave dialog.
	 */
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let saved = $state<{ defaults: QuotaDefaults; rules: RuleInput[]; refused: number } | null>(
		null
	);
	let teamSpaces = $state<Space[]>([]);
	// The local and directory groups, for a rule by group (#272).
	let teamGroups = $state<{ id: number; name: string }[]>([]);

	// The drafts.
	let hasDefault = $state(false);
	let defaultGb = $state('');
	let alertPercent = $state('90');
	let fullMode = $state<QuotaFullMode>('block');
	let rules = $state<RuleInput[]>([]);
	let fieldErrors = $state<Record<string, FieldCode>>({});

	// The rule being added.
	let addKind = $state<FileTypeMatch>('extension');
	let addPattern = $state('');
	let addEffect = $state<FileTypeEffect>('deny');
	let addPlace = $state('server');
	let addError = $state('');

	const input =
		'h-9 rounded-md border border-input bg-background px-2 text-sm focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none';

	function reset() {
		if (!saved) return;
		hasDefault = saved.defaults.defaultBytes !== null;
		defaultGb = gbFromBytes(saved.defaults.defaultBytes, getLocale());
		alertPercent = String(saved.defaults.alertPercent);
		fullMode = saved.defaults.fullMode;
		rules = saved.rules.map((r) => ({ ...r }));
		fieldErrors = {};
	}

	async function load() {
		status = 'loading';
		try {
			const [defaults, types, spaces, groups] = await Promise.all([
				api.teams.quotas.defaults(),
				api.teams.quotas.fileTypes(),
				api.listSpaces(),
				api.teams.groups.listGroups()
			]);
			saved = {
				defaults,
				rules: types.rules.map(({ scope, groupId, spaceId, kind, pattern, effect }) => ({
					scope,
					groupId,
					spaceId,
					kind,
					pattern,
					effect
				})),
				refused: types.refused30d
			};
			teamSpaces = spaces.spaces.filter((s) => s.kind === 'shared');
			teamGroups = groups.groups.map(({ id, name }) => ({ id, name }));
			reset();
			status = 'ready';
		} catch {
			status = 'error';
		}
	}
	$effect(() => {
		void load();
	});

	/** What the defaults' drafts change, or null while one of them is not valid. */
	function defaultsPatch(): Partial<QuotaDefaults> | null {
		if (!saved) return {};
		const patch: Partial<QuotaDefaults> = {};
		const bytes = hasDefault ? bytesFromGb(defaultGb) : null;
		const alert = Number(alertPercent);
		if ((hasDefault && bytes === null) || !Number.isInteger(alert) || alert < 1 || alert > 100)
			return null;
		if (bytes !== saved.defaults.defaultBytes) patch.defaultBytes = bytes;
		if (alert !== saved.defaults.alertPercent) patch.alertPercent = alert;
		if (fullMode !== saved.defaults.fullMode) patch.fullMode = fullMode;
		return patch;
	}

	const defaultsCount = $derived.by(() => {
		if (!saved) return 0;
		const patch = defaultsPatch();
		if (patch === null) return 1;
		return Object.keys(patch).length;
	});
	const count = $derived(saved ? defaultsCount + rulesChanges(saved.rules, rules) : 0);

	async function save() {
		const patch = defaultsPatch();
		fieldErrors = {};
		if (patch === null) {
			if (hasDefault && bytesFromGb(defaultGb) === null) fieldErrors.defaultBytes = 'invalid';
			else fieldErrors.alertPercent = 'invalid';
			return;
		}
		if (!saved) return;
		try {
			if (Object.keys(patch).length > 0) {
				saved.defaults = await api.teams.quotas.saveDefaults(patch);
			}
			if (rulesChanges(saved.rules, rules) > 0) {
				const answer = await api.teams.quotas.saveFileTypes({ rules });
				saved.rules = answer.rules.map(
					({ scope, groupId, spaceId, kind, pattern, effect }) => ({
						scope,
						groupId,
						spaceId,
						kind,
						pattern,
						effect
					})
				);
				saved.refused = answer.refused30d;
			}
			reset();
			toast.success(m.quotas_saved());
		} catch (error) {
			if (error instanceof ApiError && error.fields) fieldErrors = error.fields;
			toast.error(m.quotas_save_error());
		}
	}

	$effect(() =>
		pending.register({
			get count() {
				return count;
			},
			save,
			discard: reset
		})
	);

	function placeText(r: RuleInput): string {
		if (r.scope === 'space') {
			const name = teamSpaces.find((s) => s.id === r.spaceId)?.name ?? `#${r.spaceId}`;
			return m.quotas_rule_scope_space({ name });
		}
		if (r.scope === 'group') {
			const name = teamGroups.find((g) => g.id === r.groupId)?.name ?? `#${r.groupId}`;
			return m.quotas_rule_scope_group({ name });
		}
		return m.quotas_rule_scope_server();
	}

	function addRule(event: SubmitEvent) {
		event.preventDefault();
		const n = normalPattern(addKind, addPattern);
		if ('code' in n) {
			addError = m.quotas_rule_pattern_invalid();
			return;
		}
		// addPlace is "server", "space:<id>" or "group:<id>".
		const [scope, id] = addPlace.split(':');
		const rule: RuleInput = {
			scope: scope === 'space' ? 'space' : scope === 'group' ? 'group' : 'server',
			groupId: scope === 'group' ? Number(id) : null,
			spaceId: scope === 'space' ? Number(id) : null,
			kind: addKind,
			pattern: n.pattern,
			effect: addEffect
		};
		if (rules.some((r) => ruleKey(r) === ruleKey(rule))) {
			addError = m.quotas_rule_pattern_taken();
			return;
		}
		rules = [...rules, rule];
		addPattern = '';
		addError = '';
		pending.nudge();
	}

	function ruleError(i: number): string {
		const code = fieldErrors[`rules.${i}.pattern`];
		if (code === 'taken') return m.quotas_rule_pattern_taken();
		if (code) return m.quotas_rule_pattern_invalid();
		return '';
	}
</script>

<div class="flex flex-col gap-6">
	<h1 class="text-xl font-bold">{m.quotas_title()}</h1>
	{#if status === 'loading'}
		<Skeleton class="h-40 w-full" />
	{:else if status === 'error'}
		<p class="text-sm text-destructive" role="alert">{m.quotas_load_error()}</p>
		<div><Button variant="secondary" onclick={load}>{m.quotas_retry()}</Button></div>
	{:else if saved}
		<section
			class="flex flex-col gap-4 rounded-xl border bg-card p-4"
			aria-labelledby="quotas-defaults"
		>
			<div>
				<h2 id="quotas-defaults" class="text-base font-bold">
					{m.quotas_defaults_title()}
				</h2>
				<p class="text-sm text-muted-foreground">{m.quotas_defaults_help()}</p>
			</div>
			<fieldset class="flex flex-col gap-2">
				<legend class="sr-only">{m.quotas_defaults_title()}</legend>
				<label class="flex items-center gap-2 text-sm">
					<input
						type="radio"
						name="default"
						checked={!hasDefault}
						onchange={() => (hasDefault = false)}
					/>
					{m.quotas_default_none()}
				</label>
				<label class="flex flex-wrap items-center gap-2 text-sm">
					<input
						type="radio"
						name="default"
						checked={hasDefault}
						onchange={() => (hasDefault = true)}
					/>
					{m.quotas_default_limit()}
					<input
						class={[input, 'w-28']}
						inputmode="decimal"
						aria-label={m.quotas_gb_label()}
						aria-invalid={fieldErrors.defaultBytes ? 'true' : undefined}
						disabled={!hasDefault}
						bind:value={defaultGb}
					/>
					{m.quotas_gb()}
				</label>
				{#if fieldErrors.defaultBytes}
					<p class="text-sm text-destructive">{m.quotas_bytes_invalid()}</p>
				{/if}
			</fieldset>
			<div class="flex flex-wrap gap-4">
				<label class="flex flex-col gap-1 text-sm">
					{m.quotas_alert_label()}
					<span class="flex items-center gap-1">
						<input
							class={[input, 'w-20']}
							type="number"
							min="1"
							max="100"
							aria-invalid={fieldErrors.alertPercent ? 'true' : undefined}
							bind:value={alertPercent}
						/> %
					</span>
				</label>
				<label class="flex flex-col gap-1 text-sm">
					{m.quotas_mode_label()}
					<select class={input} bind:value={fullMode}>
						<option value="block">{m.quotas_mode_block()}</option>
						<option value="warn">{m.quotas_mode_warn()}</option>
					</select>
				</label>
			</div>
			{#if fieldErrors.alertPercent}
				<p class="text-sm text-destructive">{m.quotas_alert_invalid()}</p>
			{/if}
		</section>

		<section
			class="flex flex-col gap-4 rounded-xl border bg-card p-4"
			aria-labelledby="quotas-rules"
		>
			<div>
				<h2 id="quotas-rules" class="text-base font-bold">{m.quotas_rules_title()}</h2>
				<p class="text-sm text-muted-foreground">{m.quotas_rules_help()}</p>
				<p class="mt-1 text-sm text-muted-foreground">
					{m.quotas_rules_refused({ count: String(saved.refused) })}
				</p>
			</div>
			{#if rules.length === 0}
				<p class="text-sm text-muted-foreground">{m.quotas_rules_empty()}</p>
			{:else}
				<ul class="flex flex-col divide-y rounded-md border">
					{#each rules as rule, i (ruleKey(rule))}
						<li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-sm">
							<span
								class={[
									'rounded px-1.5 py-0.5 text-xs font-semibold',
									rule.effect === 'deny'
										? 'bg-destructive/10 text-destructive'
										: 'bg-emerald-600/10 text-emerald-700 dark:text-emerald-400'
								]}
							>
								{rule.effect === 'deny'
									? m.quotas_rule_deny()
									: m.quotas_rule_allow()}
							</span>
							<code class="font-mono">
								{rule.kind === 'extension' ? '.' + rule.pattern : rule.pattern}
							</code>
							<span class="text-muted-foreground">
								{rule.kind === 'extension'
									? m.quotas_rule_kind_extension()
									: m.quotas_rule_kind_mime()}
								· {placeText(rule)}
							</span>
							<Button
								variant="ghost"
								size="icon"
								class="ml-auto"
								aria-label={m.quotas_rule_remove({ pattern: rule.pattern })}
								onclick={() => (rules = rules.filter((_, j) => j !== i))}
							>
								<Trash2Icon />
							</Button>
							{#if ruleError(i)}
								<p class="w-full text-destructive">{ruleError(i)}</p>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
			<form class="flex flex-wrap items-end gap-2" onsubmit={addRule}>
				<label class="flex flex-col gap-1 text-sm">
					{m.quotas_rule_effect()}
					<select class={input} bind:value={addEffect}>
						<option value="deny">{m.quotas_rule_deny()}</option>
						<option value="allow">{m.quotas_rule_allow()}</option>
					</select>
				</label>
				<label class="flex flex-col gap-1 text-sm">
					{m.quotas_rule_kind()}
					<select class={input} bind:value={addKind}>
						<option value="extension">{m.quotas_rule_kind_extension()}</option>
						<option value="mime">{m.quotas_rule_kind_mime()}</option>
					</select>
				</label>
				<label class="flex flex-col gap-1 text-sm">
					{m.quotas_rule_pattern()}
					<input
						class={[input, 'w-44']}
						placeholder={addKind === 'extension' ? 'exe' : 'video/*'}
						aria-invalid={addError ? 'true' : undefined}
						bind:value={addPattern}
					/>
				</label>
				<label class="flex flex-col gap-1 text-sm">
					{m.quotas_rule_place()}
					<select class={input} bind:value={addPlace}>
						<option value="server">{m.quotas_rule_scope_server()}</option>
						{#each teamSpaces as space (space.id)}
							<option value={`space:${space.id}`}>
								{m.quotas_rule_scope_space({ name: space.name })}
							</option>
						{/each}
						{#each teamGroups as group (group.id)}
							<option value={`group:${group.id}`}>
								{m.quotas_rule_scope_group({ name: group.name })}
							</option>
						{/each}
					</select>
				</label>
				<Button type="submit" variant="secondary">{m.quotas_rule_add()}</Button>
			</form>
			{#if addError}
				<p class="text-sm text-destructive" role="alert">{addError}</p>
			{/if}
			{#if addKind === 'mime'}
				<p class="text-sm text-muted-foreground">{m.quotas_rules_mime_help()}</p>
			{/if}
		</section>
	{/if}
	<SaveBar />
</div>

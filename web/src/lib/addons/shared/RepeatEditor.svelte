<script lang="ts">
	import { tick, untrack } from 'svelte';
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		checkRule,
		dayAndMonth,
		defaultRule,
		type Freq,
		nthName,
		nthOf,
		type MonthlyRule,
		type RepeatField,
		type RepeatRule,
		repeatFieldMessage,
		ruleSummary,
		type Weekday,
		weekdayName,
		weekdayOf,
		WEEKDAYS
	} from './repeat.ts';

	/*
	 * The repeat of an event or a reminder (#68), shared by both: how often
	 * (every N days, weeks, months or years), on which weekdays, in a month
	 * on the 15th or on "the 2nd Tuesday" ("the last Tuesday" when the start
	 * is in the last week), and how it ends (never, on a date, after N
	 * times). The line under the fields says the rule in words, and each
	 * refused field (the mirror of the server's check) says why next to it.
	 *
	 * A rule that only the device understands (`foreign`) is not edited: the
	 * fields stay off, and "Replace the rule" asks first, then the rule of
	 * this editor takes its place once saved (`replaceRule`).
	 */
	let {
		rule = $bindable(null),
		replaceRule = $bindable(false),
		invalid = $bindable(false),
		start,
		foreign = null,
		disabled = false,
		idPrefix
	}: {
		/** The rule; null: it does not repeat. */
		rule: RepeatRule | null;
		/** The device's rule is replaced by this one on saving. */
		replaceRule?: boolean;
		/** Out: the editor holds a refused rule (Save must stay off). */
		invalid?: boolean;
		/** The first day, "2026-11-20": the rule must fall on it. */
		start: string;
		/** The device's RRULE, when Orrby cannot edit it. */
		foreign?: string | null;
		disabled?: boolean;
		/** Makes the ids of the fields unique on the page. */
		idPrefix: string;
	} = $props();

	const FREQS: Freq[] = ['daily', 'weekly', 'monthly', 'yearly'];
	const freqLabel: Record<Freq | 'none', () => string> = {
		none: m.repeat_ed_none,
		daily: m.repeat_ed_daily,
		weekly: m.repeat_ed_weekly,
		monthly: m.repeat_ed_monthly,
		yearly: m.repeat_ed_yearly
	};
	const every: Record<Freq, () => string> = {
		daily: m.repeat_ed_every_day,
		weekly: m.repeat_ed_every_week,
		monthly: m.repeat_ed_every_month,
		yearly: m.repeat_ed_every_year
	};
	const unit = (freq: Freq, n: number) =>
		({
			daily: n === 1 ? m.repeat_ed_unit_day_one : m.repeat_ed_unit_day_many,
			weekly: n === 1 ? m.repeat_ed_unit_week_one : m.repeat_ed_unit_week_many,
			monthly: n === 1 ? m.repeat_ed_unit_month_one : m.repeat_ed_unit_month_many,
			yearly: n === 1 ? m.repeat_ed_unit_year_one : m.repeat_ed_unit_year_many
		})[freq]();

	const locked = $derived(disabled || (foreign !== null && !replaceRule));
	let confirmOpen = $state(false);
	/** The end the person chose; until then, the one the rule says. */
	let picked = $state<'never' | 'date' | 'count' | null>(null);
	const endMode = $derived(
		picked ?? (rule?.count != null ? 'count' : rule?.until != null ? 'date' : 'never')
	);

	// An end chosen but left empty ("On [date]" without a date, "After [n]
	// times" without a number) is refused, never read as "Never".
	const errors = $derived.by(() => {
		if (!rule || locked) return {};
		const out = checkRule(rule, start);
		if (endMode === 'date' && rule.until === null) out['rule.until'] = 'invalid';
		if (endMode === 'count' && rule.count === null) out['rule.count'] = 'invalid';
		return out;
	});
	$effect(() => {
		invalid = Object.keys(errors).length > 0;
	});
	const message = (field: RepeatField) => {
		const code = errors[field];
		return code && rule ? repeatFieldMessage(field, code, rule.freq) : null;
	};
	const ruleError = $derived(message('rule'));
	const clean = $derived(rule !== null && Object.keys(errors).length === 0);

	function setFreq(value: string) {
		picked = null;
		if (value === 'none') {
			rule = null;
			return;
		}
		const next = defaultRule(value as Freq, start);
		rule = rule
			? { ...next, interval: rule.interval, until: rule.until, count: rule.count }
			: next;
	}

	function patch(change: Partial<RepeatRule>) {
		if (rule) rule = { ...rule, ...change };
	}

	function toggleDay(day: Weekday) {
		if (!rule) return;
		const has = rule.days.includes(day);
		patch({ days: WEEKDAYS.filter((d) => (d === day ? !has : rule!.days.includes(d))) });
	}

	/** The choices of a month, from the start: its day, its rank, the last one, and what the rule has already. */
	const monthChoices = $derived.by(() => {
		const day = Number(start.slice(8));
		const weekday = weekdayOf(start);
		const out: { value: string; label: string; rule: MonthlyRule }[] = [];
		if (!Number.isInteger(day) || !weekday) return out;
		const clamp = day >= 29;
		out.push({
			value: `day:${day}`,
			rule: { day, clamp },
			label: clamp
				? m.repeat_ed_month_day_clamp({ day })
				: day === 1
					? m.repeat_ed_month_day_first()
					: m.repeat_ed_month_day({ day })
		});
		const { nth, last } = nthOf(start);
		const name = weekdayName(weekday);
		if (nth >= 1 && nth <= 5) {
			out.push({
				value: `nth:${nth}`,
				rule: { nth, weekday },
				label: m.repeat_ed_month_nth({ nth: nthName(nth), weekday: name })
			});
		}
		if (last) {
			out.push({
				value: 'last',
				rule: { nth: -1, weekday },
				label: m.repeat_ed_month_last({ weekday: name })
			});
		}
		return out;
	});
	const monthKey = (r: MonthlyRule | null): string =>
		r === null
			? `day:${Number(start.slice(8))}`
			: 'day' in r
				? r.day === -1
					? 'lastday'
					: `day:${r.day}`
				: r.nth === -1
					? 'last'
					: `nth:${r.nth}`;
	/** The choices, plus the one the rule has when the start no longer offers it (a device's rule). */
	const monthOptions = $derived.by(() => {
		const out = [...monthChoices];
		const current = rule?.monthly ?? null;
		if (current && !out.some((o) => o.value === monthKey(current))) {
			out.push({
				value: monthKey(current),
				rule: current,
				label:
					'day' in current
						? current.day === -1
							? m.repeat_ed_month_last_day()
							: m.repeat_ed_month_day({ day: current.day })
						: current.nth === -1
							? m.repeat_ed_month_last({ weekday: weekdayName(current.weekday) })
							: m.repeat_ed_month_nth({
									nth: nthName(current.nth),
									weekday: weekdayName(current.weekday)
								})
			});
		}
		return out;
	});

	// A new first day: a weekly rule that was on the old start's day, and a
	// monthly one that was on its day or rank, follow it.
	let lastStart = untrack(() => start);
	$effect(() => {
		const next = start;
		if (next === lastStart) return;
		const before = lastStart;
		lastStart = next;
		untrack(() => {
			if (!rule || locked) return;
			if (rule.freq === 'weekly') {
				const was = weekdayOf(before);
				const now = weekdayOf(next);
				if (was && now && rule.days.length === 1 && rule.days[0] === was)
					patch({ days: [now] });
			} else if (rule.freq === 'monthly') {
				const mo = rule.monthly;
				const wasDay = Number(before.slice(8));
				const nowDay = Number(next.slice(8));
				const wd = weekdayOf(next);
				if (mo === null || ('day' in mo && mo.day === wasDay)) {
					patch({ monthly: { day: nowDay, clamp: nowDay >= 29 } });
				} else if ('nth' in mo && mo.weekday === weekdayOf(before) && wd) {
					const { nth, last } = nthOf(next);
					patch({ monthly: { nth: mo.nth === -1 && last ? -1 : nth, weekday: wd } });
				}
			}
		});
	});

	function chooseEnd(mode: 'never' | 'date' | 'count') {
		picked = mode;
		if (mode === 'never') patch({ until: null, count: null });
		else if (mode === 'date') patch({ until: rule?.until ?? start, count: null });
		else patch({ until: null, count: rule?.count ?? 10 });
	}

	let focusFirst = false;
	function confirmReplace() {
		replaceRule = true;
		rule = null;
		focusFirst = true;
	}

	// The button that asked is gone once the rule is replaced: when the
	// question closes, focus goes to the first control of the editor.
	$effect(() => {
		if (confirmOpen || !focusFirst) return;
		focusFirst = false;
		void tick().then(() =>
			setTimeout(() => document.getElementById(`${idPrefix}-repeat`)?.focus(), 0)
		);
	});

	const field =
		'h-9 min-w-0 rounded-md border border-input bg-secondary px-2 text-sm text-foreground outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:opacity-50 pointer-coarse:h-11 pointer-coarse:text-base';
	const err = 'text-xs text-destructive';
</script>

<div class="grid gap-2" data-slot="repeat-editor">
	<label class="grid gap-1 text-sm" for="{idPrefix}-repeat">
		{m.repeat_ed_label()}
		<select
			id="{idPrefix}-repeat"
			class={field}
			disabled={locked}
			value={rule?.freq ?? 'none'}
			onchange={(e) => setFreq(e.currentTarget.value)}
		>
			{#each ['none', ...FREQS] as f (f)}
				<option value={f}>{freqLabel[f as Freq | 'none']()}</option>
			{/each}
		</select>
	</label>

	{#if foreign !== null && !replaceRule}
		<div
			class="grid gap-2 rounded-md bg-warning-soft p-3 text-sm text-warning"
			data-slot="repeat-foreign"
		>
			<p>{m.repeat_foreign_notice()}</p>
			<div>
				<Button
					type="button"
					variant="secondary"
					size="sm"
					{disabled}
					onclick={() => (confirmOpen = true)}
				>
					{m.repeat_foreign_replace()}
				</Button>
			</div>
		</div>
	{:else}
		{#if foreign !== null && replaceRule}
			<p class="text-xs text-muted-foreground" data-slot="repeat-replaced">
				{m.repeat_foreign_replaced()}
			</p>
		{/if}
		{#if rule}
			<div class="flex flex-wrap items-center gap-2 text-sm" data-slot="repeat-interval">
				<span>{every[rule.freq]()}</span>
				<input
					id="{idPrefix}-interval"
					type="number"
					min="1"
					max="999"
					step="1"
					class="{field} w-20"
					aria-label={m.repeat_ed_interval()}
					aria-invalid={message('rule.interval') ? 'true' : undefined}
					aria-describedby={message('rule.interval')
						? `${idPrefix}-interval-error`
						: undefined}
					{disabled}
					value={rule.interval}
					oninput={(e) => patch({ interval: e.currentTarget.valueAsNumber })}
				/>
				<span>{unit(rule.freq, rule.interval)}</span>
			</div>
			{#if message('rule.interval')}
				<p id="{idPrefix}-interval-error" role="alert" class={err}>
					{message('rule.interval')}
				</p>
			{/if}

			{#if rule.freq === 'weekly'}
				<fieldset class="grid gap-1" data-slot="repeat-days">
					<legend class="mb-1 text-sm">{m.repeat_ed_days()}</legend>
					<div class="grid max-w-80 grid-cols-7 gap-1">
						{#each WEEKDAYS as d (d)}
							<button
								type="button"
								class="grid h-9 w-full min-w-0 place-items-center rounded-md border border-input text-sm font-medium outline-none focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:opacity-50 aria-pressed:border-primary aria-pressed:bg-primary aria-pressed:text-primary-foreground pointer-coarse:h-11"
								aria-pressed={rule.days.includes(d)}
								aria-label={weekdayName(d)}
								title={weekdayName(d)}
								{disabled}
								onclick={() => toggleDay(d)}
							>
								{weekdayName(d, 'narrow')}
							</button>
						{/each}
					</div>
				</fieldset>
				{#if message('rule.days') ?? (errors.rule === 'start_not_occurrence' ? ruleError : null)}
					<p role="alert" class={err}>
						{message('rule.days') ?? ruleError}
					</p>
				{/if}
			{:else if rule.freq === 'monthly'}
				<label class="grid gap-1 text-sm" for="{idPrefix}-monthly">
					{m.repeat_ed_month_label()}
					<select
						id="{idPrefix}-monthly"
						class={field}
						{disabled}
						value={monthKey(rule.monthly)}
						onchange={(e) =>
							patch({
								monthly:
									monthOptions.find((o) => o.value === e.currentTarget.value)
										?.rule ?? null
							})}
					>
						{#each monthOptions as o (o.value)}
							<option value={o.value}>{o.label}</option>
						{/each}
					</select>
				</label>
				{#if message('rule.monthly') ?? (errors.rule === 'start_not_occurrence' ? ruleError : null)}
					<p role="alert" class={err}>{message('rule.monthly') ?? ruleError}</p>
				{/if}
			{:else if rule.freq === 'yearly'}
				<p class="text-sm" data-slot="repeat-year">
					{m.repeat_ed_year({ date: dayAndMonth(start) })}
				</p>
			{/if}

			<fieldset class="grid gap-1 text-sm" data-slot="repeat-end">
				<legend class="mb-1">{m.repeat_ed_end()}</legend>
				<label class="flex items-center gap-2">
					<input
						type="radio"
						class="size-4 accent-primary"
						name="{idPrefix}-end"
						checked={endMode === 'never'}
						{disabled}
						onchange={() => chooseEnd('never')}
					/>
					{m.repeat_ed_end_never()}
				</label>
				<div class="flex flex-wrap items-center gap-2">
					<label class="flex items-center gap-2">
						<input
							type="radio"
							class="size-4 accent-primary"
							name="{idPrefix}-end"
							checked={endMode === 'date'}
							{disabled}
							onchange={() => chooseEnd('date')}
						/>
						{m.repeat_ed_end_on()}
					</label>
					<input
						id="{idPrefix}-until"
						type="date"
						min={start}
						max="2999-12-31"
						class={field}
						aria-label={m.repeat_ed_end_date()}
						aria-invalid={message('rule.until') ? 'true' : undefined}
						aria-describedby={message('rule.until')
							? `${idPrefix}-until-error`
							: undefined}
						disabled={disabled || endMode !== 'date'}
						value={rule.until ?? ''}
						oninput={(e) => {
							// Emptying the field keeps the mode: it is refused, never "Never".
							picked = 'date';
							patch({ until: e.currentTarget.value || null });
						}}
					/>
				</div>
				{#if message('rule.until')}
					<p id="{idPrefix}-until-error" role="alert" class={err}>
						{message('rule.until')}
					</p>
				{/if}
				<div class="flex flex-wrap items-center gap-2">
					<label class="flex items-center gap-2">
						<input
							type="radio"
							class="size-4 accent-primary"
							name="{idPrefix}-end"
							checked={endMode === 'count'}
							{disabled}
							onchange={() => chooseEnd('count')}
						/>
						{m.repeat_ed_end_after()}
					</label>
					<input
						id="{idPrefix}-count"
						type="number"
						min="1"
						max="999"
						step="1"
						class="{field} w-20"
						aria-label={m.repeat_ed_end_count()}
						aria-invalid={message('rule.count') ? 'true' : undefined}
						aria-describedby={message('rule.count')
							? `${idPrefix}-count-error`
							: undefined}
						disabled={disabled || endMode !== 'count'}
						value={rule.count ?? ''}
						oninput={(e) => {
							// Emptying the field keeps the mode: it is refused, never "Never".
							picked = 'count';
							patch({
								count:
									e.currentTarget.value === ''
										? null
										: e.currentTarget.valueAsNumber
							});
						}}
					/>
					<span>{m.repeat_ed_end_times()}</span>
				</div>
				{#if message('rule.count')}
					<p id="{idPrefix}-count-error" role="alert" class={err}>
						{message('rule.count')}
					</p>
				{/if}
				{#if errors.rule === 'both'}
					<p role="alert" class={err}>{ruleError}</p>
				{/if}
			</fieldset>

			<!-- The live region stays in the page, so that its text is announced. -->
			<p
				class={clean ? 'rounded-md bg-muted px-3 py-2 text-sm' : 'sr-only'}
				data-slot="repeat-summary"
				aria-live="polite"
			>
				{clean ? ruleSummary(rule, start) : ''}
			</p>
			{#if ruleError && errors.rule !== 'both' && errors.rule !== 'start_not_occurrence'}
				<p role="alert" class={err}>{ruleError}</p>
			{/if}
		{/if}
	{/if}
</div>

<ConfirmDialog
	bind:open={confirmOpen}
	title={m.repeat_foreign_confirm_title()}
	description={m.repeat_foreign_confirm_text()}
	confirmLabel={m.repeat_foreign_confirm()}
	onconfirm={confirmReplace}
/>

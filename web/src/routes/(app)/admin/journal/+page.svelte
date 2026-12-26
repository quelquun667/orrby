<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import { toast } from 'svelte-sonner';
	import {
		actorName,
		areaLabel,
		AUDIT_AREAS,
		dayAfter,
		describeEvent,
		eventWhen,
		retentionPendingDay,
		retentionValid
	} from '#lib/admin/journal.ts';
	import { backupEventWarns } from '#lib/admin/journal-backup.ts';
	import {
		api,
		ApiError,
		type AuditArea,
		type AuditEvent,
		type TeamSpace,
		type User
	} from '#lib/api/index.ts';
	import type { AuditFilter } from '#lib/api/teams/audit.ts';
	import { buttonVariants, Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * Administration > Journal (#277): the audit log, newest first, 100 lines
	 * at a time ("Show more"), filtered by person, kind of action, team space
	 * and period; the whole selection can be exported as CSV. The retention
	 * is the only setting here: it waits for "Save" like every setting
	 * (owner's decision, 2026-11-15) and leaving with it changed opens the
	 * leave dialog. Filters are a way of looking, not a setting: they apply
	 * at once.
	 */
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let events = $state<AuditEvent[]>([]);
	let nextBefore = $state<number | null>(null);
	let moreStatus = $state<'idle' | 'loading' | 'error'>('idle');
	let reading = $state(false);

	let people = $state<User[]>([]);
	// Every team space, a deleted one included: its lines stay in the journal.
	let teamSpaces = $state<TeamSpace[]>([]);

	// The filters, as the controls hold them.
	let actor = $state('');
	let area = $state<AuditArea | ''>('');
	let space = $state('');
	let from = $state('');
	let to = $state('');

	// The retention.
	let savedDays = $state(180);
	let days = $state('180');
	let daysError = $state(false);

	const locale = $derived(getLocale());
	const field =
		'h-9 rounded-md border border-input bg-background px-2 text-sm focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none';

	/** What the filters ask: the last day typed is included, the contract excludes `to`. */
	const filter = $derived<AuditFilter>({
		actor: actor ? Number(actor) : null,
		area,
		space: space ? Number(space) : null,
		from,
		to: to ? dayAfter(to) : ''
	});
	const csvHref = $derived(api.teams.audit.csvUrl(filter));

	let sequence = 0;
	async function readFirstPage() {
		const mine = ++sequence;
		reading = true;
		try {
			const page = await api.teams.audit.list(filter);
			if (mine !== sequence) return;
			events = page.events;
			nextBefore = page.nextBefore;
			moreStatus = 'idle';
			status = 'ready';
		} catch {
			if (mine !== sequence) return;
			status = 'error';
		} finally {
			if (mine === sequence) reading = false;
		}
	}

	async function readMore() {
		if (nextBefore === null || moreStatus === 'loading') return;
		const mine = sequence;
		moreStatus = 'loading';
		try {
			const page = await api.teams.audit.list({ ...filter, before: nextBefore });
			if (mine !== sequence) return;
			events = [...events, ...page.events];
			nextBefore = page.nextBefore;
			moreStatus = 'idle';
		} catch {
			if (mine === sequence) moreStatus = 'error';
		}
	}

	async function load() {
		status = 'loading';
		try {
			const [settings, users, spaces] = await Promise.all([
				api.teams.audit.getSettings(),
				api.listUsers(),
				api.teams.groups.listTeamSpaces()
			]);
			savedDays = settings.retentionDays;
			days = String(settings.retentionDays);
			pendingFrom = settings.pendingFrom ?? null;
			people = users.users;
			teamSpaces = spaces.spaces;
		} catch {
			status = 'error';
			return;
		}
		await readFirstPage();
	}
	$effect(() => {
		void load();
	});

	// While a lowering waits 7 days, the day it takes effect.
	let pendingFrom = $state<string | null>(null);
	const daysChanged = $derived(days.trim() !== String(savedDays));
	const count = $derived(daysChanged ? 1 : 0);

	async function save() {
		daysError = false;
		if (!retentionValid(days)) {
			daysError = true;
			return;
		}
		try {
			const saved = await api.teams.audit.saveSettings({ retentionDays: Number(days) });
			savedDays = saved.retentionDays;
			days = String(saved.retentionDays);
			pendingFrom = saved.pendingFrom ?? null;
			toast.success(m.journal_saved());
		} catch (error) {
			if (error instanceof ApiError && error.fields?.retentionDays) daysError = true;
			toast.error(m.journal_save_error());
		}
	}

	function reset() {
		days = String(savedDays);
		daysError = false;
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
</script>

<div class="flex flex-col gap-6">
	<div>
		<h1 class="text-xl font-bold">{m.journal_title()}</h1>
		<p class="text-sm text-muted-foreground">{m.journal_intro()}</p>
	</div>

	{#if status === 'loading'}
		<Skeleton class="h-40 w-full" />
	{:else if status === 'error'}
		<p class="text-sm text-destructive" role="alert">{m.journal_load_error()}</p>
		<div><Button variant="secondary" onclick={load}>{m.journal_retry()}</Button></div>
	{:else}
		<section
			class="flex flex-col gap-3 rounded-xl border bg-card p-4"
			aria-labelledby="journal-retention"
		>
			<div>
				<h2 id="journal-retention" class="text-base font-bold">
					{m.journal_retention_title()}
				</h2>
				<p class="text-sm text-muted-foreground">{m.journal_retention_help()}</p>
				{#if pendingFrom}
					<p
						class="text-sm text-muted-foreground"
						data-testid="journal-retention-pending"
					>
						{m.journal_retention_pending({
							days: savedDays,
							date: retentionPendingDay(pendingFrom)
						})}
					</p>
				{/if}
			</div>
			<label class="flex flex-wrap items-center gap-2 text-sm">
				{m.journal_retention_label()}
				<input
					class={[field, 'w-24']}
					type="text"
					inputmode="numeric"
					autocomplete="off"
					aria-invalid={daysError ? 'true' : undefined}
					aria-describedby={daysError ? 'journal-retention-error' : undefined}
					bind:value={days}
				/>
				{m.journal_retention_days()}
			</label>
			{#if daysError}
				<p id="journal-retention-error" class="text-sm text-destructive" role="alert">
					{m.journal_retention_invalid()}
				</p>
			{/if}
		</section>

		<section class="flex flex-col gap-3" aria-label={m.journal_filters()}>
			<div class="flex flex-wrap items-end gap-3">
				<label class="flex min-w-0 flex-col gap-1 text-sm">
					{m.journal_filter_person()}
					<select
						class={[field, 'max-w-full']}
						bind:value={actor}
						onchange={readFirstPage}
					>
						<option value="">{m.journal_all_people()}</option>
						{#each people as person (person.id)}
							<option value={String(person.id)}>{person.username}</option>
						{/each}
					</select>
				</label>
				<label class="flex min-w-0 flex-col gap-1 text-sm">
					{m.journal_filter_area()}
					<select
						class={[field, 'max-w-full']}
						bind:value={area}
						onchange={readFirstPage}
					>
						<option value="">{m.journal_all_areas()}</option>
						{#each AUDIT_AREAS as kind (kind)}
							<option value={kind}>{areaLabel(kind, locale)}</option>
						{/each}
					</select>
				</label>
				<label class="flex min-w-0 flex-col gap-1 text-sm">
					{m.journal_filter_space()}
					<select
						class={[field, 'max-w-full']}
						bind:value={space}
						onchange={readFirstPage}
					>
						<option value="">{m.journal_all_spaces()}</option>
						{#each teamSpaces as s (s.id)}
							<option value={String(s.id)}>{s.name}</option>
						{/each}
					</select>
				</label>
				<label class="flex flex-col gap-1 text-sm">
					{m.journal_filter_from()}
					<input
						class={field}
						type="date"
						max={to || undefined}
						bind:value={from}
						onchange={readFirstPage}
					/>
				</label>
				<label class="flex flex-col gap-1 text-sm">
					{m.journal_filter_to()}
					<input
						class={field}
						type="date"
						min={from || undefined}
						bind:value={to}
						onchange={readFirstPage}
					/>
				</label>
				<div class="flex items-center gap-3 md:ml-auto">
					<span class="text-sm text-muted-foreground" role="status">
						{m.journal_count({ count: String(events.length) })}
					</span>
					<!-- The address is the API's own CSV route, not a page of the app. -->
					<!-- eslint-disable svelte/no-navigation-without-resolve -->
					<a
						class={buttonVariants({ variant: 'secondary' })}
						href={csvHref}
						download="orrby-journal.csv"
					>
						<DownloadIcon aria-hidden="true" />
						{m.journal_csv()}
					</a>
					<!-- eslint-enable svelte/no-navigation-without-resolve -->
				</div>
			</div>
		</section>

		<div
			class={cn('rounded-xl border bg-card', reading && 'opacity-60')}
			aria-busy={reading ? 'true' : undefined}
		>
			{#if events.length === 0}
				<div class="flex flex-col gap-1 p-6 text-sm" role="status">
					<b>{m.journal_empty_title()}</b>
					<span class="text-muted-foreground">{m.journal_empty_text()}</span>
				</div>
			{:else}
				<div
					class="hidden grid-cols-[9.5rem_8rem_minmax(0,1fr)_9rem_8.5rem] gap-3 border-b px-4 py-2 text-xs font-semibold text-muted-foreground uppercase md:grid"
					aria-hidden="true"
				>
					<span>{m.journal_col_date()}</span>
					<span>{m.journal_col_person()}</span>
					<span>{m.journal_col_action()}</span>
					<span>{m.journal_col_space()}</span>
					<span>{m.journal_col_address()}</span>
				</div>
				<ul class="flex flex-col divide-y">
					{#each events as event (event.id)}
						{const when = $derived(eventWhen(event.at, locale))}
						<li
							class="flex flex-col gap-1 px-4 py-3 text-sm md:grid md:grid-cols-[9.5rem_8rem_minmax(0,1fr)_9rem_8.5rem] md:items-baseline md:gap-3 md:py-2"
						>
							<span class="text-xs text-muted-foreground md:text-sm">
								<b class="font-semibold text-foreground">{when.day}</b>
								{when.time}
							</span>
							<span class="truncate font-semibold">
								<span class="sr-only">{m.journal_col_person()} : </span>{actorName(
									event,
									locale
								)}
							</span>
							<span
								class={cn(
									'min-w-0 break-words',
									backupEventWarns(event) && 'font-medium text-warning'
								)}
								data-journal-warn={backupEventWarns(event) ? '' : undefined}
							>
								{describeEvent(event, locale)}
							</span>
							<span class="truncate text-muted-foreground">
								{#if event.space}
									<span class="sr-only">{m.journal_col_space()} : </span>{event
										.space.name}
								{/if}
							</span>
							<span class="font-mono text-xs break-all text-muted-foreground">
								{event.ip}
							</span>
						</li>
					{/each}
				</ul>
			{/if}
		</div>

		{#if nextBefore !== null}
			<div class="flex flex-col items-start gap-2">
				<Button variant="secondary" loading={moreStatus === 'loading'} onclick={readMore}>
					{m.journal_more()}
				</Button>
				{#if moreStatus === 'error'}
					<p class="text-sm text-destructive" role="alert">{m.journal_more_error()}</p>
				{/if}
			</div>
		{/if}
	{/if}
	<SaveBar />
</div>

<script lang="ts">
	import KeyRoundIcon from '@lucide/svelte/icons/key-round';
	import PowerIcon from '@lucide/svelte/icons/power';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import ServerIcon from '@lucide/svelte/icons/server';
	import ShieldCheckIcon from '@lucide/svelte/icons/shield-check';
	import ShieldIcon from '@lucide/svelte/icons/shield';
	import SmartphoneIcon from '@lucide/svelte/icons/smartphone';
	import ShieldOffIcon from '@lucide/svelte/icons/shield-off';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import UserIcon from '@lucide/svelte/icons/user';
	import UserPlusIcon from '@lucide/svelte/icons/user-plus';
	import UserRoundCheckIcon from '@lucide/svelte/icons/user-round-check';
	import Undo2Icon from '@lucide/svelte/icons/undo-2';
	import type { Component } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import {
		api,
		ApiError,
		isCancelled,
		type LinkCreationDefault,
		type LinkPermissionSetting,
		type User,
		type UserSource
	} from '#lib/api/index.ts';
	import { badgeSourceOf } from '#lib/directory/entra.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import UserDialogs from '#lib/components/admin/UserDialogs.svelte';
	import UserAddonsSection from '#lib/components/admin/users/UserAddonsSection.svelte';
	import UserGroupsSection from '#lib/components/admin/users/UserGroupsSection.svelte';
	import UserPasswordSection from '#lib/components/admin/users/UserPasswordSection.svelte';
	import {
		disabledByDirectory,
		goneFromDirectory,
		hasDirectoryAccounts,
		isDirectoryAccount,
		rescueAdminId,
		visibleUsers,
		type UsersView
	} from '#lib/admin/directory-users.ts';
	import UserQuotaSection from '#lib/components/admin/users/UserQuotaSection.svelte';
	import { listedQuota, sourceText } from '#lib/admin/quotas.ts';
	import {
		discardSections,
		sectionsCount,
		settleSections,
		updatedUserIds,
		withSectionSteps,
		type UserSections
	} from '#lib/admin/user-sections.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import { formatBytes, formatExactDate, formatRelativeTime } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import { adminErrorMessage, fieldMessage } from '#lib/auth/messages.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import { noticePending } from '#lib/forms/notice.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import {
		addCreate,
		adminOrdering,
		applySteps,
		blockedAction,
		blockedSteps,
		clearPassword,
		countChanges,
		createKey,
		deleteKey,
		effectiveUser,
		emptyPending,
		isNameTaken,
		linkCreationKey,
		personalExportKey,
		setPersonalExport,
		passwordKey,
		planSteps,
		removeCreate,
		setLinkCreation,
		setLinkPermission,
		setPassword,
		settle,
		toggleAdmin as flipAdmin,
		toggleDelete,
		toggleDisabled as flipDisabled,
		toggleTwoFactorOff,
		stepKeysOf,
		updateKey,
		type NewUser,
		type RuleCode,
		type Step,
		type StepOutcome
	} from '#lib/forms/users-pending.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { previewPermission, settingOf } from '#lib/sharing/permission.ts';
	import { cn } from '#lib/utils.ts';

	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let users = $state<User[]>([]);
	// v0.7 (#306): the people of a directory, and the names waiting in "To link".
	let view = $state<UsersView>('all');
	let toLink = $state(0);
	const visible = $derived(visibleUsers(users, view));
	const rescueId = $derived(rescueAdminId(users));
	const directoryOn = $derived(hasDirectoryAccounts(users));
	// The server's default of "Create links", as saved (null: not read, the section waits).
	let savedCreation = $state<LinkCreationDefault | null>(null);
	let savedExport = $state<boolean | null>(null);
	let createOpen = $state(false);
	let resetFor = $state<User | null>(null);
	let deleteFor = $state<User | null>(null);

	const locale = getLocale();
	const now = new Date();
	const meId = $derived(session.user?.id);

	const SOURCES: Record<UserSource | 'entra', { label: () => string; icon: Component }> = {
		local: { label: m.admin_source_local, icon: UserIcon },
		entra: { label: m.admin_source_entra, icon: ServerIcon },
		ldap: { label: m.admin_source_ldap, icon: ServerIcon },
		oidc: { label: m.admin_source_oidc, icon: KeyRoundIcon }
	};

	// The session is over: what was pending is dropped (typed passwords too), and
	// the person goes to the sign-in screen without the leave guard asking.
	async function expired() {
		const lost = total > 0;
		pending.abandon();
		session.expire();
		if (lost) toast.error(m.admin_session_expired());
		await goto(resolve('/login'));
	}

	async function load() {
		status = 'loading';
		try {
			users = (await api.listUsers()).users;
			status = 'ready';
			// Without a directory the list is empty: the notice stays out.
			toLink = (
				await api.directory.listConflicts().catch(() => ({ conflicts: [] }))
			).conflicts.filter((c) => !c.ignored).length;
			// The default is not needed to list the people: without it the section stays out.
			const settings = await api.adminSettings().catch(() => null);
			savedCreation = settings?.linkCreation ?? null;
			savedExport = settings?.personalExport ?? null;
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else status = 'error';
		}
	}
	$effect(() => {
		void load();
	});

	// Everything the person did and has not saved. Passwords stay here, in memory.
	let changes = $state(emptyPending());
	// v0.6: the changes of the sections of #272, #274 and #275 (#lib/admin/user-sections.ts).
	let sections = $state<UserSections>({});
	// Why a step failed, by step key (see users-pending.ts), shown on its row.
	let failures = $state<Record<string, string>>({});
	let newKey = 0;

	const total = $derived(countChanges(changes) + sectionsCount(sections));
	const shown = (u: User) => effectiveUser(u, changes);
	const isDeleted = (u: User) => changes.deletes.includes(u.id);
	const noteOf = (...keys: string[]) => keys.map((k) => failures[k]).find(Boolean) ?? null;

	/** Editing a row clears the failure it showed. */
	function edit(next: typeof changes, ...keys: string[]) {
		changes = next;
		for (const key of keys) delete failures[key];
	}

	const ruleText: Record<RuleCode, () => string> = {
		self_action: m.admin_error_self,
		last_admin: m.admin_error_last_admin,
		taken: m.err_username_taken
	};

	/** Why the action is not offered now, in words; null when it is. */
	function reasonFor(u: User, action: 'demote' | 'disable' | 'delete'): string | null {
		const code = blockedAction(users, changes, meId, action, u);
		if (!code) return null;
		if (code === 'self_action') {
			return action === 'delete'
				? m.admin_self_delete()
				: action === 'demote'
					? m.admin_self_demote()
					: m.admin_self_disable();
		}
		return ruleText[code]();
	}

	const toggleAdmin = (u: User) => edit(flipAdmin(changes, u), updateKey(u.id));
	const toggleDisabled = (u: User) => edit(flipDisabled(changes, u), updateKey(u.id));
	const toggleRemoval = (u: User) =>
		edit(toggleDelete(changes, u.id), updateKey(u.id), passwordKey(u.id), deleteKey(u.id));
	const flipTwoFactor = (u: User) => edit(toggleTwoFactorOff(changes, u.id), updateKey(u.id));
	const twoFactorOff = (u: User) => changes.twoFactorOff?.includes(u.id) ?? false;
	const dropPassword = (u: User) => edit(clearPassword(changes, u.id), passwordKey(u.id));

	function addNew(created: Omit<NewUser, 'key'>) {
		changes = addCreate(changes, { ...created, key: String(++newKey) });
		noticePending(m.admin_user_added_pending());
	}
	const dropNew = (created: NewUser) =>
		edit(removeCreate(changes, created.key), createKey(created.key));

	/** What an API error means for one step, in words. A 401 stops the run. */
	function outcomeOf(error: unknown): StepOutcome {
		if (error instanceof ApiError && error.status === 401)
			return { ok: false, message: '', stop: true };
		if (error instanceof ApiError && error.code === 'validation' && error.fields) {
			const [field, code] = Object.entries(error.fields)[0] ?? [];
			if (field && code) return { ok: false, message: fieldMessage(field, code) };
		}
		return { ok: false, message: adminErrorMessage(error) };
	}

	/** True once the confirmation window was closed during this save: the steps left do not ask again. */
	let cancelledRun = false;

	async function run(step: Step): Promise<StepOutcome> {
		if (cancelledRun) return { ok: false, message: m.confirm_cancelled_note() };
		try {
			if (step.kind === 'settings') {
				if (step.personalExport !== undefined) {
					const settings = await api.updateAdminSettings({
						personalExport: step.personalExport
					});
					savedExport = settings.personalExport ?? step.personalExport;
					// The buttons and the removal window read `canExport`: follow it now.
					await session.refreshAddons();
				} else if (step.linkCreation !== undefined) {
					const settings = await api.updateAdminSettings({
						linkCreation: step.linkCreation
					});
					savedCreation = settings.linkCreation ?? step.linkCreation;
				}
			} else if (step.kind === 'create') {
				const { username, password, isAdmin } = step.create;
				const { user } = await api.createUser({ username, password, isAdmin });
				users = [...users, user];
			} else if (step.kind === 'update' || step.kind === 'password') {
				const body = step.kind === 'update' ? step.body : { password: step.password };
				const { user } = await api.updateUser(step.userId, body);
				users = users.map((u) => (u.id === user.id ? user : u));
			} else {
				await api.deleteUser(step.userId);
				users = users.filter((u) => u.id !== step.userId);
			}
			return { ok: true };
		} catch (error) {
			if (isCancelled(error)) cancelledRun = true;
			return outcomeOf(error);
		}
	}

	async function save() {
		const steps = withSectionSteps(planSteps(users, changes), users, sections);
		const problems = blockedSteps(users, changes, meId);
		const messages = Object.fromEntries(
			Object.entries(problems).map(([key, code]) => [key, ruleText[code]()])
		);
		failures = {};
		cancelledRun = false;
		const result = await applySteps(steps, run, messages, {
			...adminOrdering(users, changes),
			heldBack: m.admin_error_grant_failed()
		});
		changes = settle(changes, steps, result.done);
		settleSections(sections, updatedUserIds(steps, result.done));
		for (const { key, message } of result.failed) if (message) failures[key] = message;
		if (result.failed.some((f) => !f.message) || result.skipped.length > 0) await expired();
		else if (result.failed.length === 0) toast.success(m.admin_save_done());
		else
			toast.error(
				m.admin_save_partial({ done: result.done.length, failed: result.failed.length })
			);
	}

	function discard() {
		changes = emptyPending();
		discardSections(sections);
		failures = {};
	}

	$effect(() =>
		pending.register({
			get count() {
				return total;
			},
			save,
			discard
		})
	);

	const wantedExport = $derived(changes.personalExport ?? savedExport ?? true);
	const wantedCreation = $derived(changes.linkCreation ?? savedCreation ?? 'everyone');
	const CREATION_OPTIONS: { value: LinkCreationDefault; label: () => string }[] = [
		{ value: 'everyone', label: m.admin_links_default_everyone },
		{ value: 'allowed_only', label: m.admin_links_default_allowed_only }
	];
	const SETTINGS: { value: LinkPermissionSetting; label: () => string }[] = [
		{ value: 'default', label: m.admin_links_setting_default },
		{ value: 'allowed', label: m.admin_links_setting_allowed },
		{ value: 'forbidden', label: m.admin_links_setting_forbidden }
	];
	const SOURCES_TEXT = {
		admin: m.admin_links_source_admin,
		own: m.admin_links_source_own,
		group: m.admin_links_source_group,
		default: m.admin_links_source_default
	};
	/** The setting wanted for a person, the answer it will give and why, once saved. */
	const linkSettingOf = (u: User) => changes.linkPermission?.[u.id] ?? settingOf(u);
	const linkAnswerOf = (u: User) =>
		previewPermission(shown(u).isAdmin, linkSettingOf(u), wantedCreation);

	const percentOf = (u: User) => {
		const limit = listedQuota(u).bytes;
		return limit ? Math.min(1, u.usedBytes / limit) : 0;
	};
</script>

{#snippet tag(text: string)}
	<span
		class="rounded inline-flex h-5 items-center bg-warning-soft px-1.5 text-xs font-semibold whitespace-nowrap text-foreground"
	>
		{text}
	</span>
{/snippet}

{#snippet roleBadge(u: User)}
	{const e = $derived(shown(u))}
	<span class="inline-flex flex-wrap items-center gap-1.5">
		<span
			class={cn(
				'inline-flex h-6 items-center gap-1.5 rounded-full px-2 text-xs font-semibold whitespace-nowrap',
				e.isAdmin ? 'bg-primary-soft text-primary-ink' : 'bg-accent text-muted-foreground'
			)}
		>
			{#if e.isAdmin}<ShieldIcon class="size-3.5" aria-hidden="true" />{/if}
			{e.isAdmin ? m.admin_role_admin() : m.admin_role_user()}
		</span>
		{#if e.isAdmin !== u.isAdmin}{@render tag(m.admin_badge_changed())}{/if}
	</span>
{/snippet}

{#snippet sourceBadge(account: Pick<User, 'source' | 'directoryKind'>)}
	{const source = $derived(SOURCES[badgeSourceOf(account)])}
	<span
		class="inline-flex h-6 items-center gap-1.5 rounded-full bg-accent px-2 text-xs font-semibold whitespace-nowrap text-muted-foreground"
	>
		<source.icon class="size-3.5" aria-hidden="true" />
		{source.label()}
	</span>
{/snippet}

{#snippet identity(u: User)}
	{const e = $derived(shown(u))}
	{const gone = $derived(isDeleted(u))}
	<div class="flex min-w-0 items-center gap-3">
		<span
			class="grid size-8 shrink-0 place-items-center rounded-full bg-primary-soft text-sm font-bold text-primary-ink"
			aria-hidden="true"
		>
			{u.username.charAt(0).toUpperCase()}
		</span>
		<span class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
			<span
				class={cn(
					'truncate font-semibold',
					(e.disabled || gone) && 'text-muted-foreground',
					gone && 'line-through'
				)}
			>
				{u.username}
			</span>
			{#if u.id === meId}
				<span class="text-sm text-muted-foreground">{m.admin_you()}</span>
			{/if}
			{#if e.disabled}
				<span class="rounded bg-accent px-1.5 text-xs font-semibold text-muted-foreground">
					{m.admin_disabled()}
				</span>
			{/if}
			{#if e.disabled !== u.disabled}{@render tag(m.admin_badge_changed())}{/if}
			{#if u.id in changes.passwords}{@render tag(m.admin_badge_password())}{/if}
			{#if twoFactorOff(u)}{@render tag(m.admin_badge_two_factor_off())}{/if}
			{#if gone}{@render tag(m.admin_badge_delete())}{/if}
			{#if goneFromDirectory(u)}{@render tag(m.users_badge_gone())}{/if}
			{#if disabledByDirectory(u) && !goneFromDirectory(u)}
				{@render tag(m.users_badge_directory_disabled())}
			{/if}
			{#if u.id === rescueId}
				<span title={m.users_rescue_hint()}>{@render tag(m.users_badge_rescue())}</span>
			{/if}
		</span>
	</div>
{/snippet}

{#snippet note(text: string | null)}
	{#if text}
		<p
			class="mt-1 flex items-start gap-1.5 text-sm text-destructive"
			role="alert"
			data-save-refusal
		>
			<TriangleAlertIcon class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
			{text}
		</p>
	{/if}
{/snippet}

{#snippet newIdentity(c: NewUser)}
	<div class="flex min-w-0 items-center gap-3">
		<span
			class="grid size-8 shrink-0 place-items-center rounded-full bg-primary-soft text-sm font-bold text-primary-ink"
			aria-hidden="true"
		>
			{c.username.charAt(0).toUpperCase()}
		</span>
		<span class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
			<span class="truncate font-semibold">{c.username}</span>
			{@render tag(m.admin_badge_new())}
		</span>
	</div>
{/snippet}

{#snippet newRole(c: NewUser)}
	<span
		class={cn(
			'inline-flex h-6 items-center gap-1.5 rounded-full px-2 text-xs font-semibold whitespace-nowrap',
			c.isAdmin ? 'bg-primary-soft text-primary-ink' : 'bg-accent text-muted-foreground'
		)}
	>
		{#if c.isAdmin}<ShieldIcon class="size-3.5" aria-hidden="true" />{/if}
		{c.isAdmin ? m.admin_role_admin() : m.admin_role_user()}
	</span>
{/snippet}

{#snippet newActions(c: NewUser)}
	<div class="flex items-center justify-end gap-0.5">
		{@render actionButton(Undo2Icon, m.admin_undo_create({ name: c.username }), () =>
			dropNew(c)
		)}
	</div>
{/snippet}

{#snippet usage(u: User)}
	{const listed = $derived(listedQuota(u))}
	{#if listed.bytes}
		{const ratio = $derived(percentOf(u))}
		{const full = $derived(ratio >= 0.9)}
		{const text = $derived({
			used: formatBytes(u.usedBytes, locale),
			total: formatBytes(listed.bytes, locale),
			percent: Math.round(ratio * 100)
		})}
		<div class="min-w-40">
			<div class="mb-1 flex items-baseline justify-between gap-2 text-sm tabular-nums">
				<span>{text.used}</span>
				<span class={cn('text-muted-foreground', full && 'font-semibold text-warning')}>
					{#if full}<TriangleAlertIcon
							class="me-1 inline size-3.5"
							aria-hidden="true"
						/>{/if}
					{m.admin_quota_of({ total: text.total })}
				</span>
			</div>
			{#if listed.source !== 'own' && u.effectiveQuota}
				<p class="mb-1 text-xs text-muted-foreground">{sourceText(u.effectiveQuota)}</p>
			{/if}
			<div
				role="meter"
				aria-label={full ? m.admin_usage_label_full(text) : m.admin_usage_label(text)}
				aria-valuemin={0}
				aria-valuemax={100}
				aria-valuenow={text.percent}
				class="h-1.5 overflow-hidden rounded-full bg-border-strong"
			>
				<div
					class={cn(
						'h-full w-full origin-left rounded-full',
						full ? 'bg-warning' : 'bg-primary'
					)}
					style:transform="scaleX({ratio})"
				></div>
			</div>
		</div>
	{:else}
		<div class="text-sm tabular-nums">
			<span>{formatBytes(u.usedBytes, locale)}</span>
			<span class="text-muted-foreground"> · {m.admin_no_quota()}</span>
		</div>
	{/if}
{/snippet}

{#snippet linkSetting(u: User, scope: string)}
	{const answer = $derived(linkAnswerOf(u))}
	<div class="min-w-36">
		<label for="link-setting-{scope}-{u.id}" class="sr-only">
			{m.admin_links_setting_for({ name: u.username })}
		</label>
		<select
			id="link-setting-{scope}-{u.id}"
			class="h-9 w-full rounded-md border border-input bg-secondary px-2 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:h-11"
			value={linkSettingOf(u)}
			disabled={isDeleted(u)}
			onchange={(event) =>
				edit(
					setLinkPermission(
						changes,
						u,
						event.currentTarget.value as LinkPermissionSetting
					),
					updateKey(u.id)
				)}
		>
			{#each SETTINGS as option (option.value)}
				<option value={option.value}>{option.label()}</option>
			{/each}
		</select>
		<p class={cn('mt-1 text-xs', answer.effective ? 'text-muted-foreground' : 'text-warning')}>
			{answer.effective ? m.admin_links_yes() : m.admin_links_no()}
			· {SOURCES_TEXT[answer.source]()}
		</p>
	</div>
{/snippet}

{#snippet lastLogin(u: User)}
	{#if u.lastLoginAt}
		<span title={formatExactDate(new Date(u.lastLoginAt), locale)}>
			{formatRelativeTime(new Date(u.lastLoginAt), now, locale)}
		</span>
	{:else}
		<span class="text-muted-foreground">{m.admin_never()}</span>
	{/if}
{/snippet}

{#snippet actionButton(
	icon: Component,
	label: string,
	onclick: () => void,
	blocked: string | null = null,
	danger = false
)}
	{const Icon = $derived(icon)}
	<Tooltip.Root>
		<Tooltip.Trigger>
			{#snippet child({ props })}
				<button
					{...props}
					type="button"
					aria-label={blocked ? m.label_with_reason({ label, reason: blocked }) : label}
					aria-disabled={blocked ? 'true' : undefined}
					onclick={blocked ? undefined : onclick}
					class={cn(
						'grid size-8 shrink-0 cursor-pointer place-items-center rounded-md text-muted-foreground transition-colors duration-(--duration-fast) outline-none hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:size-11',
						danger ? 'hover:text-destructive' : 'hover:text-foreground',
						blocked &&
							'cursor-not-allowed opacity-50 hover:bg-transparent hover:text-muted-foreground'
					)}
				>
					<Icon class="size-4" aria-hidden="true" />
				</button>
			{/snippet}
		</Tooltip.Trigger>
		<Tooltip.Content>{blocked ?? label}</Tooltip.Content>
	</Tooltip.Root>
{/snippet}

{#snippet actions(u: User)}
	{const e = $derived(shown(u))}
	<div class="flex items-center justify-end gap-0.5">
		{#if isDeleted(u)}
			{@render actionButton(Undo2Icon, m.admin_undo_delete({ name: u.username }), () =>
				toggleRemoval(u)
			)}
		{:else}
			{@render actionButton(
				e.isAdmin ? ShieldOffIcon : ShieldCheckIcon,
				e.isAdmin ? m.admin_action_demote() : m.admin_action_promote(),
				() => toggleAdmin(u),
				e.isAdmin ? reasonFor(u, 'demote') : null
			)}
			{@render actionButton(
				e.disabled ? UserRoundCheckIcon : PowerIcon,
				e.disabled ? m.admin_action_enable() : m.admin_action_disable(),
				() => toggleDisabled(u),
				e.disabled ? null : reasonFor(u, 'disable')
			)}
			{@render actionButton(
				KeyRoundIcon,
				m.admin_action_reset(),
				() => (resetFor = u),
				isDirectoryAccount(u)
					? m.users_directory_no_password()
					: u.id === meId
						? m.admin_self_reset()
						: null
			)}
			{#if twoFactorOff(u)}
				{@render actionButton(
					Undo2Icon,
					m.admin_undo_two_factor_off({ name: u.username }),
					() => flipTwoFactor(u)
				)}
			{:else if u.twoFactor && u.id !== meId}
				{@render actionButton(SmartphoneIcon, m.admin_action_two_factor_off(), () =>
					flipTwoFactor(u)
				)}
			{/if}
			{#if u.id in changes.passwords}
				{@render actionButton(Undo2Icon, m.admin_undo_password({ name: u.username }), () =>
					dropPassword(u)
				)}
			{/if}
			{@render actionButton(
				Trash2Icon,
				m.admin_action_delete(),
				() => (deleteFor = u),
				reasonFor(u, 'delete'),
				true
			)}
		{/if}
	</div>
{/snippet}

<div class="flex min-h-full flex-col">
	<section aria-labelledby="users-title" class="flex-1">
		<div class="mb-4 flex flex-wrap items-center justify-between gap-3">
			<div>
				<h2 id="users-title" class="text-xl font-bold">{m.admin_users_title()}</h2>
				<p class="text-muted-foreground">{m.admin_users_intro()}</p>
			</div>
			<Button onclick={() => (createOpen = true)}>
				<UserPlusIcon aria-hidden="true" />
				{m.admin_add_user()}
			</Button>
		</div>

		{#if status === 'loading'}
			<div class="flex flex-col gap-2" aria-busy="true" aria-label={m.state_loading()}>
				{#each [0, 1, 2] as row (row)}
					<Skeleton class="h-14 w-full" />
				{/each}
			</div>
		{:else if status === 'error'}
			<div
				class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-4"
			>
				<p class="flex-1">{m.admin_users_error()}</p>
				<Button variant="secondary" onclick={load}>
					<RotateCcwIcon aria-hidden="true" />
					{m.action_retry()}
				</Button>
			</div>
		{:else}
			{#if toLink > 0}
				<div
					role="status"
					class="mb-4 flex flex-wrap items-center gap-3 rounded-lg border border-warning/40 bg-warning-soft px-4 py-3 text-sm"
					data-to-link
				>
					<p class="flex-1">{m.directory_notice({ count: toLink })}</p>
					<a
						href={resolve('/(app)/admin/directory')}
						class="font-semibold text-primary-ink underline"
					>
						{m.directory_notice_go()}
					</a>
				</div>
			{/if}
			{#if directoryOn}
				<div
					class="mb-4 flex flex-wrap items-center gap-2"
					role="group"
					aria-label={m.users_filter_label()}
					data-users-filter
				>
					{#each [['all', m.users_filter_all], ['gone', m.users_filter_gone]] as const as [value, label] (value)}
						<button
							type="button"
							aria-pressed={view === value}
							class={cn(
								'min-h-9 rounded-full border px-3 text-sm font-semibold pointer-coarse:min-h-11',
								view === value
									? 'border-primary bg-primary-soft text-primary-ink'
									: 'border-border text-muted-foreground hover:bg-accent'
							)}
							onclick={() => (view = value)}
						>
							{label()}
						</button>
					{/each}
				</div>
				{#if view === 'gone' && visible.length === 0}
					<p class="mb-4 text-muted-foreground" data-gone-empty>
						{m.users_filter_none()}
					</p>
				{/if}
			{/if}
			{#if savedCreation}
				<fieldset
					class="mb-4 rounded-lg border border-border bg-card p-4"
					aria-describedby="link-default-hint"
				>
					<legend class="px-1 font-semibold">{m.admin_links_default_title()}</legend>
					<p id="link-default-hint" class="mb-2 text-sm text-muted-foreground">
						{m.admin_links_default_hint()}
					</p>
					<div class="flex flex-col gap-1 sm:flex-row sm:gap-6">
						{#each CREATION_OPTIONS as option (option.value)}
							<label
								class="flex min-h-9 cursor-pointer items-center gap-2 pointer-coarse:min-h-11"
							>
								<input
									type="radio"
									name="link-creation"
									class="size-4.5 cursor-pointer accent-primary"
									value={option.value}
									checked={wantedCreation === option.value}
									onchange={() =>
										edit(
											setLinkCreation(changes, option.value, savedCreation!),
											linkCreationKey
										)}
								/>
								<span>{option.label()}</span>
								{#if changes.linkCreation === option.value}{@render tag(
										m.admin_badge_changed()
									)}{/if}
							</label>
						{/each}
					</div>
					{@render note(noteOf(linkCreationKey))}
				</fieldset>
			{/if}
			{#if savedExport !== null}
				<fieldset
					class="mb-4 rounded-lg border border-border bg-card p-4"
					aria-describedby="export-default-hint"
				>
					<legend class="px-1 font-semibold">{m.admin_users_export_title()}</legend>
					<p id="export-default-hint" class="mb-2 text-sm text-muted-foreground">
						{m.admin_users_export_hint()}
					</p>
					<label
						class="flex min-h-9 cursor-pointer items-center gap-2 pointer-coarse:min-h-11"
					>
						<input
							type="checkbox"
							class="size-4.5 cursor-pointer accent-primary"
							aria-describedby="export-default-hint"
							checked={wantedExport}
							onchange={(event) =>
								edit(
									setPersonalExport(
										changes,
										event.currentTarget.checked,
										savedExport!
									),
									personalExportKey
								)}
						/>
						<span>{m.admin_users_export_label()}</span>
						{#if changes.personalExport !== undefined}{@render tag(
								m.admin_badge_changed()
							)}{/if}
					</label>
					{@render note(noteOf(personalExportKey))}
				</fieldset>
			{/if}
			<!-- Wide screens: a table. -->
			<div class="hidden overflow-hidden rounded-lg border border-border bg-card md:block">
				<table class="w-full border-collapse text-start">
					<caption class="sr-only">{m.admin_users_title()}</caption>
					<thead>
						<tr class="border-b border-border text-sm text-muted-foreground">
							<th scope="col" class="px-4 py-2.5 text-start font-semibold">
								{m.admin_col_name()}
							</th>
							<th scope="col" class="px-3 py-2.5 text-start font-semibold">
								{m.admin_col_role()}
							</th>
							<th
								scope="col"
								class="hidden px-3 py-2.5 text-start font-semibold xl:table-cell"
							>
								{m.admin_col_source()}
							</th>
							<th scope="col" class="px-3 py-2.5 text-start font-semibold">
								{m.admin_col_space()}
							</th>
							<th scope="col" class="px-3 py-2.5 text-start font-semibold">
								{m.admin_links_col()}
							</th>
							<th
								scope="col"
								class="hidden px-3 py-2.5 text-start font-semibold xl:table-cell"
							>
								{m.admin_col_last_login()}
							</th>
							<th scope="col" class="px-4 py-2.5 text-end font-semibold">
								<span class="sr-only">{m.admin_col_actions()}</span>
							</th>
						</tr>
					</thead>
					<tbody>
						{#each visible as u (u.id)}
							<tr
								class={cn(
									'h-14 border-b border-border last:border-b-0 hover:bg-secondary/60',
									isDeleted(u) && 'bg-destructive/5'
								)}
							>
								<td class="max-w-56 px-4 py-2">
									{@render identity(u)}
									{@render note(noteOf(...stepKeysOf(u.id)))}
								</td>
								<td class="px-3 py-2">{@render roleBadge(u)}</td>
								<td class="hidden px-3 py-2 xl:table-cell">
									{@render sourceBadge(u)}
								</td>
								<td class="px-3 py-2">{@render usage(u)}</td>
								<td class="px-3 py-2">{@render linkSetting(u, 'table')}</td>
								<td class="hidden px-3 py-2 text-sm xl:table-cell">
									{@render lastLogin(u)}
								</td>
								<td class="px-4 py-2">{@render actions(u)}</td>
							</tr>
						{/each}
						{#each changes.creates as c (c.key)}
							<tr
								class="h-14 border-b border-border bg-warning-soft/40 last:border-b-0"
							>
								<td class="max-w-56 px-4 py-2">
									{@render newIdentity(c)}
									{@render note(noteOf(createKey(c.key)))}
								</td>
								<td class="px-3 py-2">{@render newRole(c)}</td>
								<td class="hidden px-3 py-2 xl:table-cell">
									{@render sourceBadge({ source: 'local' })}
								</td>
								<td class="px-3 py-2 text-sm text-muted-foreground">
									{m.admin_new_space()}
								</td>
								<td class="px-3 py-2"></td>
								<td class="hidden px-3 py-2 xl:table-cell"></td>
								<td class="px-4 py-2">{@render newActions(c)}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>

			<!-- Phones: one card per person. -->
			<ul class="flex flex-col gap-3 md:hidden" aria-label={m.admin_users_title()}>
				{#each visible as u (u.id)}
					<li
						class={cn(
							'flex flex-col gap-3 rounded-lg border border-border bg-card p-4',
							isDeleted(u) && 'bg-destructive/5'
						)}
					>
						<div>
							{@render identity(u)}
							{@render note(noteOf(...stepKeysOf(u.id)))}
						</div>
						<div class="flex flex-wrap items-center gap-2">
							{@render roleBadge(u)}
							{@render sourceBadge(u)}
						</div>
						{@render usage(u)}
						<div>
							<p class="mb-1 text-sm font-semibold">{m.admin_links_col()}</p>
							{@render linkSetting(u, 'card')}
						</div>
						<div
							class="flex items-center justify-between gap-2 border-t border-border pt-2"
						>
							<span class="text-sm text-muted-foreground">
								{m.label_colon({ label: m.admin_col_last_login() })}
								{@render lastLogin(u)}
							</span>
							{@render actions(u)}
						</div>
					</li>
				{/each}
				{#each changes.creates as c (c.key)}
					<li
						class="flex flex-col gap-3 rounded-lg border border-border bg-warning-soft/40 p-4"
					>
						<div>
							{@render newIdentity(c)}
							{@render note(noteOf(createKey(c.key)))}
						</div>
						<div class="flex flex-wrap items-center gap-2">
							{@render newRole(c)}
							{@render sourceBadge({ source: 'local' })}
						</div>
						<div
							class="flex items-center justify-between gap-2 border-t border-border pt-2"
						>
							<span class="text-sm text-muted-foreground">{m.admin_new_space()}</span>
							{@render newActions(c)}
						</div>
					</li>
				{/each}
			</ul>
		{/if}
	</section>

	<!-- v0.6: one section per issue, each in its own file (#lib/admin/user-sections.ts). -->
	<UserGroupsSection {users} bind:section={sections.groups} />

	<UserAddonsSection {users} />

	<UserQuotaSection {users} bind:section={sections.quota} />

	<UserPasswordSection {users} bind:section={sections.password} />

	<UserDialogs
		bind:createOpen
		bind:resetFor
		bind:deleteFor
		isNameTaken={(name) => isNameTaken(users, changes, name)}
		oncreate={addNew}
		onpassword={(u, password) => edit(setPassword(changes, u.id, password), passwordKey(u.id))}
		ondelete={toggleRemoval}
	/>

	<SaveBar />
</div>

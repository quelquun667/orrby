<script lang="ts">
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import CircleXIcon from '@lucide/svelte/icons/circle-x';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import {
		api,
		ApiError,
		type AddonId,
		type EntraTestReport,
		type FieldErrors
	} from '#lib/api/index.ts';
	import { textOf } from '#lib/addons/text.ts';
	import type { SettingsChange, SettingsRefusal } from '#lib/addons/model.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { cn } from '#lib/utils.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import ChangedNote from '#lib/components/admin/ChangedNote.svelte';
	import DirectorySyncPanel from '#lib/components/admin/DirectorySyncPanel.svelte';
	import EntraGroupPicker from '#lib/components/admin/EntraGroupPicker.svelte';
	import {
		bodyOf,
		changed,
		draftOf,
		ENTRA_CLOUDS,
		ENTRA_SETTING_KEYS,
		problemText,
		secretMoved,
		validate,
		type EntraDraft,
		type GroupRef
	} from '#lib/directory/entra.ts';
	import {
		CHANGED_BORDER,
		plainField,
		secretField,
		type ChangedField
	} from '#lib/forms/changed-fields.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The settings of the Entra ID component (1.11.0), on the page of the
	 * component (1.13.0: three sibling cards, "Settings", "Test" and
	 * "Synchronization", with their anchors; the page lays them out). It loads the settings itself but does not
	 * save them: what differs from what is stored goes up to the page
	 * (`onchange`) as a pending change, sent by the page's "Save" bar (which
	 * asks the password again). The client secret is never part of the
	 * settings: typed, it goes by its own route after them; erased, it is an
	 * action of its own, confirmed here. "Test" tries the draft and saves
	 * nothing. The sync, its preview and its history are DirectorySyncPanel.
	 */
	let {
		addonId,
		onchange = () => {},
		refusal = null,
		generation = 0,
		disabled = false
	}: {
		addonId: AddonId;
		onchange?: (change: SettingsChange | null) => void;
		refusal?: SettingsRefusal | null;
		generation?: number;
		disabled?: boolean;
	} = $props();

	let loadState = $state<'loading' | 'ready' | 'error'>('loading');
	let saved = $state.raw<EntraDraft | null>(null);
	let secretSet = $state(false);
	// The client secret's expiry, as the status says it: a warning above the secret field.
	let expiry = $state<'' | 'soon' | 'expired'>('');
	let expiryOn = $state('');
	let draft = $state<EntraDraft>(draftOf({}));
	let errors = $state<Record<string, string>>({});
	let note = $state<string | null>(null);
	let replacing = $state(false);
	let testing = $state(false);
	let result = $state.raw<EntraTestReport | 'error' | 'busy' | null>(null);
	// The sentence of a refused test (422, 503); null for a failure with no sentence of its own.
	let testText = $state<string | null>(null);
	let clearOpen = $state(false);
	let clearing = $state(false);
	let clearButton = $state<HTMLButtonElement | null>(null);

	async function expired() {
		session.expire();
		await goto(resolve('/login'));
	}

	async function load() {
		if (saved === null) loadState = 'loading';
		try {
			const [answer, status] = await Promise.all([
				api.addonSettings(addonId),
				api.directory.entraStatus()
			]);
			// The names of the groups come from the last read; before it, the ids only.
			const names: Record<string, string> = {};
			for (const g of status.groups) names[g.id] = g.name;
			// The administrators group is not among the synced ones: its own key.
			if (status.adminGroup) names[status.adminGroup.id] = status.adminGroup.name;
			if (saved !== null) {
				errors = {};
				note = null;
			}
			saved = draftOf(answer.settings, names);
			secretSet = status.secretSet;
			expiry = status.secretExpiry;
			expiryOn = status.secretExpiresOn;
			draft = draftOf(answer.settings, names);
			replacing = false;
			result = null;
			testText = null;
			loadState = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else if (saved === null) loadState = 'error';
		}
	}
	$effect(() => {
		void generation;
		untrack(() => void load());
	});

	const dirty = $derived(saved !== null && changed(draft, saved));

	/*
	 * The fields that differ from what is stored, by key, with what they held
	 * before. The secret is one of them when one is typed, and has no `before`:
	 * its value goes nowhere.
	 */
	const changes = $derived.by((): Record<string, ChangedField> => {
		if (saved === null) return {};
		const now = bodyOf(draft);
		const was = bodyOf(saved);
		const differs = (key: (typeof ENTRA_SETTING_KEYS)[number]) =>
			JSON.stringify(now[key]) !== JSON.stringify(was[key]);
		const found: Record<string, ChangedField> = {};
		const nameOf = (g: GroupRef) => g.name || g.id;
		if (differs('cloud'))
			found.cloud = plainField(
				m.addon_entra_cloud_label(),
				ENTRA_CLOUDS.find((c) => c.value === saved?.cloud)?.label()
			);
		if (differs('tenantId'))
			found.tenantId = plainField(m.addon_entra_tenant_label(), was.tenantId);
		if (differs('clientId'))
			found.clientId = plainField(m.addon_entra_client_label(), was.clientId);
		if (differs('secretExpiresOn'))
			found.secretExpiresOn = plainField(m.addon_entra_expiry_label(), was.secretExpiresOn);
		if (differs('groups'))
			found.groups = plainField(
				m.addon_entra_groups_label(),
				saved.groups.map(nameOf).join(', ')
			);
		if (differs('adminGroup'))
			found.adminGroup = plainField(
				m.addon_entra_admin_group_label(),
				saved.adminGroup ? nameOf(saved.adminGroup) : ''
			);
		if (differs('includeGuests'))
			found.includeGuests = plainField(
				m.addon_entra_guests_label(),
				was.includeGuests ? m.admin_storage_on() : m.admin_storage_off()
			);
		if (differs('intervalMinutes'))
			found.intervalMinutes = plainField(
				m.addon_entra_interval_label(),
				saved.intervalMinutes
			);
		if (draft.secret !== '') found.secret = secretField(m.addon_entra_secret_label());
		return found;
	});
	const changedFields = $derived(Object.values(changes));
	const marked = (key: string) => (changes[key] ? CHANGED_BORDER : undefined);

	const expiryDate = $derived(
		expiryOn
			? new Intl.DateTimeFormat(getLocale(), { dateStyle: 'long', timeZone: 'UTC' }).format(
					new Date(`${expiryOn}T00:00:00Z`)
				)
			: ''
	);
	// The date and the secret are bordered in orange while the secret expires soon or has expired.
	const expiring = $derived(expiry !== '' ? 'border-warning' : undefined);

	$effect(() => {
		if (saved === null) return;
		const current = changed(draft, saved)
			? (() => {
					const found = validate(draft);
					const typed = draft.secret;
					return {
						body: Object.keys(found).length > 0 ? null : { ...bodyOf(draft) },
						errors: { ...found } as unknown as FieldErrors,
						changed: changedFields.map((f) => ({ ...f })),
						...(typed === '' ? {} : { after: () => saveSecret(typed) })
					};
				})()
			: null;
		untrack(() => onchange(current));
	});

	$effect(() => {
		if (!refusal) return;
		errors = { ...refusal.fields };
		note = refusal.note ?? null;
	});

	/** The secret goes after the settings, by its own route (never in the settings). */
	async function saveSecret(secret: string) {
		try {
			await api.directory.setEntraSecret(secret);
		} catch (error) {
			if (
				error instanceof ApiError &&
				(error.code === 'addon_entra_secret_invalid' ||
					error.code === 'addon_entra_not_configured')
			)
				throw new ApiError(422, 'validation', 'The secret is not valid', {
					fields: { secret: 'addon_entra_secret_invalid' }
				});
			throw error;
		}
	}

	const problem = (key: string | undefined) =>
		key === undefined ? null : textOf(key, m.err_invalid());

	function edit(key: string) {
		delete errors[key];
		note = null;
		result = null;
		testText = null;
	}

	const moved = $derived(saved !== null && secretSet && secretMoved(draft, saved));
	const kept = $derived(secretSet && !moved);
	const showSecretInput = $derived(!kept || replacing);

	async function test() {
		if (saved === null) return;
		const found = validate(draft);
		if (Object.keys(found).length > 0) {
			errors = found;
			return;
		}
		testing = true;
		result = null;
		testText = null;
		try {
			result = await api.directory.testEntra(
				{ ...bodyOf(draft) },
				draft.secret === '' ? undefined : draft.secret
			);
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else if (error instanceof ApiError && error.status === 429) result = 'busy';
			else {
				result = 'error';
				testText = refusalText(error);
			}
		} finally {
			testing = false;
		}
	}

	/** The sentence of a test the server refused: a 422 names the field, a 503 says the component stopped. */
	function refusalText(error: unknown): string | null {
		if (!(error instanceof ApiError)) return null;
		if (error.status === 422) {
			const fields = error.fields ? Object.values(error.fields) : [];
			return fields.length > 0 ? problem(fields[0]) : textOf(error.code, '');
		}
		return error.status === 503 ? m.addons_error_title() : null;
	}

	async function clearSecret() {
		clearing = true;
		try {
			await api.directory.clearEntraSecret();
			clearOpen = false;
			secretSet = false;
			replacing = false;
			draft.secret = '';
			toast.success(m.addon_entra_secret_cleared());
		} catch (error) {
			clearOpen = false;
			if (error instanceof ApiError && error.status === 401) await expired();
			else if (!(error instanceof ApiError && error.code === 'cancelled'))
				toast.error(m.addon_entra_secret_clear_error());
		} finally {
			clearing = false;
		}
	}

	function setGroups(next: GroupRef[]) {
		draft.groups = next;
		edit('groups');
	}
	function setAdminGroup(next: GroupRef[]) {
		draft.adminGroup = next[0] ?? null;
		edit('adminGroup');
	}

	const report = $derived(result !== null && typeof result === 'object' ? result : null);
	const nameOfGroup = (g?: { id: string; name: string }) => g?.name || g?.id || '';
	const area =
		'w-full rounded-md border border-input bg-background px-3 py-2 outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60';
</script>

<section
	id="reglages"
	class="flex scroll-mt-4 flex-col gap-4 rounded-lg border border-border bg-card p-4 md:p-6"
	aria-labelledby="directory-settings-title-entra"
	data-settings="entra"
>
	<h3 id="directory-settings-title-entra" class="text-lg font-semibold">
		{m.addon_page_section_settings()}
	</h3>

	{#if loadState === 'loading'}
		<Skeleton class="h-40 w-full" aria-busy="true" />
	{:else if loadState === 'error'}
		<div class="flex flex-wrap items-center gap-3">
			<p role="alert" class="flex-1">{m.addon_entra_settings_load_error()}</p>
			<Button variant="secondary" size="sm" onclick={load}>{m.action_retry()}</Button>
		</div>
	{:else}
		<form class="flex flex-col gap-4" novalidate onsubmit={(event) => event.preventDefault()}>
			<p class="text-sm text-muted-foreground" data-entra-note>
				{m.addon_entra_note_sso()}
				<a
					href={resolve('/(app)/admin/components/[id]', { id: 'sso' })}
					class="font-semibold text-primary-ink underline"
					data-entra-sso-link
				>
					{m.addon_form_sso_link()}
				</a>
			</p>
			<fieldset {disabled} class="contents">
				<div class="flex flex-col gap-1.5">
					<label for="entra-cloud" class="text-base font-semibold">
						{m.addon_entra_cloud_label()}
					</label>
					<select
						id="entra-cloud"
						class={cn(area, 'max-w-72', marked('cloud'))}
						bind:value={draft.cloud}
						onchange={() => edit('cloud')}
					>
						{#each ENTRA_CLOUDS as cloud (cloud.value)}
							<option value={cloud.value}>{cloud.label()}</option>
						{/each}
					</select>
					{#if errors.cloud}
						<p role="alert" class="text-sm text-destructive">{problem(errors.cloud)}</p>
					{/if}
					<ChangedNote field={changes.cloud} name="cloud" />
				</div>

				<div class="flex flex-col gap-1.5">
					<Field
						id="entra-tenantId"
						label={m.addon_entra_tenant_label()}
						bind:value={draft.tenantId}
						error={problem(errors.tenantId)}
						autocomplete="off"
						spellcheck={false}
						inputClass={cn('font-mono', marked('tenantId'))}
						oninput={() => edit('tenantId')}
					/>
					<ChangedNote field={changes.tenantId} name="tenantId" />
				</div>
				<div class="flex flex-col gap-1.5">
					<Field
						id="entra-clientId"
						label={m.addon_entra_client_label()}
						bind:value={draft.clientId}
						error={problem(errors.clientId)}
						autocomplete="off"
						spellcheck={false}
						inputClass={cn('font-mono', marked('clientId'))}
						oninput={() => edit('clientId')}
					/>
					<ChangedNote field={changes.clientId} name="clientId" />
				</div>

				<div class="flex flex-col gap-1.5">
					<label for="entra-expiry" class="text-base font-semibold">
						{m.addon_entra_expiry_label()}
					</label>
					<input
						id="entra-expiry"
						type="date"
						class={cn(area, 'max-w-48', expiring, marked('secretExpiresOn'))}
						aria-describedby="entra-expiry-hint"
						aria-invalid={errors.secretExpiresOn ? 'true' : undefined}
						bind:value={draft.secretExpiresOn}
						oninput={() => edit('secretExpiresOn')}
					/>
					<p id="entra-expiry-hint" class="text-sm text-muted-foreground">
						{m.addon_entra_expiry_hint()}
					</p>
					{#if errors.secretExpiresOn}
						<p role="alert" class="text-sm text-destructive">
							{problem(errors.secretExpiresOn)}
						</p>
					{/if}
					<ChangedNote field={changes.secretExpiresOn} name="secretExpiresOn" />
				</div>

				{#if expiry !== ''}
					<!-- The banner at the top of the Administration says it too; this one stays by the field to replace. -->
					<div
						data-secret-expiry={expiry}
						class="flex items-start gap-3 rounded-lg border border-warning/40 bg-warning-soft px-4 py-2.5"
					>
						<TriangleAlertIcon
							class="mt-0.5 size-4 shrink-0 text-warning"
							aria-hidden="true"
						/>
						<div class="min-w-0 flex-1">
							<p class="font-medium">
								{expiry === 'expired'
									? m.addon_entra_banner_expired({ date: expiryDate })
									: m.addon_entra_banner_soon({ date: expiryDate })}
							</p>
							{#if expiry === 'expired'}
								<p class="text-sm">{m.addon_entra_banner_expired_todo()}</p>
							{/if}
							<p class="text-sm text-muted-foreground">
								{m.addon_entra_banner_sso()}
							</p>
						</div>
					</div>
				{/if}

				<div class="flex flex-col gap-1.5" data-secret="client_secret">
					{#if showSecretInput}
						<Field
							id="entra-secret"
							label={m.addon_entra_secret_label()}
							bind:value={draft.secret}
							password
							autocomplete="off"
							error={problem(errors.secret)}
							inputClass={cn(changes.secret ? CHANGED_BORDER : expiring)}
							oninput={() => edit('secret')}
						/>
						<ChangedNote field={changes.secret} name="secret" />
						{#if moved}
							<p class="text-sm text-muted-foreground" data-secret-moved>
								{m.addon_entra_secret_moved()}
							</p>
						{/if}
						{#if replacing}
							<div>
								<Button
									type="button"
									variant="secondary"
									size="sm"
									onclick={() => {
										replacing = false;
										draft.secret = '';
									}}
								>
									{m.addon_directory_secret_keep()}
								</Button>
							</div>
						{/if}
					{:else}
						<p class="text-base font-semibold">{m.addon_entra_secret_label()}</p>
						<div class="flex flex-wrap items-center gap-3">
							<span class="font-mono" data-secret-saved>
								{m.addon_directory_secret_saved()}
							</span>
							<Button
								type="button"
								variant="secondary"
								size="sm"
								onclick={() => (replacing = true)}
							>
								{m.addon_directory_secret_replace()}
							</Button>
							<Button
								type="button"
								variant="ghost"
								size="sm"
								class="text-destructive"
								bind:ref={clearButton}
								onclick={() => (clearOpen = true)}
								data-secret-clear
							>
								{m.addon_entra_secret_clear()}
							</Button>
						</div>
					{/if}
				</div>

				<div class="flex flex-col gap-1.5">
					<EntraGroupPicker
						id="entra-groups"
						label={m.addon_entra_groups_label()}
						selected={draft.groups}
						empty={m.addon_entra_groups_none()}
						error={problem(errors.groups)}
						{disabled}
						onchange={setGroups}
					/>
					<ChangedNote field={changes.groups} name="groups" />
				</div>
				<div class="flex flex-col gap-1.5">
					<EntraGroupPicker
						id="entra-admin-group"
						label={m.addon_entra_admin_group_label()}
						selected={draft.adminGroup ? [draft.adminGroup] : []}
						single
						empty={m.addon_entra_admin_group_none()}
						error={problem(errors.adminGroup)}
						{disabled}
						onchange={setAdminGroup}
					/>
					<ChangedNote field={changes.adminGroup} name="adminGroup" />
				</div>

				<div class="flex flex-col gap-1.5">
					<div class="flex items-center gap-3">
						<Switch
							bind:checked={draft.includeGuests}
							aria-labelledby="entra-guests-label"
							onCheckedChange={() => edit('includeGuests')}
						/>
						<span id="entra-guests-label">{m.addon_entra_guests_label()}</span>
					</div>
					<ChangedNote field={changes.includeGuests} name="includeGuests" />
				</div>

				<div class="flex flex-col gap-1.5">
					<Field
						id="entra-intervalMinutes"
						label={m.addon_entra_interval_label()}
						bind:value={draft.intervalMinutes}
						error={problem(errors.intervalMinutes)}
						inputmode="numeric"
						autocomplete="off"
						class="max-w-48"
						inputClass={cn(marked('intervalMinutes'))}
						oninput={() => edit('intervalMinutes')}
					/>
					<ChangedNote field={changes.intervalMinutes} name="intervalMinutes" />
				</div>
			</fieldset>
			{#if note}
				<p role="alert" class="text-sm text-destructive">{note}</p>
			{/if}
		</form>
	{/if}
</section>

{#if loadState === 'ready'}
	<section
		id="test"
		class="flex scroll-mt-4 flex-col gap-3 rounded-lg border border-border bg-card p-4 md:p-6"
		aria-labelledby="directory-test-title-entra"
		data-test="entra"
	>
		<h3 id="directory-test-title-entra" class="text-lg font-semibold">
			{m.addon_page_section_test()}
		</h3>
		<p class="text-sm text-muted-foreground">{m.addon_form_test_hint()}</p>
		<div class="flex flex-wrap items-center gap-3">
			<Button type="button" variant="secondary" loading={testing} onclick={test}>
				{testing ? m.addon_directory_testing() : m.addon_directory_test()}
			</Button>
		</div>

		<div aria-live="polite" data-test-result>
			{#if result === 'error'}
				<p role="alert" class="text-sm text-destructive">
					{testText || m.addon_directory_test_error()}
				</p>
			{:else if result === 'busy'}
				<p role="alert" class="text-sm text-destructive">{m.addon_entra_test_busy()}</p>
			{:else if report}
				<div class="flex flex-col gap-2 rounded-md bg-secondary/60 p-3 text-sm">
					<p class="flex items-center gap-2 font-semibold">
						{#if report.ok}
							<CircleCheckIcon class="size-4 text-success" aria-hidden="true" />
							{(report.peopleAtLeast
								? m.addon_entra_test_ok_at_least
								: m.addon_entra_test_ok)({
								people: report.people,
								groups: report.groups.length
							})}
						{:else}
							<CircleXIcon class="size-4 text-destructive" aria-hidden="true" />
							{m.addon_directory_test_failed()}
						{/if}
					</p>
					{#if report.ok && report.guestsSkipped > 0}
						<!-- Left out as the sync leaves them (includeGuests off): never in the count above. -->
						<p data-test-guests>
							{m.addon_entra_first_guests({ count: report.guestsSkipped })}
						</p>
					{/if}
					{#if !report.ok && report.key}
						<p data-test-problem>
							{problemText(report.key, {
								permission: report.permission,
								group: nameOfGroup(report.group),
								issuer: report.issuer
							})}
							{#if report.step}
								<span class="text-muted-foreground">
									({m.addon_entra_test_step({ step: report.step })})
								</span>
							{/if}
						</p>
					{/if}
					{#if report.ok && report.groups.length > 0}
						<ul class="list-inside list-disc" data-test-groups>
							{#each report.groups as group (group.id)}
								<li>
									{group.name} ·
									{m.addon_entra_groups_read_line({ count: group.people })}
								</li>
							{/each}
						</ul>
					{/if}
					{#each report.warnings as warning (warning.group.id)}
						<p class="flex items-start gap-2 text-warning" data-test-warning>
							<TriangleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
							<span>
								{m.addon_entra_warning_group_public({
									group: nameOfGroup(warning.group)
								})}
							</span>
						</p>
					{/each}
				</div>
			{/if}
		</div>
	</section>

	<DirectorySyncPanel addon="entra" {dirty} />
{/if}

<Dialog.Root bind:open={clearOpen}>
	<Dialog.Content
		onOpenAutoFocus={focusFirstControl}
		onCloseAutoFocus={(event) => {
			// Back to the button that opened it (it stays on the page).
			event.preventDefault();
			clearButton?.focus();
		}}
	>
		<form
			class="grid gap-4"
			onsubmit={(event) => {
				event.preventDefault();
				void clearSecret();
			}}
		>
			<Dialog.Header>
				<Dialog.Title>{m.addon_entra_secret_clear_title()}</Dialog.Title>
				<Dialog.Description>{m.addon_entra_secret_clear_text()}</Dialog.Description>
			</Dialog.Header>
			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'secondary' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button type="submit" variant="destructive" loading={clearing}>
					{m.addon_entra_secret_clear()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

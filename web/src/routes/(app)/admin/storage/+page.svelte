<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import CloudIcon from '@lucide/svelte/icons/cloud';
	import InfoIcon from '@lucide/svelte/icons/info';
	import LockIcon from '@lucide/svelte/icons/lock';
	import ServerIcon from '@lucide/svelte/icons/server';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import {
		api,
		ApiError,
		type AdminSettings,
		type AdminStorage,
		type CheckFinding,
		type FieldErrors,
		type Mount,
		type User
	} from '#lib/api/index.ts';
	import { fieldMessage } from '#lib/auth/messages.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import CheckupPanel from '#lib/components/storage/CheckupPanel.svelte';
	import CheckupList from '#lib/components/storage/CheckupList.svelte';
	import Deferred from '#lib/components/app/Deferred.svelte';
	import MoveSection from '#lib/components/storage/move/MoveSection.svelte';
	import MountsSection from '#lib/components/storage/MountsSection.svelte';
	import VaultResetDialog from '#lib/components/storage/VaultResetDialog.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import {
		applySteps,
		blockedSteps,
		countChanges as countMountChanges,
		emptyPending as emptyMountsPending,
		planSteps,
		settle as settleMounts,
		type Step
	} from '#lib/forms/mounts-pending.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import { countSettingChanges, settingsPatch } from '#lib/forms/settings-pending.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import {
		canEnterKeys,
		countKeyChanges,
		emptyDraft,
		isEditingKeys,
		validateKeys
	} from '#lib/forms/storage-pending.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { hasProblem, s3ServiceFails } from '#lib/storage/checkup.ts';
	import { mountSaveError } from '#lib/storage/mount-errors.ts';
	import { keyState, lockText } from '#lib/storage/vault.ts';

	/*
	 * Administration > Storage: the storage chosen at setup, its state, where
	 * the data lives, the S3 keys ("•••• saved · Replace", through the "Save"
	 * bar and the leave dialog like the Users page), the "Vault locked"
	 * banner with its reset, and the checkup. The S3 settings are read only here;
	 * the storage itself is moved (local to S3, back, or to another S3) from
	 * the card "Change storage", an action that does not use the "Save" bar. The mounted
	 * folders (existing folders shown as they are) are listed, added, changed,
	 * scanned again and removed here; like the keys they go through the "Save"
	 * bar, one call per change.
	 */
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let storage = $state<AdminStorage | null>(null);
	let resetOpen = $state(false);

	let checkup = $state<{
		status: 'idle' | 'loading' | 'ready' | 'error';
		findings: CheckFinding[];
		checkedAt: string;
	}>({ status: 'idle', findings: [], checkedAt: '' });

	// The S3 keys typed and not saved yet: in memory only.
	let draft = $state(emptyDraft());
	let fieldErrors = $state<FieldErrors>({});
	let note = $state<string | null>(null);
	// What the last refused test found: shown under the keys, which stay pending.
	let keysFindings = $state<CheckFinding[]>([]);

	// The mounted spaces: what is pending, why a step failed, and who can be given access.
	let mountsPending = $state(emptyMountsPending());
	let mountErrors = $state<Record<string, string>>({});
	let users = $state<User[]>([]);
	let usersFailed = $state(false);

	// The administration settings: what the server holds, and the switches as left on screen.
	let settings = $state<AdminSettings | null>(null);
	let settingsDraft = $state<AdminSettings>({ homeDiskForQuotaUsers: false });
	let settingsFailed = $state(false);

	/** The switch about the server's free space only means something once an account has a quota. */
	const hasQuotaUsers = $derived(users.some((user) => user.quotaBytes !== null));
	const keyChanges = $derived(storage ? countKeyChanges(storage, draft) : 0);
	const settingChanges = $derived(countSettingChanges(settings, settingsDraft));
	const total = $derived(keyChanges + countMountChanges(mountsPending) + settingChanges);
	const editing = $derived(storage ? isEditingKeys(storage, draft) : false);

	/** The session is gone: set once, so the calls still in flight say it only once. */
	let gone = false;

	async function expired() {
		if (gone) return;
		gone = true;
		const lost = total > 0;
		pending.abandon();
		session.expire();
		if (lost) toast.error(m.admin_session_expired());
		await goto(resolve('/login'));
	}

	async function runCheckup() {
		checkup.status = 'loading';
		try {
			const report = await api.adminCheckup();
			checkup.findings = report.findings;
			checkup.checkedAt = report.checkedAt;
			checkup.status = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else checkup.status = 'error';
		}
	}

	async function load() {
		status = 'loading';
		try {
			storage = await api.adminStorage();
			status = 'ready';
			void runCheckup();
			void loadUsers();
			void loadSettings();
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else status = 'error';
		}
	}
	$effect(() => {
		void load();
	});

	/** The settings; the page works without them (the switches wait for a retry). */
	async function loadSettings() {
		try {
			settings = await api.adminSettings();
			settingsDraft = { ...settings };
			settingsFailed = false;
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else settingsFailed = true;
		}
	}

	/** The people who can be given access to a mounted space; the page works without them. */
	async function loadUsers() {
		try {
			users = (await api.listUsers()).users;
			usersFailed = false;
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else usersFailed = true;
		}
	}

	function edit(field: 'accessKey' | 'secretKey') {
		delete fieldErrors[field];
		note = null;
	}

	async function save() {
		if (!storage) return;
		if (keyChanges > 0) await saveKeys();
		if (gone) return;
		if (countMountChanges(mountsPending) > 0) await saveMounts();
		if (gone) return;
		if (settingChanges > 0) await saveSettings();
	}

	async function saveSettings() {
		if (!settings) return;
		try {
			settings = await api.updateAdminSettings(settingsPatch(settings, settingsDraft));
			settingsDraft = { ...settings };
			toast.success(m.admin_settings_saved());
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else toast.error(m.admin_settings_save_failed());
		}
	}

	async function runStep(step: Step) {
		if (step.kind === 'remove') await api.removeMount(step.id, { confirm: step.confirm });
		else if (step.kind === 'update') await api.updateMount(step.id, step.body);
		else if (step.kind === 'rescan') {
			await api.rescanMount(step.id, { confirmEmpty: step.confirmEmpty });
		} else await api.addMount(step.body);
	}

	/**
	 * Applies the mounted-space changes, one call each. What the browser
	 * already knows the server would refuse is not sent; what fails stays
	 * pending with its reason on its row.
	 */
	async function saveMounts() {
		if (!storage) return;
		const folders: Mount[] = storage.availableMounts;
		const steps = planSteps(storage.mounts, mountsPending);
		const blocked = blockedSteps(storage.mounts, folders, mountsPending);
		const errors: Record<string, string> = {};
		for (const step of steps) {
			const refused = blocked[step.key];
			if (refused) {
				errors[step.key] = mountSaveError(
					new ApiError(422, 'validation', 'invalid', {
						fields: {
							...(refused.path ? { path: refused.path } : {}),
							...(refused.name ? { name: refused.name } : {})
						}
					})
				);
			}
		}
		const result = await applySteps(
			steps.filter((step) => !(step.key in blocked)),
			runStep,
			(error) => error instanceof ApiError && error.status === 401
		);
		mountsPending = settleMounts(mountsPending, result.done);
		for (const failure of result.failed) errors[failure.key] = mountSaveError(failure.error);
		mountErrors = errors;
		if (result.failed.some((f) => f.error instanceof ApiError && f.error.status === 401)) {
			await expired();
			return;
		}
		if (result.done.length > 0) {
			await refresh();
			void runCheckup();
		}
		if (Object.keys(errors).length === 0) toast.success(m.admin_mounts_saved());
		else toast.error(m.admin_mounts_partly_saved());
	}

	async function saveKeys() {
		if (!storage) return;
		fieldErrors = validateKeys(draft);
		note = null;
		if (Object.keys(fieldErrors).length > 0) return;
		keysFindings = [];
		try {
			const result = await api.saveS3Keys({
				accessKey: draft.accessKey.trim(),
				secretKey: draft.secretKey
			});
			storage = result.storage;
			if (result.saved) {
				draft = emptyDraft();
				toast.success(m.admin_keys_saved());
				void runCheckup();
			} else {
				// Not saved: the keys stay pending, with what the test found.
				keysFindings = result.findings;
				note = m.admin_keys_not_saved();
			}
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) {
				await expired();
			} else if (error instanceof ApiError && error.code === 'validation' && error.fields) {
				fieldErrors = error.fields;
			} else if (error instanceof ApiError && error.code === 'vault_locked') {
				note = m.admin_keys_error_vault();
				await refresh();
			} else if (error instanceof ApiError && error.code === 'backend_locked') {
				note = m.admin_keys_error_backend();
			} else if (error instanceof ApiError && error.code === 'cancelled') {
				note = m.confirm_cancelled_note();
			} else {
				note =
					error instanceof ApiError && error.code === 'network'
						? m.err_network()
						: m.err_generic();
			}
		}
	}

	/** Drops the S3 keys typed and not saved (the vault was reset: they would not fit anyway). */
	function discardKeys() {
		draft = emptyDraft();
		fieldErrors = {};
		note = null;
		keysFindings = [];
	}

	/** Drops everything pending: the keys, the mounted-space changes and the switches. */
	function discard() {
		if (settings) settingsDraft = { ...settings };
		mountsPending = emptyMountsPending();
		mountErrors = {};
		discardKeys();
	}

	/** Reads the storage again (the vault changed under us). */
	async function refresh() {
		try {
			storage = await api.adminStorage();
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
		}
	}

	async function resetVault(fingerprint: string, recoveryKey?: string) {
		try {
			storage = await api.resetVault({
				confirm: true,
				fingerprint,
				...(recoveryKey ? { recoveryKey } : {})
			});
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) {
				await expired();
			} else if (
				error instanceof ApiError &&
				(error.code === 'vault_changed' || error.code === 'vault_not_locked')
			) {
				await refresh();
			}
			throw error;
		}
		discardKeys();
		toast.success(m.admin_vault_reset_done());
		void runCheckup();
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

	const STATE_LABELS = {
		ready: m.admin_storage_state_ready,
		vault_locked: m.admin_storage_state_vault_locked,
		keys_missing: m.admin_storage_state_keys_missing,
		misconfigured: m.admin_storage_state_misconfigured
	};

	/*
	 * The state the server reports only says the settings and keys are
	 * usable. When the checkup found the S3 service failing, "Works" would be
	 * wrong: say it is configured but unreachable.
	 */
	const unreachable = $derived(
		storage?.backend === 's3' &&
			storage.state === 'ready' &&
			checkup.status === 'ready' &&
			s3ServiceFails(checkup.findings)
	);
	const stateLabel = $derived(
		storage
			? unreachable
				? m.admin_storage_state_unreachable
				: STATE_LABELS[storage.state]
			: null
	);
	const stateOk = $derived(storage?.state === 'ready' && !unreachable);

	const KEY_LABELS = {
		set: m.admin_keys_set,
		unreadable: m.admin_keys_unreadable,
		unset: m.admin_keys_unset
	};
</script>

<section class="flex max-w-2xl flex-col gap-8" aria-labelledby="storage-title">
	<div>
		<h2 id="storage-title" class="text-xl font-bold">{m.admin_storage_title()}</h2>
		<p class="mt-1 text-muted-foreground">{m.admin_storage_intro()}</p>
	</div>

	{#if status === 'loading'}
		<div class="flex flex-col gap-3" aria-busy="true">
			<Skeleton class="h-24 w-full" />
			<Skeleton class="h-40 w-full" />
		</div>
	{:else if status === 'error' || !storage}
		<div class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3">
			<p role="alert" class="flex-1">{m.admin_storage_error()}</p>
			<Button variant="secondary" size="sm" onclick={load}>{m.action_retry()}</Button>
		</div>
	{:else}
		{#if storage.vault.locked}
			{const why = $derived(lockText(storage.vault.reason, storage.vault.keyPath))}
			<div
				role="alert"
				class="flex gap-3 rounded-lg border border-destructive bg-destructive-soft p-4"
			>
				<LockIcon class="mt-0.5 size-5 shrink-0 text-destructive" aria-hidden="true" />
				<div class="min-w-0 flex-1">
					<h3 class="text-lg font-semibold">{m.admin_vault_title()}</h3>
					<p class="mt-1">{m.admin_vault_why()}</p>
					<p class="mt-1 break-words">{why.text}</p>
					<p class="mt-1 text-sm break-words text-muted-foreground">
						<span class="font-semibold text-foreground">{m.checkup_todo_label()}</span>
						{why.todo}
					</p>
					<Button variant="destructive" class="mt-3" onclick={() => (resetOpen = true)}>
						{m.admin_vault_reset()}
					</Button>
				</div>
			</div>
		{/if}

		<section aria-labelledby="storage-kind-title" class="flex flex-col gap-3">
			<h3 id="storage-kind-title" class="sr-only">{m.admin_storage_kind()}</h3>
			<dl
				class="grid grid-cols-1 gap-x-6 gap-y-3 rounded-lg border border-border p-4 sm:grid-cols-[auto_1fr]"
			>
				<dt class="text-muted-foreground">{m.admin_storage_kind()}</dt>
				<dd class="flex items-center gap-2 font-semibold">
					{#if storage.backend === 's3'}
						<CloudIcon class="size-4 text-primary-ink" aria-hidden="true" />
						{m.admin_storage_kind_s3()}
					{:else}
						<ServerIcon class="size-4 text-primary-ink" aria-hidden="true" />
						{m.admin_storage_kind_local()}
					{/if}
				</dd>
				<dt class="text-muted-foreground">{m.admin_storage_state()}</dt>
				<dd class="flex items-center gap-2 font-semibold">
					{#if stateOk}
						<CircleCheckIcon class="size-4 text-success" aria-hidden="true" />
					{:else}
						<CircleAlertIcon class="size-4 text-destructive" aria-hidden="true" />
					{/if}
					{stateLabel?.()}
				</dd>
				<dt class="text-muted-foreground">{m.admin_storage_data_dir()}</dt>
				<dd class="min-w-0">
					<span class="font-mono text-sm break-all">{storage.dataDir}</span>
					<span class="mt-0.5 block text-sm text-muted-foreground">
						{storage.backend === 's3'
							? m.admin_storage_data_dir_s3()
							: m.admin_storage_data_dir_local()}
					</span>
				</dd>
			</dl>
		</section>

		{#if storage.backend === 's3' && storage.s3}
			<section aria-labelledby="s3-settings-title" class="flex flex-col gap-3">
				<div>
					<h3 id="s3-settings-title" class="text-lg font-semibold">
						{m.admin_storage_s3_title()}
					</h3>
					<p class="text-sm text-muted-foreground">{m.admin_storage_s3_note()}</p>
				</div>
				<dl
					class="grid grid-cols-1 gap-x-6 gap-y-2 rounded-lg border border-border p-4 sm:grid-cols-[auto_1fr]"
				>
					<dt class="text-muted-foreground">{m.field_s3_endpoint()}</dt>
					<dd class="min-w-0 font-mono text-sm break-all">{storage.s3.endpoint}</dd>
					<dt class="text-muted-foreground">{m.admin_storage_region_label()}</dt>
					<dd class="font-mono text-sm">{storage.s3.region}</dd>
					<dt class="text-muted-foreground">{m.field_s3_bucket()}</dt>
					<dd class="font-mono text-sm break-all">{storage.s3.bucket}</dd>
					<dt class="text-muted-foreground">{m.admin_storage_prefix_label()}</dt>
					{#if storage.s3.prefix}
						<dd class="font-mono text-sm break-all">{storage.s3.prefix}</dd>
					{:else}
						<dd class="text-sm">{m.admin_storage_prefix_root()}</dd>
					{/if}
					<dt class="text-muted-foreground">{m.field_s3_path_style()}</dt>
					<dd class="font-semibold">
						{storage.s3.pathStyle ? m.admin_storage_on() : m.admin_storage_off()}
					</dd>
				</dl>
			</section>

			<section aria-labelledby="s3-keys-title" class="flex flex-col gap-3">
				<h3 id="s3-keys-title" class="text-lg font-semibold">{m.admin_keys_title()}</h3>
				<dl
					class="grid grid-cols-1 gap-x-6 gap-y-2 rounded-lg border border-border p-4 sm:grid-cols-[auto_1fr]"
				>
					<dt class="text-muted-foreground">{m.field_s3_access_key()}</dt>
					<dd class="font-semibold">
						{KEY_LABELS[keyState(storage, 'accessKey')]()}
					</dd>
					<dt class="text-muted-foreground">{m.field_s3_secret_key()}</dt>
					<dd class="font-semibold">
						{KEY_LABELS[keyState(storage, 'secretKey')]()}
					</dd>
				</dl>

				{#if !canEnterKeys(storage)}
					<p class="flex items-start gap-2 text-sm text-muted-foreground">
						<InfoIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
						{m.admin_keys_locked_hint()}
					</p>
				{:else if editing}
					<div class="grid gap-4 sm:grid-cols-2">
						<Field
							id="admin-s3-access-key"
							label={m.field_s3_access_key()}
							bind:value={draft.accessKey}
							error={fieldErrors.accessKey
								? fieldMessage('accessKey', fieldErrors.accessKey)
								: null}
							autocomplete="off"
							autocapitalize="none"
							spellcheck={false}
							oninput={() => edit('accessKey')}
						/>
						<Field
							id="admin-s3-secret-key"
							label={m.field_s3_secret_key()}
							bind:value={draft.secretKey}
							error={fieldErrors.secretKey
								? fieldMessage('secretKey', fieldErrors.secretKey)
								: null}
							password
							autocomplete="off"
							oninput={() => edit('secretKey')}
						/>
					</div>
					<p class="text-sm text-muted-foreground">{m.admin_keys_both()}</p>
					{#if draft.open && storage.s3.accessKeySet && storage.s3.secretKeySet}
						<div>
							<Button variant="ghost" size="sm" onclick={discard}>
								{m.admin_keys_keep()}
							</Button>
						</div>
					{/if}
				{:else}
					<div>
						<Button variant="secondary" onclick={() => (draft.open = true)}>
							{m.admin_keys_replace()}
						</Button>
					</div>
				{/if}

				{#if note}
					<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
						<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
						<span>{note}</span>
					</p>
				{/if}
				{#if keysFindings.length > 0 && hasProblem(keysFindings)}
					<CheckupList
						findings={keysFindings}
						sort={false}
						label={m.admin_keys_result()}
					/>
				{/if}
			</section>
		{/if}

		<!-- 1.12.0: the encryption of the files; its code and texts come once the page is drawn (see Deferred). -->
		{#if storage.encryption}
			<Deferred
				load={() => import('#lib/components/storage/crypt/CryptSection.svelte')}
				props={{
					storage,
					onchanged: () => {
						void refresh();
						void runCheckup();
					}
				}}
			/>
		{/if}

		<MoveSection
			{storage}
			onchanged={() => {
				void refresh();
				void runCheckup();
			}}
		/>

		<MountsSection
			mounts={storage.mounts}
			folders={storage.availableMounts}
			{users}
			{usersFailed}
			bind:pending={mountsPending}
			errors={mountErrors}
		/>

		<!-- Quotas are set from v0.6: until an account has one, the switch does nothing, so it is not shown. -->
		{#if hasQuotaUsers}
			<section aria-labelledby="home-settings-title" class="flex flex-col gap-3">
				<h3 id="home-settings-title" class="text-lg font-semibold">
					{m.admin_settings_title()}
				</h3>
				{#if settings}
					<div class="flex items-start gap-3 rounded-lg border border-border p-4">
						<Switch
							bind:checked={settingsDraft.homeDiskForQuotaUsers}
							disabled={pending.saving}
							aria-labelledby="home-disk-label"
							aria-describedby="home-disk-hint"
						/>
						<div class="min-w-0">
							<p id="home-disk-label" class="font-semibold">
								{m.admin_settings_home_disk()}
							</p>
							<p id="home-disk-hint" class="text-sm text-muted-foreground">
								{m.admin_settings_home_disk_hint()}
							</p>
						</div>
					</div>
				{:else if settingsFailed}
					<div
						class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3"
					>
						<p role="alert" class="flex-1">{m.admin_settings_error()}</p>
						<Button variant="secondary" size="sm" onclick={loadSettings}>
							{m.action_retry()}
						</Button>
					</div>
				{:else}
					<Skeleton class="h-16 w-full" />
				{/if}
			</section>
		{/if}

		<div class="flex gap-3 rounded-lg bg-primary-soft p-4 text-sm">
			<InfoIcon class="mt-0.5 size-4 shrink-0 text-primary-ink" aria-hidden="true" />
			<p>{m.admin_storage_note()}</p>
		</div>

		<CheckupPanel
			headingId="admin-checkup-title"
			title={m.admin_checkup_title()}
			intro={m.admin_checkup_intro()}
			status={checkup.status}
			findings={checkup.findings}
			checkedAt={checkup.checkedAt}
			onrun={runCheckup}
		/>

		<VaultResetDialog
			bind:open={resetOpen}
			vault={storage.vault}
			backend={storage.backend}
			{users}
			encrypted={storage.encryption != null && storage.encryption.state !== 'off'}
			onreset={resetVault}
		/>
	{/if}
</section>

<SaveBar />

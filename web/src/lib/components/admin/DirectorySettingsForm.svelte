<script lang="ts">
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import CircleXIcon from '@lucide/svelte/icons/circle-x';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import {
		api,
		ApiError,
		type AddonId,
		type LdapTestReport,
		type SsoTestReport,
		type FieldErrors
	} from '#lib/api/index.ts';
	import { textOf } from '#lib/addons/text.ts';
	import type { SettingsChange, SettingsRefusal } from '#lib/addons/model.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { cn } from '#lib/utils.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import ChangedNote from '#lib/components/admin/ChangedNote.svelte';
	import DirectorySyncPanel from '#lib/components/admin/DirectorySyncPanel.svelte';
	import {
		bodyOf,
		changed,
		draftOf,
		fieldsOf,
		openSSO,
		readSettings,
		secretKept,
		secretKey,
		secretMoved,
		secretOf,
		validate,
		type DirectoryAddonId,
		type Draft
	} from '#lib/directory/settings.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		bareField,
		CHANGED_BORDER,
		plainField,
		secretField,
		type ChangedField
	} from '#lib/forms/changed-fields.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * 1.13.0: three sibling cards on the page of the component, "Settings",
	 * "Test" and (the directory only) "Synchronization", with their anchors.
	 *
	 * The settings of the directory (`ldap`) and of single sign-on (`sso`),
	 * under their card on Administration > Components (#306). One form for
	 * both, drawn from the list of fields of #lib/directory/settings.ts. It
	 * loads the settings itself but does not save them: what differs from
	 * what is stored goes up to the page (`onchange`) as a pending change,
	 * sent by the page's "Save" bar. A secret is never shown again: "saved",
	 * and "Replace". "Test" tries the draft (nothing is saved by it); "Sync
	 * now" and "Apply anyway" are actions, not settings (DirectorySyncPanel).
	 */
	let {
		addonId,
		onchange = () => {},
		refusal = null,
		generation = 0,
		disabled = false,
		directoryGate = false
	}: {
		addonId: AddonId;
		onchange?: (change: SettingsChange | null) => void;
		refusal?: SettingsRefusal | null;
		generation?: number;
		disabled?: boolean;
		directoryGate?: boolean;
	} = $props();

	const id = $derived(addonId as DirectoryAddonId);
	const fields = $derived(fieldsOf(id));
	const secret = $derived(secretKey(id));

	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let saved = $state.raw<Record<string, unknown> | null>(null);
	let draft = $state<Draft>({});
	let errors = $state<Record<string, string>>({});
	let note = $state<string | null>(null);
	let replacing = $state(false);
	let testing = $state(false);
	let result = $state.raw<LdapTestReport | SsoTestReport | 'error' | null>(null);

	async function expired() {
		session.expire();
		await goto(resolve('/login'));
	}

	async function load() {
		if (saved === null) status = 'loading';
		try {
			const answer = await api.addonSettings(addonId);
			// A secret is never in the settings: the status says whether one is saved.
			const secretSet =
				id === 'ldap'
					? { bindPasswordSet: (await api.directory.ldapStatus()).passwordSet }
					: { clientSecretSet: (await api.directory.ssoStatus()).secretSet };
			if (saved !== null) {
				errors = {};
				note = null;
			}
			saved = readSettings(id, { ...answer.settings, ...secretSet });
			draft = draftOf(id, saved);
			replacing = false;
			result = null;
			status = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else if (saved === null) status = 'error';
		}
	}
	$effect(() => {
		void generation;
		untrack(() => void load());
	});

	const dirty = $derived(saved !== null && changed(id, draft, saved));

	/*
	 * The fields that differ from what is stored, by key, with what they held
	 * before. A secret (the directory's password, the SSO secret) has no
	 * `before`: "Modified" alone; so has a certificate, too long to show.
	 */
	const changes = $derived.by((): Record<string, ChangedField> => {
		if (saved === null) return {};
		const first = draftOf(id, saved);
		const found: Record<string, ChangedField> = {};
		for (const field of fields) {
			const now = draft[field.key];
			const was = first[field.key];
			if (field.kind === 'secret') {
				if (now !== '') found[field.key] = secretField(field.label());
			} else if (field.kind === 'bool') {
				if (now !== was)
					found[field.key] = plainField(
						field.label(),
						was === true ? m.admin_storage_on() : m.admin_storage_off()
					);
			} else if (String(now).trim() !== String(was).trim()) {
				const before = String(was);
				if (field.kind === 'pem') found[field.key] = bareField(field.label());
				else if (field.kind === 'select')
					found[field.key] = plainField(
						field.label(),
						field.options?.find((o) => o.value === before)?.label() ?? before
					);
				else if (field.kind === 'lines')
					found[field.key] = plainField(
						field.label(),
						before
							.split('\n')
							.map((line) => line.trim())
							.filter((line) => line !== '')
							.join(', ')
					);
				else found[field.key] = plainField(field.label(), before);
			}
		}
		return found;
	});
	const changedFields = $derived(Object.values(changes));
	const marked = (key: string) => (changes[key] ? CHANGED_BORDER : undefined);

	$effect(() => {
		if (saved === null) return;
		const current = changed(id, draft, saved)
			? (() => {
					const found = validate(id, draft, saved, directoryGate);
					const typed = secretOf(id, draft);
					return {
						body: Object.keys(found).length > 0 ? null : { ...bodyOf(id, draft) },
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
			if (id === 'ldap') await api.directory.setLdapPassword(secret);
			else await api.directory.setSsoSecret(secret);
		} catch (error) {
			if (
				error instanceof ApiError &&
				(error.code === 'addon_ldap_password_invalid' ||
					error.code === 'addon_sso_secret_invalid' ||
					error.code === 'addon_sso_not_configured')
			)
				throw new ApiError(422, 'validation', 'The secret is not valid', {
					fields: { [secretKey(id)]: error.code }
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
	}

	const kept = $derived(saved !== null && secretKept(id, draft, saved));
	const moved = $derived(
		saved !== null && saved[`${secret}Set`] === true && secretMoved(id, draft, saved)
	);
	const showSecretInput = $derived(!kept || replacing);

	async function test() {
		if (saved === null) return;
		const found = validate(id, draft, saved, directoryGate);
		if (Object.keys(found).length > 0) {
			errors = found;
			return;
		}
		testing = true;
		result = null;
		try {
			const body = bodyOf(id, draft);
			result =
				id === 'ldap'
					? await api.directory.testLdap(body, secretOf(id, draft) || undefined)
					: await api.directory.testSso(body, secretOf(id, draft) || undefined);
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else result = 'error';
		} finally {
			testing = false;
		}
	}

	const stepText = (step: string) => textOf(`addon_${id}_step_${step}`, step);
	const certificateText = (c: { issuer: string; names: string[]; date: string }) =>
		m.addon_directory_test_certificate({
			issuer: c.issuer,
			names: c.names.join(', '),
			date: formatExactDate(new Date(c.date), getLocale())
		});
	const isLdap = (r: LdapTestReport | SsoTestReport): r is LdapTestReport => 'usersFound' in r;
	const visible = (field: (typeof fields)[number]) => !field.when || field.when(draft);

	const area =
		'w-full rounded-md border border-input bg-background px-3 py-2 font-mono text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60';
</script>

<section
	id="reglages"
	class="flex scroll-mt-4 flex-col gap-4 rounded-lg border border-border bg-card p-4 md:p-6"
	aria-labelledby="directory-settings-title-{id}"
	data-settings={id}
>
	<h3 id="directory-settings-title-{id}" class="text-lg font-semibold">
		{m.addon_page_section_settings()}
	</h3>

	{#if status === 'loading'}
		<Skeleton class="h-40 w-full" aria-busy="true" />
	{:else if status === 'error'}
		<div class="flex flex-wrap items-center gap-3">
			<p role="alert" class="flex-1">
				{id === 'ldap'
					? m.addon_ldap_settings_load_error()
					: m.addon_sso_settings_load_error()}
			</p>
			<Button variant="secondary" size="sm" onclick={load}>{m.action_retry()}</Button>
		</div>
	{:else}
		<form class="flex flex-col gap-4" novalidate onsubmit={(event) => event.preventDefault()}>
			{#if id === 'sso'}
				<p class="text-sm text-muted-foreground" data-sso-closed>
					{m.addon_sso_closed_note()}
				</p>
			{/if}
			<fieldset {disabled} class="contents">
				{#each fields as field (field.key)}
					{const fid = $derived(`directory-${id}-${field.key}`)}
					{#if !visible(field)}
						<!-- LDAP only -->
					{:else if field.kind === 'select'}
						<div class="flex flex-col gap-1.5">
							<label for={fid} class="text-base font-semibold">{field.label()}</label>
							<select
								id={fid}
								class={cn(area, 'max-w-72 font-sans', marked(field.key))}
								bind:value={draft[field.key] as string}
								onchange={() => edit(field.key)}
							>
								{#each field.options ?? [] as option (option.value)}
									<option value={option.value}>{option.label()}</option>
								{/each}
							</select>
							{#if errors[field.key]}
								<p role="alert" class="text-sm text-destructive">
									{problem(errors[field.key])}
								</p>
							{/if}
							<ChangedNote field={changes[field.key]} name={field.key} />
						</div>
					{:else if field.kind === 'secret'}
						<div class="flex flex-col gap-1.5" data-secret={field.key}>
							{#if showSecretInput}
								<Field
									id={fid}
									label={field.label()}
									bind:value={draft[field.key] as string}
									password
									autocomplete="off"
									error={problem(errors[field.key])}
									inputClass={marked(field.key)}
									oninput={() => edit(field.key)}
								/>
								<ChangedNote field={changes[field.key]} name={field.key} />
								{#if moved}
									<p class="text-sm text-muted-foreground">
										{m.addon_directory_secret_moved()}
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
												draft[field.key] = '';
											}}
										>
											{m.addon_directory_secret_keep()}
										</Button>
									</div>
								{/if}
							{:else}
								<p class="text-base font-semibold">{field.label()}</p>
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
								</div>
							{/if}
						</div>
					{:else if field.kind === 'bool'}
						<div class="flex flex-col gap-1">
							<div class="flex items-center gap-3">
								<Switch
									bind:checked={draft[field.key] as boolean}
									aria-labelledby="{fid}-label"
									onCheckedChange={() => edit(field.key)}
								/>
								<span id="{fid}-label">{field.label()}</span>
							</div>
							{#if field.hint}<p class="text-sm text-muted-foreground">
									{field.hint()}
								</p>{/if}
							<ChangedNote field={changes[field.key]} name={field.key} />
						</div>
					{:else if field.kind === 'lines' || field.kind === 'pem'}
						<div class="flex flex-col gap-1.5">
							<label for={fid} class="text-base font-semibold">{field.label()}</label>
							{#if field.hint}
								<p id="{fid}-hint" class="text-sm text-muted-foreground">
									{field.hint()}
								</p>
							{/if}
							<textarea
								id={fid}
								class={cn(area, marked(field.key))}
								rows={field.kind === 'pem' ? 4 : 3}
								spellcheck="false"
								autocomplete="off"
								aria-describedby={field.hint ? `${fid}-hint` : undefined}
								aria-invalid={errors[field.key] ? 'true' : undefined}
								bind:value={draft[field.key] as string}
								oninput={() => edit(field.key)}></textarea>
							{#if errors[field.key]}
								<p role="alert" class="text-sm text-destructive">
									{problem(errors[field.key])}
								</p>
							{/if}
							<ChangedNote field={changes[field.key]} name={field.key} />
						</div>
					{:else}
						<div class="flex flex-col gap-1.5">
							<Field
								id={fid}
								label={field.label()}
								hint={field.hint?.()}
								bind:value={draft[field.key] as string}
								error={problem(errors[field.key])}
								inputmode={field.kind === 'number' ? 'numeric' : undefined}
								autocomplete="off"
								spellcheck={false}
								class={field.kind === 'number' ? 'max-w-48' : undefined}
								inputClass={marked(field.key)}
								oninput={() => edit(field.key)}
							/>
							<ChangedNote field={changes[field.key]} name={field.key} />
						</div>
					{/if}
				{/each}
				{#if id === 'sso' && directoryGate && openSSO(draft)}
					<!-- Entra ID added: its sync is the gate, the SSO lets nobody else in. -->
					<p class="text-sm text-muted-foreground" data-entra-gate>
						{m.addon_sso_settings_entra_gate()}
					</p>
				{/if}
			</fieldset>

			{#if note}
				<p role="alert" class="text-sm text-destructive">{note}</p>
			{/if}
		</form>
	{/if}
</section>

{#if status === 'ready'}
	<section
		id="test"
		class="flex scroll-mt-4 flex-col gap-3 rounded-lg border border-border bg-card p-4 md:p-6"
		aria-labelledby="directory-test-title-{id}"
		data-test={id}
	>
		<h3 id="directory-test-title-{id}" class="text-lg font-semibold">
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
					{m.addon_directory_test_error()}
				</p>
			{:else if result}
				<div class="flex flex-col gap-2 rounded-md bg-secondary/60 p-3 text-sm">
					<p class="flex items-center gap-2 font-semibold">
						{#if result.ok}
							<CircleCheckIcon class="size-4 text-success" aria-hidden="true" />
							{m.addon_directory_test_ok()}
						{:else}
							<CircleXIcon class="size-4 text-destructive" aria-hidden="true" />
							{m.addon_directory_test_failed()}
						{/if}
					</p>
					{#if isLdap(result)}
						{#if !result.ok && result.key}
							<p>
								{textOf(`${result.key}`, result.key)}
								{#if result.step}<span class="text-muted-foreground">
										({stepText(result.step)})
									</span>{/if}
							</p>
						{/if}
						{#if result.ok}
							<p>{m.addon_directory_test_users({ count: result.usersFound })}</p>
						{/if}
						{#if result.certificate}
							<p>
								{certificateText({
									issuer: result.certificate.issuer,
									names: result.certificate.names,
									date: result.certificate.notAfter
								})}
							</p>
						{/if}
						{#if result.lockoutWarning}
							<p class="flex items-start gap-2 text-warning">
								<TriangleAlertIcon
									class="mt-0.5 size-4 shrink-0"
									aria-hidden="true"
								/>
								<span>
									{m.addon_ldap_test_warn_lockout({
										count: result.lockoutThreshold
									})}
								</span>
							</p>
						{/if}
						{#if result.caExpired}
							<p class="flex items-start gap-2 text-warning">
								<TriangleAlertIcon
									class="mt-0.5 size-4 shrink-0"
									aria-hidden="true"
								/>
								<span>{m.addon_ldap_test_ca_expired()}</span>
							</p>
						{/if}
					{:else}
						{#if result.problems.length > 0}
							<ul class="flex flex-col gap-0.5" data-sso-problems>
								{#each result.problems as key (key)}
									<li class="flex items-start gap-2">
										<CircleXIcon
											class="mt-0.5 size-4 shrink-0 text-destructive"
											aria-hidden="true"
										/>
										<span>{textOf(key, key)}</span>
									</li>
								{/each}
							</ul>
						{/if}
						{#if result.warnings.length > 0}
							<ul class="flex flex-col gap-0.5" data-sso-warnings>
								{#each result.warnings as key (key)}
									<li class="flex items-start gap-2 text-warning">
										<TriangleAlertIcon
											class="mt-0.5 size-4 shrink-0"
											aria-hidden="true"
										/>
										<span>{textOf(key, key)}</span>
									</li>
								{/each}
							</ul>
						{/if}
						{#if result.certificate}
							<p>
								{certificateText({
									issuer: result.certificate.issuer,
									names: result.certificate.names ?? [],
									date: result.certificate.notAfter
								})}
							</p>
						{/if}
					{/if}
				</div>
			{/if}
		</div>
	</section>

	{#if id === 'ldap'}
		<DirectorySyncPanel {dirty} />
	{/if}
{/if}

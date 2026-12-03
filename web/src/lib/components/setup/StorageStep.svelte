<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import CloudIcon from '@lucide/svelte/icons/cloud';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import FolderOpenIcon from '@lucide/svelte/icons/folder-open';
	import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
	import InfoIcon from '@lucide/svelte/icons/info';
	import LayersIcon from '@lucide/svelte/icons/layers';
	import ServerIcon from '@lucide/svelte/icons/server';
	import { ApiError } from '#lib/api/index.ts';
	import type {
		CheckFinding,
		Mount,
		TestStorageRequest,
		TestStorageResponse
	} from '#lib/api/types.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import RadioCard from '#lib/components/auth/RadioCard.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import CheckupList from '#lib/components/storage/CheckupList.svelte';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import { hasProblem } from '#lib/storage/checkup.ts';
	import { PROBLEM_TEXT, PROBLEM_TODO } from '#lib/storage/mounts.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		mountsFolder,
		setMountReadOnly,
		toggleMount,
		usesManaged,
		usesMounts,
		usesS3,
		checkStep,
		type SetupForm
	} from '#lib/setup/model.ts';

	/* Step 3: where the files live. Cards first, then what the choice needs. */
	let {
		form,
		mountList,
		loadMounts,
		testStorage,
		errorFor,
		touch,
		edit
	}: {
		form: SetupForm;
		mountList: { status: 'idle' | 'loading' | 'ready' | 'error'; items: Mount[] };
		loadMounts: () => void;
		/** The API call, with the setup code already added by the page. */
		testStorage: (request: TestStorageRequest) => Promise<TestStorageResponse>;
		errorFor: (field: string) => string | null;
		touch: (field: string) => void;
		edit: (field: string) => void;
	} = $props();

	let testing = $state(false);
	/** What the last test found: one line per step, or why it could not run. */
	let testResult = $state<{ findings: CheckFinding[]; failed: string } | null>(null);

	$effect(() => {
		if (usesMounts(form) && mountList.status === 'idle') loadMounts();
	});

	const S3_FIELDS = ['endpoint', 'bucket', 'accessKey', 'secretKey'] as const;

	function s3Edit(field: string) {
		edit(field);
		testResult = null;
	}

	async function testConnection() {
		const missing = S3_FIELDS.filter((key) => !form.s3[key].trim());
		const invalid = Object.keys(checkStep('storage', form)).filter((field) =>
			field.startsWith('storage.s3.')
		);
		if (missing.length > 0 || invalid.length > 0) {
			for (const key of missing) touch(`storage.s3.${key}`);
			for (const field of invalid) touch(field);
			return;
		}
		testing = true;
		testResult = null;
		try {
			const result: TestStorageResponse = await testStorage({ s3: { ...form.s3 } });
			testResult = { findings: result.findings, failed: '' };
		} catch (error) {
			testResult = {
				findings: [],
				failed:
					error instanceof ApiError && error.code === 'network'
						? m.err_network()
						: error instanceof ApiError && error.code === 'validation'
							? m.setup_s3_test_fields()
							: m.err_generic()
			};
		} finally {
			testing = false;
		}
	}

	const mountsError = $derived(errorFor('storage.mounts'));
	const backendError = $derived(errorFor('storage.backend'));
</script>

<h2 id="step-title" tabindex="-1" class="text-xl font-bold outline-none">
	{m.setup_storage_title()}
</h2>
<p class="mt-1 text-muted-foreground">{m.setup_storage_intro()}</p>

<div role="radiogroup" aria-labelledby="step-title" class="mt-5 grid gap-3">
	<RadioCard
		name="mode"
		value="managed"
		bind:group={form.mode}
		icon={HardDriveIcon}
		title={m.setup_mode_managed_title()}
		description={m.setup_mode_managed_text()}
		badge={m.setup_recommended()}
	/>
	<RadioCard
		name="mode"
		value="mounted"
		bind:group={form.mode}
		icon={FolderOpenIcon}
		title={m.setup_mode_mounted_title()}
		description={m.setup_mode_mounted_text()}
	/>
	<RadioCard
		name="mode"
		value="both"
		bind:group={form.mode}
		icon={LayersIcon}
		title={m.setup_mode_both_title()}
		description={m.setup_mode_both_text()}
	/>
</div>

{#if usesManaged(form)}
	<section class="mt-6" aria-labelledby="backend-title">
		<h3 id="backend-title" class="mb-2 text-lg font-semibold">{m.setup_backend_title()}</h3>
		<div
			role="radiogroup"
			aria-labelledby="backend-title"
			aria-describedby={backendError ? 'backend-error' : undefined}
			class="grid gap-3 sm:grid-cols-2"
		>
			<RadioCard
				name="backend"
				value="local"
				bind:group={form.backend}
				icon={ServerIcon}
				title={m.setup_backend_local_title()}
				description={m.setup_backend_local_text()}
			/>
			<RadioCard
				name="backend"
				value="s3"
				bind:group={form.backend}
				icon={CloudIcon}
				title={m.setup_backend_s3_title()}
				description={m.setup_backend_s3_text()}
			/>
		</div>
		{#if backendError}
			<p id="backend-error" class="mt-1.5 flex items-start gap-1.5 text-sm text-destructive">
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{backendError}</span>
			</p>
		{/if}

		{#if usesS3(form)}
			<div class="mt-4 grid gap-4 sm:grid-cols-2">
				<Field
					class="sm:col-span-2"
					id="s3-endpoint"
					label={m.field_s3_endpoint()}
					bind:value={form.s3.endpoint}
					error={errorFor('storage.s3.endpoint')}
					placeholder="https://s3.example.org"
					autocomplete="off"
					autocapitalize="none"
					spellcheck={false}
					onblur={() => touch('storage.s3.endpoint')}
					oninput={() => s3Edit('storage.s3.endpoint')}
				/>
				<Field
					id="s3-region"
					label={m.field_s3_region()}
					bind:value={form.s3.region}
					placeholder="us-east-1"
					autocomplete="off"
					autocapitalize="none"
					spellcheck={false}
					oninput={() => (testResult = null)}
				/>
				<Field
					id="s3-prefix"
					label={m.field_s3_prefix()}
					hint={m.field_s3_prefix_hint()}
					bind:value={form.s3.prefix}
					error={errorFor('storage.s3.prefix')}
					placeholder="orrby/"
					autocomplete="off"
					autocapitalize="none"
					spellcheck={false}
					onblur={() => touch('storage.s3.prefix')}
					oninput={() => {
						touch('storage.s3.prefix');
						s3Edit('storage.s3.prefix');
					}}
				/>
				<Field
					id="s3-bucket"
					label={m.field_s3_bucket()}
					bind:value={form.s3.bucket}
					error={errorFor('storage.s3.bucket')}
					autocomplete="off"
					autocapitalize="none"
					spellcheck={false}
					onblur={() => touch('storage.s3.bucket')}
					oninput={() => {
						touch('storage.s3.bucket');
						s3Edit('storage.s3.bucket');
					}}
				/>
				<Field
					id="s3-access-key"
					label={m.field_s3_access_key()}
					bind:value={form.s3.accessKey}
					error={errorFor('storage.s3.accessKey')}
					autocomplete="off"
					autocapitalize="none"
					spellcheck={false}
					onblur={() => touch('storage.s3.accessKey')}
					oninput={() => s3Edit('storage.s3.accessKey')}
				/>
				<Field
					id="s3-secret-key"
					label={m.field_s3_secret_key()}
					bind:value={form.s3.secretKey}
					error={errorFor('storage.s3.secretKey')}
					password
					autocomplete="off"
					onblur={() => touch('storage.s3.secretKey')}
					oninput={() => s3Edit('storage.s3.secretKey')}
				/>
				<div class="flex items-center gap-3 sm:col-span-2">
					<Switch
						bind:checked={form.s3.pathStyle}
						aria-labelledby="s3-path-style-label"
						aria-describedby="s3-path-style-hint"
						onCheckedChange={() => (testResult = null)}
					/>
					<div class="min-w-0">
						<p id="s3-path-style-label" class="font-semibold">
							{m.field_s3_path_style()}
						</p>
						<p id="s3-path-style-hint" class="text-sm text-muted-foreground">
							{m.field_s3_path_style_hint()}
						</p>
					</div>
				</div>
				<div class="flex flex-col gap-2 sm:col-span-2 sm:flex-row sm:items-center">
					<Button
						variant="secondary"
						onclick={testConnection}
						loading={testing}
						class="sm:shrink-0"
					>
						{m.setup_s3_test()}
					</Button>
				</div>
				<div class="sm:col-span-2" aria-live="polite">
					{#if testResult}
						<h4 class="mb-2 font-semibold">{m.setup_s3_test_title()}</h4>
						{#if testResult.failed}
							<p class="flex items-start gap-1.5 font-semibold text-destructive">
								<CircleAlertIcon
									class="mt-0.5 size-4 shrink-0"
									aria-hidden="true"
								/>
								<span>{m.setup_s3_test_failed()} {testResult.failed}</span>
							</p>
						{:else}
							<p
								class={[
									'mb-2 flex items-center gap-1.5 font-semibold',
									hasProblem(testResult.findings)
										? 'text-destructive'
										: 'text-success'
								]}
							>
								{#if hasProblem(testResult.findings)}
									<CircleAlertIcon class="size-4 shrink-0" aria-hidden="true" />
									{m.setup_s3_test_failed()}
								{:else}
									<CircleCheckIcon class="size-4 shrink-0" aria-hidden="true" />
									{m.setup_s3_test_ok()}
								{/if}
							</p>
							<CheckupList
								findings={testResult.findings}
								sort={false}
								label={m.setup_s3_test_title()}
							/>
						{/if}
					{/if}
				</div>
			</div>
		{/if}
	</section>
{/if}

{#if usesMounts(form)}
	<section class="mt-6" aria-labelledby="mounts-title">
		<h3 id="mounts-title" class="text-lg font-semibold">{m.setup_mounts_title()}</h3>
		<p class="mb-2 text-sm text-muted-foreground">
			{m.setup_mounts_intro({
				folder: mountsFolder(mountList.items.map((mount) => mount.path))
			})}
		</p>

		{#if mountList.status === 'idle' || mountList.status === 'loading'}
			<div class="flex flex-col gap-2" aria-busy="true">
				<Skeleton class="h-14 w-full" />
				<Skeleton class="h-14 w-full" />
			</div>
		{:else if mountList.status === 'error'}
			<div
				class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3"
			>
				<p class="flex-1">{m.setup_mounts_error()}</p>
				<Button variant="secondary" size="sm" onclick={loadMounts}>
					{m.action_retry()}
				</Button>
			</div>
		{:else if mountList.items.length === 0}
			<div class="rounded-lg border border-dashed border-border-strong p-4">
				<p class="font-semibold">{m.setup_mounts_empty_title()}</p>
				<p class="mt-1 text-sm text-muted-foreground">{m.setup_mounts_empty_hint()}</p>
			</div>
		{:else}
			<ul
				class="divide-y divide-border overflow-hidden rounded-lg border border-border-strong"
				aria-describedby={mountsError ? 'mounts-error' : undefined}
			>
				{#each mountList.items as mount (mount.path)}
					{@const choice = form.mounts.find((item) => item.path === mount.path)}
					{@const blocked = mount.problem !== undefined}
					<li class="flex flex-wrap items-center gap-x-4 gap-y-2 px-3 py-2">
						<label
							class={[
								'flex min-h-11 min-w-0 flex-1 basis-56 items-center gap-3',
								blocked ? 'cursor-not-allowed' : 'cursor-pointer'
							]}
						>
							<input
								type="checkbox"
								class="size-5 shrink-0 cursor-pointer accent-primary disabled:cursor-not-allowed"
								checked={choice !== undefined}
								disabled={blocked}
								onchange={(event) => {
									form.mounts = toggleMount(
										form.mounts,
										mount.path,
										event.currentTarget.checked
									);
									edit('storage.mounts');
									touch('storage.mounts');
								}}
							/>
							<FolderIcon
								class="size-5 shrink-0 text-primary-ink"
								aria-hidden="true"
							/>
							<span class="min-w-0">
								<span class="block truncate font-semibold">{mount.name}</span>
								<span
									class="block truncate font-mono text-sm text-muted-foreground"
								>
									{mount.path}
								</span>
								{#if mount.problem}
									<span
										class="mt-0.5 flex items-start gap-1.5 text-sm text-destructive"
									>
										<CircleAlertIcon
											class="mt-0.5 size-4 shrink-0"
											aria-hidden="true"
										/>
										<span>
											<span class="sr-only">
												{m.setup_mounts_blocked()} :
											</span>
											{PROBLEM_TEXT[mount.problem]()}
										</span>
									</span>
									<span class="block text-sm text-muted-foreground">
										{PROBLEM_TODO[mount.problem]()}
									</span>
								{:else if mount.readOnlyFs}
									<span class="mt-0.5 block text-sm text-muted-foreground">
										{m.setup_mounts_read_only_fs()}
									</span>
								{/if}
							</span>
						</label>
						<div class="flex items-center gap-2">
							<Switch
								checked={mount.readOnlyFs ? true : (choice?.readOnly ?? true)}
								disabled={choice === undefined || mount.readOnlyFs}
								aria-label={m.setup_read_only_for({ name: mount.name })}
								onCheckedChange={(value) =>
									(form.mounts = setMountReadOnly(
										form.mounts,
										mount.path,
										value
									))}
							/>
							<span class={choice ? '' : 'text-muted-foreground'}>
								{m.setup_read_only()}
							</span>
						</div>
					</li>
				{/each}
			</ul>
		{/if}
		<aside
			aria-labelledby="mounts-loses-title"
			class="mt-4 rounded-lg border border-border-strong bg-secondary p-4 text-sm"
		>
			<h4 id="mounts-loses-title" class="font-semibold">{m.setup_mounts_loses_title()}</h4>
			<ul class="mt-1.5 list-disc ps-5">
				<li>{m.setup_mounts_loses_time()}</li>
				<li>{m.setup_mounts_loses_s3()}</li>
			</ul>
			<p class="mt-2 text-muted-foreground">{m.setup_mounts_keeps()}</p>
		</aside>
		{#if mountsError}
			<p id="mounts-error" class="mt-1.5 flex items-start gap-1.5 text-sm text-destructive">
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{mountsError}</span>
			</p>
		{/if}
	</section>
{/if}

<div class="mt-6 flex gap-3 rounded-lg bg-primary-soft p-4 text-sm">
	<InfoIcon class="mt-0.5 size-4 shrink-0 text-primary-ink" aria-hidden="true" />
	<div class="flex flex-col gap-1">
		<p>
			{form.mode === 'managed'
				? m.setup_note_managed()
				: form.mode === 'mounted'
					? m.setup_note_mounted()
					: m.setup_note_both()}
		</p>
		<p class="text-muted-foreground">{m.setup_note_later()}</p>
	</div>
</div>

<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import type { CheckFinding } from '#lib/api/types.ts';
	import CheckupPanel from '#lib/components/storage/CheckupPanel.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import CheckupList from '#lib/components/storage/CheckupList.svelte';
	import {
		hasProblem,
		isMountFinding,
		mountAttention,
		mountFindingGroups,
		statusLabel,
		worstStatus
	} from '#lib/storage/checkup.ts';
	import { cn } from '#lib/utils.ts';
	import type { CreateBlock } from '#lib/setup/block.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { usesManaged, usesMounts, usesS3, type SetupForm } from '#lib/setup/model.ts';

	/* Step 4: what will be created, with a shortcut back to each part. */
	let {
		form,
		goTo,
		error,
		findings = [],
		checkup,
		block = 'none',
		runCheckup
	}: {
		form: SetupForm;
		goTo: (index: number) => void;
		error: string | null;
		/** What the server's S3 test found when it refused the setup. */
		findings?: CheckFinding[];
		/** Whether S3 stops "Create my space", and why. */
		block?: CreateBlock;
		/** The checkup of the chosen storage, run by the page. */
		checkup: {
			status: 'idle' | 'loading' | 'ready' | 'error';
			findings: CheckFinding[];
			checkedAt: string;
		};
		runCheckup: () => void;
	} = $props();

	const MODES = {
		managed: m.setup_mode_managed_title,
		mounted: m.setup_mode_mounted_title,
		both: m.setup_mode_both_title
	};

	/* The bilan of each chosen folder, and the rest of the bilan for the panel. */
	const folderGroups = $derived(
		mountFindingGroups(
			checkup.findings,
			form.mounts.map((mount) => mount.path)
		)
	);
	const otherFindings = $derived(checkup.findings.filter((finding) => !isMountFinding(finding)));
	const folderChecked = $derived(checkup.status === 'ready');

	const STATUS_BADGE = {
		ok: 'bg-success-soft text-success',
		warning: 'bg-warning-soft text-warning',
		problem: 'bg-destructive-soft text-destructive',
		unchecked: 'bg-accent text-muted-foreground'
	};

	const sections = $derived([
		{ index: 0, title: m.setup_step_account() },
		{ index: 1, title: m.setup_step_audience() },
		{ index: 2, title: m.setup_step_storage() }
	]);
</script>

<h2 id="step-title" tabindex="-1" class="text-xl font-bold outline-none">
	{m.setup_summary_title()}
</h2>
<p class="mt-1 text-muted-foreground">{m.setup_summary_intro()}</p>

<div class="mt-5 flex flex-col gap-3">
	{#each sections as section (section.index)}
		<section
			class="rounded-lg border border-border p-4"
			aria-labelledby="summary-{section.index}"
		>
			<div class="mb-2 flex items-center justify-between gap-3">
				<h3 id="summary-{section.index}" class="text-lg font-semibold">{section.title}</h3>
				<Button
					variant="ghost"
					size="sm"
					onclick={() => goTo(section.index)}
					aria-label={m.setup_summary_edit_section({ section: section.title })}
				>
					{m.setup_summary_edit()}
				</Button>
			</div>
			<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5">
				{#if section.index === 0}
					<dt class="text-muted-foreground">{m.field_username()}</dt>
					<dd class="min-w-0 font-semibold break-words">{form.username}</dd>
					<dt class="text-muted-foreground">{m.field_password()}</dt>
					<dd>{m.setup_summary_password({ count: [...form.password].length })}</dd>
				{:else if section.index === 1}
					<dt class="text-muted-foreground">{m.setup_summary_audience()}</dt>
					<dd class="font-semibold">
						{form.audience === 'team'
							? m.setup_audience_team_title()
							: m.setup_audience_personal_title()}
					</dd>
				{:else}
					<dt class="text-muted-foreground">{m.setup_summary_mode()}</dt>
					<dd class="font-semibold">{MODES[form.mode]()}</dd>
					{#if usesManaged(form)}
						<dt class="text-muted-foreground">{m.setup_summary_managed()}</dt>
						<dd class="min-w-0 break-words">
							{#if usesS3(form)}
								{m.setup_summary_s3({
									bucket: form.s3.bucket,
									endpoint: form.s3.endpoint
								})}
							{:else}
								{m.setup_backend_local_title()}
							{/if}
						</dd>
					{/if}
					{#if usesS3(form) && form.encrypt}
						<dt class="text-muted-foreground">{m.crypt_title()}</dt>
						<dd class="font-semibold" data-testid="summary-encrypt">
							{m.setup_s3_encrypt()}
						</dd>
					{/if}
					{#if usesMounts(form)}
						<dt class="col-span-2 text-muted-foreground sm:col-span-1">
							{m.setup_summary_folders()}
						</dt>
						<dd class="col-span-2 min-w-0 sm:col-span-1">
							<ul class="flex flex-col gap-2.5">
								{#each form.mounts as mount, index (mount.path)}
									{const group = $derived(folderGroups[index] ?? [])}
									{const status = $derived(worstStatus(group))}
									<li class="break-words" data-folder={mount.path}>
										<span class="font-mono text-sm">{mount.path}</span>
										<span class="text-muted-foreground">
											· {mount.readOnly
												? m.setup_read_only()
												: m.setup_read_write()}
										</span>
										{#if folderChecked && group.length > 0}
											<span
												class={cn(
													'rounded ml-1 inline-flex h-5 items-center px-1.5 align-middle text-xs font-semibold whitespace-nowrap',
													STATUS_BADGE[status]
												)}
											>
												{statusLabel(status)}
											</span>
											{#if mountAttention(group).length > 0}
												<CheckupList
													class="mt-1.5"
													findings={mountAttention(group)}
													sort={false}
													label={m.setup_summary_folder_findings({
														path: mount.path
													})}
												/>
											{/if}
										{:else if checkup.status === 'loading'}
											<span
												class="ml-1 text-sm text-muted-foreground"
												role="status"
											>
												{m.setup_summary_folder_checking()}
											</span>
										{/if}
									</li>
								{/each}
							</ul>
							<p class="mt-1.5 text-sm text-muted-foreground">
								{m.setup_summary_mounts_lost()}
							</p>
							<p class="mt-0.5 text-sm text-muted-foreground">
								{m.setup_summary_mounts_note()}
							</p>
						</dd>
					{/if}
				{/if}
			</dl>
		</section>
	{/each}
</div>

<div class="mt-6">
	<CheckupPanel
		headingId="setup-checkup-title"
		title={m.setup_checkup_title()}
		intro={m.setup_checkup_intro()}
		status={checkup.status}
		findings={otherFindings}
		checkedAt={checkup.checkedAt}
		onrun={runCheckup}
	/>
	{#if block === 's3'}
		<div
			id="create-blocked"
			class="mt-3 flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-sm"
		>
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
			<div>
				<p class="font-semibold">{m.setup_create_blocked()}</p>
				<Button variant="link" size="sm" class="h-auto p-0" onclick={() => goTo(2)}>
					{m.setup_create_blocked_link()}
				</Button>
			</div>
		</div>
	{:else if block === 'unverified'}
		<p
			id="create-blocked"
			class="mt-3 flex items-start gap-2 rounded-lg bg-warning-soft p-3 text-sm"
		>
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
			<span>{m.setup_create_unverified()}</span>
		</p>
	{:else if block === 'checking'}
		<p id="create-blocked" class="mt-3 text-sm text-muted-foreground" role="status">
			{m.setup_create_checking()}
		</p>
	{:else if hasProblem(checkup.findings)}
		<p class="mt-3 flex items-start gap-2 rounded-lg bg-warning-soft p-3 text-sm">
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
			<span>{m.setup_checkup_problems()}</span>
		</p>
	{/if}
</div>

{#if error}
	<p
		role="alert"
		class="mt-4 flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-destructive"
	>
		<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
		<span class="min-w-0 break-words">{error}</span>
	</p>
	{#if findings.length > 0}
		<CheckupList class="mt-2" {findings} sort={false} label={m.setup_s3_test_title()} />
		<Button variant="link" size="sm" class="mt-1 h-auto p-0" onclick={() => goTo(2)}>
			{m.setup_create_blocked_link()}
		</Button>
	{/if}
{/if}

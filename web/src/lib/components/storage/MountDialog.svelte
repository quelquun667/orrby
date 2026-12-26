<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import type { AdminMount, Mount, MountAccess, User } from '#lib/api/types.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import type { NewMount, NewMountErrors } from '#lib/forms/mounts-pending.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		capAccess,
		folderName,
		levelOf,
		nameMessage,
		pathMessage,
		PROBLEM_TEXT,
		PROBLEM_TODO,
		setLevel,
		type Level
	} from '#lib/storage/mounts.ts';

	/*
	 * Adds a mounted space, or changes one. Nothing is sent from here: the
	 * dialog hands its values to the page, which keeps them pending until
	 * "Save". The folder cannot be changed afterwards (that is another space).
	 * Focus enters on the first control, Tab stays inside, Escape closes and
	 * focus goes back to the button that opened it.
	 */
	let {
		open = $bindable(false),
		folders,
		users,
		usersFailed = false,
		mount = null,
		draft = null,
		check,
		onsubmit
	}: {
		open?: boolean;
		/** The folders under /mnt, with their problem or the space using them. */
		folders: readonly Mount[];
		/** Everyone with an account; administrators always have access. */
		users: readonly User[];
		usersFailed?: boolean;
		/** Changing this stored space (as it will be once saved). */
		mount?: AdminMount | null;
		/** Changing this space that is pending addition. */
		draft?: NewMount | null;
		/** What is wrong with these values, from the page's rules. */
		check: (value: { path: string; name: string }) => NewMountErrors;
		/** The values, for a space that is pending addition (`mount` null) or a stored one. */
		onsubmit: (value: {
			path: string;
			name: string;
			readOnly: boolean;
			showHidden: boolean;
			access: MountAccess[];
		}) => void;
	} = $props();

	let path = $state('');
	let name = $state('');
	let readOnly = $state(false);
	let showHidden = $state(false);
	let access = $state<MountAccess[]>([]);
	let errors = $state<NewMountErrors>({});
	let form = $state<HTMLFormElement | null>(null);

	const editing = $derived(mount !== null);
	const folder = $derived(folders.find((item) => item.path === path));
	const readOnlyFs = $derived(folder?.readOnlyFs === true);
	const others = $derived(users.filter((user) => !user.isAdmin && !user.disabled));

	// A fresh form each time it opens, from the space being changed or from nothing.
	$effect(() => {
		if (!open) return;
		const source = mount ?? draft;
		path = source?.path ?? '';
		name = source?.name ?? '';
		readOnly = source?.readOnly ?? false;
		showHidden = source?.showHidden ?? false;
		access = (source?.access ?? []).map((entry) => ({ ...entry }));
		errors = {};
	});

	// A disk that is read-only on the server can only be read-only here.
	$effect(() => {
		if (readOnlyFs) readOnly = true;
	});

	function focusFirst(event: Event) {
		event.preventDefault();
		form?.querySelector<HTMLElement>(
			'input:not([disabled]):not([type="hidden"]), select'
		)?.focus();
	}

	function submit() {
		errors = check({ path, name });
		if (errors.path || errors.name) return;
		onsubmit({
			path,
			name: name.trim(),
			readOnly,
			showHidden,
			access: readOnly ? capAccess(access) : access
		});
		open = false;
	}

	function pick(next: string) {
		path = next;
		delete errors.path;
	}

	const LEVELS: { value: Level; label: () => string }[] = [
		{ value: 'none', label: m.mount_dialog_level_none },
		{ value: 'read', label: m.mount_dialog_level_read },
		{ value: 'write', label: m.mount_dialog_level_write }
	];
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirst} class="max-h-[92dvh] overflow-y-auto">
		<Dialog.Header>
			<Dialog.Title>
				{editing
					? m.mount_dialog_edit_title({ name: mount?.name ?? '' })
					: m.mount_dialog_add_title()}
			</Dialog.Title>
			<Dialog.Description>{m.mount_dialog_intro()}</Dialog.Description>
		</Dialog.Header>

		<form
			bind:this={form}
			class="grid gap-5"
			novalidate
			onsubmit={(event) => {
				event.preventDefault();
				submit();
			}}
		>
			{#if !editing}
				<fieldset
					class="grid gap-2"
					aria-describedby={errors.path ? 'mount-path-error' : undefined}
				>
					<legend class="mb-1 text-base font-semibold">{m.mount_dialog_folder()}</legend>
					{#if folders.length === 0}
						<p class="rounded-lg border border-dashed border-border-strong p-3 text-sm">
							{m.mount_dialog_folder_none()}
						</p>
					{/if}
					{#each folders as item (item.path)}
						{const used = $derived(item.mountedSpaceId !== undefined)}
						{const blocked = $derived(used || item.problem !== undefined)}
						<label
							class="flex items-start gap-3 rounded-lg border border-border-strong p-3 has-[input:checked]:border-primary has-[input:checked]:bg-primary-soft has-[input:disabled]:bg-secondary has-[input:focus-visible]:ring-[3px] has-[input:focus-visible]:ring-ring/40 {blocked
								? 'cursor-not-allowed'
								: 'cursor-pointer'}"
						>
							<input
								type="radio"
								name="mount-folder"
								class="mt-1 size-5 shrink-0 accent-primary"
								value={item.path}
								checked={path === item.path}
								disabled={blocked}
								onchange={() => pick(item.path)}
							/>
							<FolderIcon
								class="mt-0.5 size-5 shrink-0 text-primary-ink"
								aria-hidden="true"
							/>
							<span class="min-w-0">
								<span class="block truncate font-semibold">{item.name}</span>
								<span
									class="block truncate font-mono text-sm text-muted-foreground"
								>
									{item.path}
								</span>
								{#if used}
									<span class="mt-1 block text-sm text-muted-foreground">
										{m.mount_dialog_folder_used({ name: item.name })}
									</span>
								{:else if item.problem}
									<span class="mt-1 block text-sm">
										{PROBLEM_TEXT[item.problem]()}
									</span>
									<span class="block text-sm text-muted-foreground">
										{PROBLEM_TODO[item.problem]()}
									</span>
								{/if}
							</span>
						</label>
					{/each}
					{#if errors.path}
						<p
							id="mount-path-error"
							role="alert"
							class="flex items-start gap-1.5 text-sm text-destructive"
						>
							<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
							<span>{pathMessage(errors.path)}</span>
						</p>
					{/if}
				</fieldset>
			{:else}
				<p class="font-mono text-sm break-all text-muted-foreground">{mount?.path}</p>
			{/if}

			<Field
				id="mount-name"
				label={m.mount_dialog_name()}
				hint={path ? m.mount_dialog_name_hint({ name: folderName(path) }) : undefined}
				bind:value={name}
				error={errors.name ? nameMessage(errors.name) : null}
				autocomplete="off"
				oninput={() => delete errors.name}
			/>

			<div class="flex items-start gap-3">
				<Switch
					bind:checked={readOnly}
					disabled={readOnlyFs}
					aria-labelledby="mount-read-only-label"
					aria-describedby="mount-read-only-hint"
				/>
				<div class="min-w-0">
					<p id="mount-read-only-label" class="font-semibold">
						{m.mount_dialog_read_only()}
					</p>
					<p id="mount-read-only-hint" class="text-sm text-muted-foreground">
						{readOnlyFs
							? m.mount_dialog_read_only_fs_hint()
							: m.mount_dialog_read_only_hint()}
					</p>
				</div>
			</div>

			<div class="flex items-start gap-3">
				<Switch
					bind:checked={showHidden}
					aria-labelledby="mount-hidden-label"
					aria-describedby="mount-hidden-hint"
				/>
				<div class="min-w-0">
					<p id="mount-hidden-label" class="font-semibold">{m.mount_dialog_hidden()}</p>
					<p id="mount-hidden-hint" class="text-sm text-muted-foreground">
						{m.mount_dialog_hidden_hint()}
					</p>
				</div>
			</div>

			<fieldset class="grid gap-2">
				<legend class="text-base font-semibold">{m.mount_dialog_access()}</legend>
				<p class="text-sm text-muted-foreground">{m.mount_dialog_access_hint()}</p>
				{#if usersFailed}
					<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
						<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
						<span>{m.admin_mounts_loading_users()}</span>
					</p>
				{:else if others.length === 0}
					<p class="text-sm">{m.mount_dialog_access_none_users()}</p>
				{:else}
					<ul
						class="divide-y divide-border overflow-hidden rounded-lg border border-border-strong"
					>
						{#each others as user (user.id)}
							<li
								class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3 py-2"
							>
								<label
									for={`mount-access-${user.id}`}
									class="min-w-0 font-semibold"
								>
									{user.username}
								</label>
								<select
									id={`mount-access-${user.id}`}
									class="h-10 rounded-md border border-input bg-secondary px-2 text-base outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:h-11"
									aria-label={m.mount_dialog_level_for({ name: user.username })}
									value={levelOf(access, user.id)}
									onchange={(event) =>
										(access = setLevel(
											access,
											user.id,
											event.currentTarget.value as Level
										))}
								>
									{#each LEVELS as level (level.value)}
										<option
											value={level.value}
											disabled={level.value === 'write' && readOnly}
										>
											{level.label()}
										</option>
									{/each}
								</select>
							</li>
						{/each}
					</ul>
				{/if}
			</fieldset>

			<Dialog.Footer>
				<Dialog.Close class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button type="submit">
					{editing ? m.mount_dialog_submit_edit() : m.mount_dialog_submit_add()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

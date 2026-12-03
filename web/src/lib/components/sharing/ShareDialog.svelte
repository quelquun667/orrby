<script lang="ts">
	import { loadPasswordRules } from '#lib/auth/password-rules.ts';
	import { linkRule } from '#lib/auth/rules.ts';

	// The links' rule the server holds (#275), read once: the hint and the
	// checks follow it.
	let rule = $state(linkRule());
	$effect(() => {
		void loadPasswordRules().then(() => (rule = linkRule()));
	});
	import CheckIcon from '@lucide/svelte/icons/check';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import InboxIcon from '@lucide/svelte/icons/inbox';
	import LinkIcon from '@lucide/svelte/icons/link';
	import { tick, untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { api, ApiError } from '#lib/api/index.ts';
	import type { FieldErrors, ShareLink } from '#lib/api/types.ts';
	import RadioCard from '#lib/components/auth/RadioCard.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl, focusFirstOpenControl } from '#lib/components/ui/dialog/focus.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { linkErrorMessage, linkFieldMessage } from '#lib/sharing/messages.ts';
	import {
		createRequest,
		emptyForm,
		formFromLink,
		isEmptyUpdate,
		localDate,
		updateRequest,
		validateForm,
		type ExpiryChoice,
		type LinkForm
	} from '#lib/sharing/options.ts';
	import { sharing } from '#lib/sharing/state.svelte.ts';

	/*
	 * The Share dialog (v0.5, #245). Two steps for a new link: the options,
	 * then the address with "Copy". The same options edit an existing link
	 * from the Shared page. Focus goes to the first control when it opens and
	 * comes back to what opened it when it closes (the dialog does both);
	 * Enter in a field creates or saves.
	 */
	const current = $derived(sharing.dialog);
	const editing = $derived(current?.mode === 'edit' ? current.link : null);
	const item = $derived(current?.mode === 'create' ? current.item : null);

	let form = $state<LinkForm>(emptyForm());
	let errors = $state<FieldErrors>({});
	let failure = $state<string | null>(null);
	let busy = $state(false);
	let created = $state<{ url: string; link: ShareLink } | null>(null);
	let copied = $state(false);
	let urlField = $state<HTMLInputElement | null>(null);
	// The creator could no longer create this link (owner's decision,
	// 2026-12-02): the fields are read only and nothing is saved; turning it
	// off stays on the Shared page. Known on opening (optionsLocked), or from
	// the server's refusal.
	let locked = $state(false);

	// Only opening the dialog resets the form: a reload of the folder behind it must not erase what was typed.
	let wasOpen = false;
	$effect(() => {
		const open = current !== null;
		if (open && !wasOpen) {
			untrack(() => {
				form = current?.mode === 'edit' ? formFromLink(current.link) : emptyForm();
				errors = {};
				failure = null;
				created = null;
				copied = false;
				busy = false;
				locked = current?.mode === 'edit' && current.link.optionsLocked;
			});
		}
		wasOpen = open;
	});

	const EXPIRIES: { value: ExpiryChoice; label: () => string }[] = [
		{ value: '1d', label: m.share_expiry_1d },
		{ value: '7d', label: m.share_expiry_7d },
		{ value: '30d', label: m.share_expiry_30d },
		{ value: 'date', label: m.share_expiry_date },
		{ value: 'never', label: m.share_expiry_never }
	];

	const field =
		'h-10 w-full rounded-md border border-input bg-secondary px-2 text-base outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:h-11';

	function close() {
		sharing.dialog = null;
	}

	// "Turn off" of a locked link: the Shared page asks the same question as
	// for the row's own button and does the same (SharedPage, disableRequest).
	function turnOff() {
		if (!editing) return;
		sharing.disableRequest = editing;
		close();
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (busy || created || locked) return;
		const now = new Date();
		errors = validateForm(form, now, {
			editing: editing !== null,
			hadPassword: editing?.hasPassword
		});
		failure = null;
		if (Object.keys(errors).length > 0) return;
		busy = true;
		try {
			if (editing) {
				const request = updateRequest(form, editing, now);
				if (!isEmptyUpdate(request)) await api.updateLink(editing.id, request);
				sharing.changes++;
				toast(m.share_saved());
				close();
			} else if (item) {
				const answer = await api.createLink(createRequest(form, item.id, now));
				created = { url: answer.url, link: answer.link };
				sharing.changes++;
				void explorer.reload();
				await tick();
				urlField?.focus();
				urlField?.select();
			}
		} catch (error) {
			if (error instanceof ApiError && error.code === 'validation' && error.fields) {
				errors = error.fields;
			} else {
				failure = linkErrorMessage(error);
				if (editing && error instanceof ApiError && error.code === 'link_options_locked') {
					locked = true;
					// What was typed was not saved: the fields show the link again.
					form = formFromLink(editing);
					errors = {};
					// The Shared page reads the link again: it says so too.
					sharing.changes++;
					await tick();
					focusFirstOpenControl();
				}
			}
		} finally {
			busy = false;
		}
	}

	async function copy() {
		if (!created) return;
		try {
			await navigator.clipboard.writeText(created.url);
			copied = true;
			toast(m.share_copied());
		} catch {
			// No clipboard here (an address without HTTPS): the field is selected to copy by hand.
			urlField?.focus();
			urlField?.select();
			toast.error(m.share_copy_failed());
		}
	}

	const minDate = $derived(localDate(new Date(Date.now() + 24 * 60 * 60 * 1000)));
	const describedBy = (name: string) => (errors[name] ? `share-${name}-error` : undefined);
	const passwordDescribedBy = $derived(
		[describedBy('password'), 'share-password-hint'].filter(Boolean).join(' ')
	);
</script>

{#snippet fieldError(name: string)}
	{#if errors[name]}
		<p id="share-{name}-error" role="alert" class="text-sm text-destructive">
			{linkFieldMessage(name, errors[name], name === 'password' ? form.password : undefined)}
		</p>
	{/if}
{/snippet}

{#snippet toggle(id: string, label: string, checked: boolean, onchange: (on: boolean) => void)}
	<label
		for={id}
		class="flex min-h-9 cursor-pointer items-center gap-2.5 pointer-coarse:min-h-11"
	>
		<input
			{id}
			type="checkbox"
			class="size-4.5 shrink-0 cursor-pointer accent-primary"
			{checked}
			onchange={(event) => onchange(event.currentTarget.checked)}
		/>
		<span class="font-semibold">{label}</span>
	</label>
{/snippet}

<Dialog.Root bind:open={() => current !== null, (open) => !open && close()}>
	<Dialog.Content
		onOpenAutoFocus={focusFirstControl}
		class="max-h-[calc(100dvh-2rem)] overflow-y-auto"
	>
		{#if created}
			<div class="grid gap-4" data-testid="share-created">
				<Dialog.Header>
					<Dialog.Title>{m.share_created_title()}</Dialog.Title>
					<Dialog.Description>
						{created.link.kind === 'drop'
							? m.share_created_text_drop()
							: m.share_created_text()}
					</Dialog.Description>
				</Dialog.Header>
				<label for="share-url" class="text-sm font-semibold">{m.share_url_label()}</label>
				<div class="flex gap-2">
					<Input
						id="share-url"
						readonly
						value={created.url}
						bind:ref={urlField}
						onfocus={(event) => event.currentTarget.select()}
						class="min-w-0 flex-1"
					/>
					<Button type="button" variant="secondary" onclick={copy}>
						{#if copied}
							<CheckIcon aria-hidden="true" />
						{:else}
							<CopyIcon aria-hidden="true" />
						{/if}
						{m.action_copy()}
					</Button>
				</div>
				<Dialog.Footer>
					<Button type="button" onclick={close}>{m.share_done()}</Button>
				</Dialog.Footer>
			</div>
		{:else}
			<form class="grid gap-4" onsubmit={submit} novalidate>
				<Dialog.Header>
					<Dialog.Title>
						{editing
							? m.share_edit_title({ name: editing.item?.name ?? '' })
							: m.share_title({ name: item?.name ?? '' })}
					</Dialog.Title>
					<Dialog.Description>
						{editing ? m.share_edit_description() : m.share_description()}
					</Dialog.Description>
				</Dialog.Header>

				{#if item?.isDir}
					<fieldset class="grid gap-2" aria-label={m.share_kind_label()}>
						<RadioCard
							name="share-kind"
							value="share"
							bind:group={form.kind}
							icon={LinkIcon}
							title={m.share_kind_share()}
							description={m.share_kind_share_hint()}
						/>
						<RadioCard
							name="share-kind"
							value="drop"
							bind:group={form.kind}
							icon={InboxIcon}
							title={m.share_kind_drop()}
							description={m.share_kind_drop_hint()}
						/>
					</fieldset>
				{/if}

				{#if locked && !failure}
					<p
						role="status"
						class="rounded-lg border border-warning/40 bg-warning-soft px-4 py-3 text-sm"
						data-testid="share-locked"
					>
						{m.share_err_options_locked()}
					</p>
				{/if}

				<!-- Read only once the creator may no longer share the item. -->
				<fieldset disabled={locked} class="contents">
					<div class="grid gap-1.5">
						<label for="share-expiry" class="text-sm font-semibold">
							{m.share_expiry_label()}
						</label>
						<select id="share-expiry" class={field} bind:value={form.expiry}>
							{#each EXPIRIES as choice (choice.value)}
								<option value={choice.value}>{choice.label()}</option>
							{/each}
						</select>
						{#if form.expiry === 'date'}
							<label for="share-date" class="sr-only">{m.share_date_label()}</label>
							<input
								id="share-date"
								type="date"
								min={minDate}
								class={field}
								bind:value={form.date}
								aria-invalid={errors.expiresAt ? true : undefined}
								aria-describedby={describedBy('expiresAt')}
							/>
						{/if}
						{@render fieldError('expiresAt')}
					</div>

					<div class="grid gap-1.5">
						{@render toggle(
							'share-password-on',
							m.share_password_toggle(),
							form.passwordOn,
							(on) => (form.passwordOn = on)
						)}
						{#if form.passwordOn}
							<label for="share-password" class="sr-only">
								{m.share_password_label()}
							</label>
							<Input
								id="share-password"
								type="text"
								autocomplete="off"
								spellcheck="false"
								placeholder={editing?.hasPassword
									? m.share_password_keep()
									: m.share_password_label()}
								bind:value={form.password}
								aria-invalid={errors.password ? true : undefined}
								aria-describedby={passwordDescribedBy}
							/>
							<p id="share-password-hint" class="text-sm text-muted-foreground">
								{m.share_password_hint({ min: rule.minLength })}
							</p>
						{/if}
						{@render fieldError('password')}
					</div>

					{#if form.kind === 'share'}
						<div class="grid gap-1.5">
							{@render toggle(
								'share-downloads-on',
								m.share_downloads_toggle(),
								form.limitDownloads,
								(on) => (form.limitDownloads = on)
							)}
							{#if form.limitDownloads}
								<label for="share-downloads" class="sr-only">
									{m.share_downloads_label()}
								</label>
								<Input
									id="share-downloads"
									inputmode="numeric"
									autocomplete="off"
									bind:value={form.downloads}
									aria-invalid={errors.maxDownloads ? true : undefined}
									aria-describedby={describedBy('maxDownloads')}
								/>
							{/if}
							{@render fieldError('maxDownloads')}
						</div>
					{:else}
						<div class="grid gap-1.5">
							{@render toggle(
								'share-files-on',
								m.share_files_toggle(),
								form.limitFiles,
								(on) => (form.limitFiles = on)
							)}
							{#if form.limitFiles}
								<label for="share-files" class="sr-only">
									{m.share_files_label()}
								</label>
								<Input
									id="share-files"
									inputmode="numeric"
									autocomplete="off"
									bind:value={form.files}
									aria-invalid={errors.maxFiles ? true : undefined}
									aria-describedby={describedBy('maxFiles')}
								/>
							{/if}
							{@render fieldError('maxFiles')}
						</div>
						<div class="grid gap-1.5">
							{@render toggle(
								'share-size-on',
								m.share_size_toggle(),
								form.limitSize,
								(on) => (form.limitSize = on)
							)}
							{#if form.limitSize}
								<label for="share-size" class="sr-only">
									{m.share_size_label()}
								</label>
								<Input
									id="share-size"
									inputmode="decimal"
									autocomplete="off"
									bind:value={form.sizeMib}
									aria-invalid={errors.maxFileBytes ? true : undefined}
									aria-describedby={describedBy('maxFileBytes')}
								/>
							{/if}
							{@render fieldError('maxFileBytes')}
						</div>
					{/if}
				</fieldset>

				{@render fieldError('nodeId')}
				{#if failure}
					<p role="alert" class="text-sm text-destructive" data-testid="share-failure">
						{failure}
					</p>
				{/if}

				<Dialog.Footer>
					<!-- type=button: as the first button of the form, a default one would take Enter and cancel. -->
					<Dialog.Close
						type="button"
						class={buttonVariants({ variant: locked ? 'secondary' : 'ghost' })}
					>
						{locked ? m.action_close() : m.action_cancel()}
					</Dialog.Close>
					{#if locked && editing}
						<Button type="button" variant="destructive" onclick={turnOff}>
							{m.shared_disable_confirm()}
						</Button>
					{/if}
					{#if !locked}
						<Button type="submit" disabled={busy}>
							{editing ? m.action_save() : m.share_create()}
						</Button>
					{/if}
				</Dialog.Footer>
			</form>
		{/if}
	</Dialog.Content>
</Dialog.Root>

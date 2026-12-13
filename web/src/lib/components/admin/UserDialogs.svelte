<script lang="ts">
	import { api, type FieldErrors, type User } from '#lib/api/index.ts';
	import type { UserSharesSummary } from '#lib/api/types.ts';
	import { passwordHint } from '#lib/auth/kinds.ts';
	import { fieldMessage } from '#lib/auth/messages.ts';
	import {
		PASSWORD_MAX,
		accountRule,
		validateAccountPassword,
		validateUsername
	} from '#lib/auth/rules.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import type { NewUser } from '#lib/forms/users-pending.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The three dialogs of the users page: add a user, reset a password,
	 * delete an account. None of them calls the API: each records a pending
	 * change on the page, which is applied by "Save". The page owns which one
	 * is open.
	 */
	let {
		createOpen = $bindable(false),
		resetFor = $bindable(null),
		deleteFor = $bindable(null),
		isNameTaken,
		oncreate,
		onpassword,
		ondelete
	}: {
		createOpen: boolean;
		resetFor: User | null;
		deleteFor: User | null;
		/** True when an account, stored or pending, already has this name. */
		isNameTaken: (username: string) => boolean;
		oncreate: (user: Omit<NewUser, 'key'>) => void;
		onpassword: (user: User, password: string) => void;
		ondelete: (user: User) => void;
	} = $props();

	/** What the account to delete shares (1.9.0), read when its box opens; null while unknown. */
	let shares = $state<UserSharesSummary | null>(null);
	let sharesFor = 0;
	$effect(() => {
		const target = deleteFor;
		shares = null;
		if (!target) return;
		sharesFor = target.id;
		api.userShares(target.id).then(
			(answer) => {
				if (sharesFor === target.id) shares = answer;
			},
			() => {
				// The warning is a help: the deletion goes on without it.
			}
		);
	});

	let username = $state('');
	let password = $state('');
	let isAdmin = $state(false);
	let attempted = $state(false);
	let touched = $state<Record<string, boolean>>({});

	function reset() {
		username = '';
		password = '';
		isAdmin = false;
		attempted = false;
		touched = {};
	}

	// A fresh form each time a dialog opens.
	$effect(() => {
		if (createOpen || resetFor) reset();
	});

	// The account's name: the one typed for a new user, the account's own for a reset.
	const passwordCode = $derived(
		validateAccountPassword(password, createOpen ? username : (resetFor?.username ?? ''))
	);
	const clientErrors = $derived<FieldErrors>({
		...(validateUsername(username) ? { username: validateUsername(username)! } : {}),
		...(!validateUsername(username) && createOpen && isNameTaken(username.trim())
			? { username: 'taken' as const }
			: {}),
		...(passwordCode ? { password: passwordCode } : {})
	});

	function errorFor(field: 'username' | 'password'): string | null {
		const code = attempted || touched[field] ? clientErrors[field] : undefined;
		return code ? fieldMessage(field, code, field === 'password' ? password : undefined) : null;
	}

	function focusInvalid() {
		document
			.querySelector<HTMLElement>('[data-slot="dialog-content"] [aria-invalid="true"]')
			?.focus();
	}

	function create(event: SubmitEvent) {
		event.preventDefault();
		attempted = true;
		if (Object.keys(clientErrors).length > 0) {
			focusInvalid();
			return;
		}
		oncreate({ username: username.trim(), password, isAdmin });
		createOpen = false;
	}

	function resetPassword(event: SubmitEvent) {
		event.preventDefault();
		attempted = true;
		const target = resetFor;
		if (!target) return;
		if (clientErrors.password) {
			focusInvalid();
			return;
		}
		onpassword(target, password);
		resetFor = null;
	}

	function remove() {
		const target = deleteFor;
		if (!target) return;
		ondelete(target);
		deleteFor = null;
	}
</script>

<Dialog.Root bind:open={createOpen}>
	<Dialog.Content>
		<form novalidate class="grid gap-4" onsubmit={create}>
			<Dialog.Header>
				<Dialog.Title>{m.admin_create_title()}</Dialog.Title>
				<Dialog.Description>{m.admin_create_text()}</Dialog.Description>
			</Dialog.Header>
			<Field
				id="new-username"
				label={m.field_username()}
				bind:value={username}
				error={errorFor('username')}
				hint={m.setup_username_hint()}
				autocomplete="off"
				autocapitalize="none"
				spellcheck={false}
				onblur={() => (touched.username = true)}
			/>
			<Field
				id="new-password"
				label={m.field_password()}
				bind:value={password}
				error={errorFor('password')}
				hint={passwordHint(accountRule())}
				password
				strengthFor={username}
				autocomplete="new-password"
				onblur={() => (touched.password = true)}
			/>
			<div class="flex items-center gap-3">
				<Switch
					bind:checked={isAdmin}
					aria-labelledby="new-admin-label"
					aria-describedby="new-admin-hint"
				/>
				<div class="min-w-0">
					<p id="new-admin-label" class="font-semibold">{m.admin_create_admin()}</p>
					<p id="new-admin-hint" class="text-sm text-muted-foreground">
						{m.admin_create_admin_hint()}
					</p>
				</div>
			</div>
			<Dialog.Footer>
				<Button variant="secondary" onclick={() => (createOpen = false)}>
					{m.action_cancel()}
				</Button>
				<Button type="submit">{m.admin_create_submit()}</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root
	open={resetFor !== null}
	onOpenChange={(open) => {
		if (!open) resetFor = null;
	}}
>
	<Dialog.Content>
		<form novalidate class="grid gap-4" onsubmit={resetPassword}>
			<Dialog.Header>
				<Dialog.Title>
					{m.admin_reset_title({ name: resetFor?.username ?? '' })}
				</Dialog.Title>
				<Dialog.Description>
					{m.admin_reset_text({ min: accountRule().minLength, max: PASSWORD_MAX })}
				</Dialog.Description>
			</Dialog.Header>
			<Field
				id="reset-password"
				label={m.admin_reset_field()}
				bind:value={password}
				error={errorFor('password')}
				password
				strengthFor={resetFor?.username ?? ''}
				autocomplete="new-password"
				onblur={() => (touched.password = true)}
			/>
			<Dialog.Footer>
				<Button variant="secondary" onclick={() => (resetFor = null)}>
					{m.action_cancel()}
				</Button>
				<Button type="submit">{m.admin_reset_submit()}</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root
	open={deleteFor !== null}
	onOpenChange={(open) => {
		if (!open) deleteFor = null;
	}}
>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>{m.admin_delete_title({ name: deleteFor?.username ?? '' })}</Dialog.Title>
			<Dialog.Description>{m.admin_delete_text()}</Dialog.Description>
			{#if shares && shares.objects > 0}
				<p class="text-sm font-medium" role="status" data-slot="delete-shares">
					{m.users_delete_shares({
						name: deleteFor?.username ?? '',
						objects: shares.objects,
						people: shares.people
					})}
				</p>
			{/if}
		</Dialog.Header>
		<Dialog.Footer>
			<Button variant="secondary" onclick={() => (deleteFor = null)}>
				{m.action_cancel()}
			</Button>
			<Button variant="destructive" onclick={remove}>{m.admin_delete_submit()}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>

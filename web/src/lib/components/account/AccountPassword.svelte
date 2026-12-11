<script lang="ts">
	import { tick } from 'svelte';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { api } from '#lib/api/index.ts';
	import { ApiError } from '#lib/api/client.ts';
	import { passwordHint, passwordKindsMessage } from '#lib/auth/kinds.ts';
	import { fieldMessage } from '#lib/auth/messages.ts';
	import { loadPasswordRules } from '#lib/auth/password-rules.ts';
	import { accountRule, checkAccountPassword } from '#lib/auth/rules.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import type { ShareLink } from '#lib/api/types.ts';
	import { loadRecentLinks } from '#lib/sharing/recent.ts';
	import RecentLinksNotice from './RecentLinksNotice.svelte';

	/*
	 * Account, the change of one's own password (#275): the current password,
	 * then the new one twice. The other sessions end and the account's API
	 * tokens are revoked (POST /account/password); this one stays. The share
	 * links stay too: once the change is done, the recent ones are listed to
	 * be checked (RecentLinksNotice, owner's decision, 2026-12-02).
	 */

	let rule = $state(accountRule());
	$effect(() => {
		void loadPasswordRules().then(() => (rule = accountRule()));
	});

	let current = $state('');
	let next = $state('');
	let repeat = $state('');
	let errors = $state<Record<string, string>>({});
	let busy = $state(false);
	let done = $state(false);
	let recent = $state<ShareLink[] | null>(null);
	let recentFailed = $state(false);
	let recentMore = $state(false);

	function checkLinks() {
		void loadRecentLinks((cursor) => api.listLinks(cursor ? { cursor } : {}), new Date())
			.then((answer) => {
				recent = answer.links;
				recentMore = answer.more;
			})
			.catch(() => (recentFailed = true));
	}

	const asked = $derived(session.user?.passwordChangeAsked === true);
	const required = $derived(session.user?.mustChangePassword === true);
	const local = $derived((session.user?.source ?? 'local') === 'local');

	function messageFor(field: string, code: string): string {
		if (field === 'newPassword' && code === 'weak') return passwordKindsMessage(rule, next);
		if (field === 'repeat') return m.passwords_err_repeat();
		if (code === 'wrong_password') return m.passwords_err_current();
		if (code === 'rate_limited') return m.passwords_err_rate();
		return fieldMessage(field === 'currentPassword' ? 'password' : field, code as never);
	}

	/** The focus goes to the first field in error, in the form of this submit. */
	async function focusInvalid(form: HTMLFormElement) {
		await tick();
		form.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		const form = event.currentTarget as HTMLFormElement;
		done = false;
		recent = null;
		recentFailed = false;
		recentMore = false;
		const local: Record<string, string> = {};
		if (current === '') local.currentPassword = 'required';
		const code = checkAccountPassword(rule, next, session.user?.username ?? '');
		if (code) local.newPassword = code;
		else if (repeat !== next) local.repeat = 'invalid';
		errors = local;
		if (Object.keys(local).length > 0) {
			void focusInvalid(form);
			return;
		}
		busy = true;
		try {
			await api.teams.passwords.changeOwnPassword({
				currentPassword: current,
				newPassword: next
			});
			current = next = repeat = '';
			done = true;
			checkLinks();
			if (session.user)
				session.user = {
					...session.user,
					passwordChangeAsked: false,
					mustChangePassword: false
				};
		} catch (error) {
			// The session that used its tries of the current password is
			// closed (401): back to the sign-in.
			if (error instanceof ApiError && error.status === 401) session.expire();
			else if (error instanceof ApiError && error.code === 'password_changed')
				errors = { form: 'password_changed' };
			else if (error instanceof ApiError && error.fields) errors = { ...error.fields };
			else if (
				error instanceof ApiError &&
				(error.code === 'wrong_password' || error.code === 'rate_limited')
			)
				errors = { currentPassword: error.code };
			else errors = { form: 'generic' };
			// Wherever the server's refusal lands (a rule it knows alone, as the
			// list of the most used passwords), the focus goes to that field.
			void focusInvalid(form);
		} finally {
			busy = false;
		}
	}
</script>

{#if local}
	<section
		id="password"
		aria-labelledby="account-password-title"
		class="mt-6 flex flex-col gap-4"
	>
		<div>
			<h2 id="account-password-title" class="text-lg font-semibold">
				{m.passwords_own_title()}
			</h2>
			<p class="text-sm text-muted-foreground">{m.passwords_own_intro()}</p>
		</div>
		{#if required}
			<div
				role="alert"
				class="flex items-start gap-3 rounded-lg border border-warning/40 bg-warning-soft px-4 py-3 text-sm"
				data-required
			>
				<TriangleAlertIcon class="mt-0.5 size-5 shrink-0 text-warning" aria-hidden="true" />
				<p>{m.passwords_own_required()}</p>
			</div>
		{:else if asked}
			<div
				role="status"
				class="flex items-start gap-3 rounded-lg border border-warning/40 bg-warning-soft px-4 py-3 text-sm"
				data-asked
			>
				<TriangleAlertIcon class="mt-0.5 size-5 shrink-0 text-warning" aria-hidden="true" />
				<p>{m.passwords_own_asked()}</p>
			</div>
		{/if}
		<form class="flex max-w-md flex-col gap-4" onsubmit={submit} novalidate>
			<Field
				id="own-current"
				label={m.passwords_own_current()}
				bind:value={current}
				password
				autocomplete="current-password"
				error={errors.currentPassword
					? messageFor('currentPassword', errors.currentPassword)
					: undefined}
			/>
			<Field
				id="own-new"
				label={m.passwords_own_new()}
				bind:value={next}
				password
				autocomplete="new-password"
				hint={passwordHint(rule)}
				error={errors.newPassword
					? messageFor('newPassword', errors.newPassword)
					: undefined}
			/>
			<Field
				id="own-repeat"
				label={m.passwords_own_repeat()}
				bind:value={repeat}
				password
				autocomplete="new-password"
				error={errors.repeat ? messageFor('repeat', errors.repeat) : undefined}
			/>
			{#if errors.form}
				<p role="alert" class="text-sm text-destructive">
					{errors.form === 'password_changed'
						? m.passwords_err_changed()
						: m.err_generic()}
				</p>
			{/if}
			{#if done}
				<p role="status" class="text-sm">{m.passwords_own_done()}</p>
				{#if recent || recentFailed}
					<RecentLinksNotice
						links={recent ?? []}
						failed={recentFailed}
						more={recentMore}
					/>
				{/if}
			{/if}
			<div>
				<Button type="submit" disabled={busy}>{m.passwords_own_submit()}</Button>
			</div>
		</form>
	</section>
{/if}

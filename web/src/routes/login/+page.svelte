<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, ApiError, MOCK_API } from '#lib/api/index.ts';
	import { isOriginRefused, originRefusedMessage } from '#lib/api/origin-refused.ts';
	import { safeNext } from '#lib/auth/guard.ts';
	import { keepSso, ssoAfterError } from '#lib/auth/sso-kept.ts';
	import type { SsoPublicInfo } from '#lib/api/types.ts';
	import { waitParts } from '#lib/auth/wait.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import AuthCard from '#lib/components/auth/AuthCard.svelte';
	import Field from '#lib/components/auth/Field.svelte';
	import TwoFactorStep from '#lib/components/auth/TwoFactorStep.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The sign-in page. A wrong login never says which field was wrong. After
	 * too many failures the server answers 429 with a wait in seconds: the
	 * button counts it down and stays disabled until the wait is over.
	 */
	let username = $state('');
	let password = $state('');
	let remember = $state(false);
	let submitting = $state(false);
	let problem = $state<
		| 'empty'
		| 'credentials'
		| 'rate'
		| 'busy'
		| 'network'
		| 'generic'
		| 'origin'
		| 'expired'
		| 'directory'
		| 'sso_failed'
		| 'sso_unavailable'
		| 'sso_off'
		| 'sso_config'
		| 'sso_required'
		| null
	>(null);
	/** v0.7 (#306): the SSO button's text, when single sign-on is on (GET /auth/sso, public). */
	let ssoLabel = $state<string | null>(null);
	/** The token of the code step, once the password of an account with two-step sign-in was right. */
	let challenge = $state<string | null>(null);
	let lockedUntil = $state(0);
	let now = $state(Date.now());
	let usernameInput = $state<HTMLInputElement | null>(null);
	let passwordInput = $state<HTMLInputElement | null>(null);

	// Where the SSO callback sent the browser back to: `?sso=failed|unavailable|busy`, or `#sso2fa=<token>`.
	const ssoReturn = page.url.searchParams.get('sso');
	if (ssoReturn === 'failed') problem = 'sso_failed';
	else if (ssoReturn === 'unavailable') problem = 'sso_unavailable';
	else if (ssoReturn === 'busy') problem = 'busy';
	// v0.7: the start's own errors come back here too, never as a JSON page.
	else if (ssoReturn === 'off') problem = 'sso_off';
	else if (ssoReturn === 'config') problem = 'sso_config';
	const ssoToken = /^#sso2fa=([\w.~-]+)$/.exec(page.url.hash)?.[1];
	if (ssoToken) challenge = ssoToken;
	$effect(() => {
		const show = (info: SsoPublicInfo) =>
			(ssoLabel = info.enabled
				? info.label.trim()
					? m.login_sso_with({ name: info.label.trim() })
					: m.login_sso_default()
				: null);
		api.directory.ssoInfo().then(
			(info) => {
				keepSso(info);
				show(info);
			},
			// A 404 says the server has no SSO at all (kept, so that a later
			// 429 does not bring an old button back); any other failure (429,
			// network, 5xx) says nothing about it: keep what was last known.
			(err) => {
				if (err instanceof ApiError && err.status === 404) {
					keepSso({ enabled: false, label: '' });
					ssoLabel = null;
				} else show(ssoAfterError());
			}
		);
	});

	/** The browser leaves for the provider: a full-page redirect, not a JSON call. */
	function ssoStart() {
		const back = safeNext(page.url.searchParams.get('next'));
		location.assign(
			`/api/v1/auth/sso/start${back ? `?return=${encodeURIComponent(back)}` : ''}`
		);
	}

	// Dev only: `?error=credentials`, `?error=rate` or `?error=sso_required` shows those states.
	if (MOCK_API) {
		const preview = page.url.searchParams.get('error');
		if (preview === 'sso_required') {
			username = 'alex';
			problem = preview;
		} else if (preview === 'credentials' || preview === 'rate') {
			username = 'alex';
			problem = preview;
			if (preview === 'rate') {
				lockedUntil = Date.now() + 872_000;
			}
		}
	}

	const remaining = $derived(Math.max(0, Math.ceil((lockedUntil - now) / 1000)));
	/** "Try again in 14 min 32 s", or in seconds only under a minute. */
	function waitLabel(seconds: number): string {
		const { minutes, seconds: rest } = waitParts(seconds);
		return minutes > 0
			? m.login_wait_minutes({ minutes, seconds: rest })
			: m.login_wait({ seconds: rest });
	}

	const MESSAGES = {
		empty: m.login_error_empty,
		credentials: m.login_error_credentials,
		// The server also limits successful sign-ins: no failure is implied. No
		// duration either: the message is read once, the button counts down.
		rate: m.login_error_rate,
		busy: m.login_error_busy,
		network: m.err_network,
		generic: m.err_generic,
		// #90: the page's address is not the one the server receives (a proxy).
		origin: originRefusedMessage,
		expired: m.login_code_expired,
		directory: m.login_error_directory,
		sso_failed: m.login_sso_failed,
		sso_unavailable: m.login_sso_unavailable,
		sso_off: m.login_sso_off,
		sso_config: m.login_sso_config,
		sso_required: m.login_error_sso_required
	};

	$effect(() => {
		if (lockedUntil <= Date.now()) return;
		now = Date.now();
		const timer = setInterval(() => {
			now = Date.now();
			if (now >= lockedUntil) clearInterval(timer);
		}, 250);
		return () => clearInterval(timer);
	});

	$effect(() => {
		if (problem === 'rate' && remaining === 0) problem = null;
	});

	// The first field is ready to type in.
	$effect(() => {
		usernameInput?.focus({ preventScroll: true });
	});

	async function signedIn() {
		const next = safeNext(page.url.searchParams.get('next'));
		// eslint-disable-next-line svelte/no-navigation-without-resolve -- `next` is a checked path of this app
		await goto(next ?? resolve('/(app)'));
	}

	/** Back to the password, after the code step expired or the person went back. */
	function backToPassword(expired: boolean) {
		challenge = null;
		password = '';
		problem = expired ? 'expired' : null;
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (submitting || remaining > 0) return;
		if (!username.trim() || !password) {
			problem = 'empty';
			(username.trim() ? passwordInput : usernameInput)?.focus();
			return;
		}
		submitting = true;
		problem = null;
		try {
			const answer = await session.login({ username: username.trim(), password, remember });
			if ('token' in answer) {
				password = '';
				challenge = answer.token;
				return;
			}
			await signedIn();
		} catch (error) {
			password = '';
			passwordInput?.focus();
			if (error instanceof ApiError && error.code === 'rate_limited') {
				problem = 'rate';
				lockedUntil = Date.now() + (error.retryAfter ?? 30) * 1000;
				now = Date.now();
			} else if (error instanceof ApiError && error.code === 'invalid_credentials') {
				problem = 'credentials';
			} else if (error instanceof ApiError && error.code === 'sso_required') {
				// #325: the right password of an account linked to the SSO,
				// which the administrator's option refuses: the SSO button
				// comes first.
				problem = 'sso_required';
			} else if (error instanceof ApiError && error.code === 'directory_unavailable') {
				problem = 'directory';
			} else if (error instanceof ApiError && error.code === 'busy') {
				problem = 'busy';
			} else if (error instanceof ApiError && error.code === 'network') {
				problem = 'network';
			} else if (isOriginRefused(error)) {
				problem = 'origin';
			} else {
				problem = 'generic';
			}
		} finally {
			submitting = false;
		}
	}
</script>

<svelte:head>
	<title>{m.login_page_title()}</title>
</svelte:head>

<AuthCard>
	{#if challenge}
		<TwoFactorStep token={challenge} onsignedin={signedIn} onback={backToPassword} />
	{:else}
		<h1 class="text-xl font-bold">{m.login_title()}</h1>
		<p class="mt-1 text-muted-foreground">{m.login_intro()}</p>

		<form novalidate class="mt-5 flex flex-col gap-4" onsubmit={submit}>
			{#if problem}
				<p
					id="login-error"
					role="alert"
					class="flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-destructive"
				>
					<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
					<span class="min-w-0 break-words">{MESSAGES[problem]()}</span>
				</p>
			{/if}
			<Field
				id="login-username"
				label={m.field_username()}
				bind:value={username}
				bind:ref={usernameInput}
				aria-describedby={problem ? 'login-error' : undefined}
				autocomplete="username"
				autocapitalize="none"
				spellcheck={false}
				data-autofocus=""
			/>
			<Field
				id="login-password"
				label={m.field_password()}
				bind:value={password}
				bind:ref={passwordInput}
				password
				aria-describedby={problem ? 'login-error' : undefined}
				autocomplete="current-password"
			/>
			<label class="flex min-h-11 cursor-pointer items-center gap-3">
				<input
					type="checkbox"
					class="size-5 cursor-pointer accent-primary"
					bind:checked={remember}
				/>
				<span>{m.login_remember()}</span>
			</label>
			<Button
				type="submit"
				variant={problem === 'sso_required' ? 'secondary' : 'primary'}
				loading={submitting}
				disabled={remaining > 0}
				class="w-full"
			>
				{remaining > 0 ? waitLabel(remaining) : m.login_submit()}
			</Button>
		</form>
		{#if ssoLabel}
			<p class="mt-4 text-center text-sm text-muted-foreground">{m.login_or()}</p>
			<Button
				type="button"
				variant={problem === 'sso_required' ? 'primary' : 'secondary'}
				class="mt-2 w-full"
				onclick={ssoStart}
				data-sso-button
			>
				<span dir="auto">{ssoLabel}</span>
			</Button>
		{/if}
	{/if}
</AuthCard>

<script lang="ts">
	import {
		addressInvalid,
		addressWarnings,
		normalizeAddress,
		RESET_COMMAND,
		RESET_COMMAND_DOCKER,
		ssoCallback,
		type AddressWarning
	} from '#lib/admin/address.ts';
	import { api } from '#lib/api/index.ts';
	import { ApiError, isCancelled } from '#lib/api/client.ts';
	import type { AdminSettings } from '#lib/api/types.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import CommandBlock from '#lib/components/app/CommandBlock.svelte';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import type { PendingGroup } from '#lib/forms/pending-group.svelte.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Security, "Orrby's address" (#95). The address Orrby is
	 * opened at: from the day it is set, the server accepts only that one for
	 * sign-ins and changes. The field is a draft until "Save" (owner's decision,
	 * 2026-11-15); saving opens a confirmation that says what can go wrong and
	 * how to undo it from the server (`orrby admin reset-address`), then the
	 * recent confirmation of the session if it is due (the client asks it), then
	 * PUT /admin/base-url. With ORRBY_BASE_URL set on the server the field is
	 * read-only: the variable wins.
	 */
	let { group }: { group?: PendingGroup } = $props();

	let settings = $state<AdminSettings | null>(null);
	let text = $state('');
	let error = $state<string | null>(null);
	let failed = $state(false);

	function load(next: AdminSettings) {
		settings = next;
		text = (next.baseUrlFromEnv ? next.baseUrl : next.baseUrlSaved) ?? '';
		error = null;
	}

	$effect(() => {
		api.adminSettings().then(load, () => (failed = true));
	});

	const fromEnv = $derived(settings?.baseUrlFromEnv === true);
	const typed = $derived(normalizeAddress(text));
	const count = $derived(settings && !fromEnv && typed !== (settings.baseUrlSaved ?? '') ? 1 : 0);
	const ssoOn = $derived(session.addons.some((a) => a.id === 'sso' && a.state === 'added'));
	/** What the field warns of while it is typed: only the http one. */
	const fieldWarnings = $derived(
		addressWarnings(text, location.origin, settings?.baseUrl ?? '', ssoOn).filter(
			(w) => w === 'http_features'
		)
	);

	// The confirmation: opened by "Save", answered by one of its two buttons.
	let dialogOpen = $state(false);
	let dialogWarnings = $state<AddressWarning[]>([]);
	let dialogAddress = $state('');
	let answer: ((ok: boolean) => void) | null = null;

	function ask(): Promise<boolean> {
		return new Promise((resolve) => {
			answer = resolve;
			dialogOpen = true;
			pending.askingPerson = true;
		});
	}

	function settle(ok: boolean) {
		const resolve = answer;
		answer = null;
		dialogOpen = false;
		pending.askingPerson = false;
		confirmed = ok;
		resolve?.(ok);
	}

	/** True once the confirmation was left some other way than the buttons (Escape, a click outside). */
	function onOpenChange(open: boolean) {
		if (!open && answer) settle(false);
	}

	/**
	 * "Save" in the bar disappears once the address is saved, and the focus
	 * with it (it would fall on the page). When the window closes on "Save",
	 * the focus goes to the field of the address instead: it is still there,
	 * and it is where an error is shown.
	 */
	let confirmed = false;
	function closeFocus(event: Event) {
		if (!confirmed) return;
		confirmed = false;
		event.preventDefault();
		document.getElementById('address-field')?.focus({ preventScroll: true });
	}

	async function save() {
		if (!settings || fromEnv) return;
		if (addressInvalid(text)) {
			error = 'invalid';
			pending.nudge();
			throw new Error('invalid');
		}
		error = null;
		dialogAddress = typed;
		dialogWarnings = addressWarnings(
			typed,
			location.origin,
			settings.baseUrl ?? '',
			ssoOn
		).filter((w) => w !== 'http_features');
		if (!(await ask())) return;
		try {
			const saved = await api.setBaseUrl({ baseUrl: typed });
			load({ ...settings, ...saved });
			// The banner of the app, and the addresses of the CalDAV and WebDAV screens, read it from /auth/me.
			await session.refreshAddons();
		} catch (failure) {
			if (isCancelled(failure)) return;
			if (failure instanceof ApiError) {
				if (failure.fields?.baseUrl) error = 'invalid';
				else if (failure.code === 'base_url_from_env') {
					error = 'from_env';
					void api.adminSettings().then(load, () => {});
				}
			}
			throw failure;
		}
	}

	function discard() {
		if (settings) load(settings);
	}

	$effect(() => {
		const source = {
			get count() {
				return count;
			},
			save,
			discard
		};
		return group ? group.add(source) : pending.register(source);
	});

	const WARNING_TEXT: Record<AddressWarning, (address: string) => string> = {
		http_features: () => m.admin_address_warn_http_features(),
		other_page: (address) => m.admin_address_warn_other_page({ address }),
		https_from_http: (address) => m.admin_address_warn_https_from_http({ address }),
		entering_https: () => m.admin_address_warn_entering_https(),
		leaving_https: () => m.admin_address_warn_leaving_https(),
		sso_redirect: (address) =>
			m.admin_address_warn_sso_redirect({ callback: ssoCallback(address) })
	};
	const risky = $derived(
		dialogWarnings.includes('other_page') || dialogWarnings.includes('https_from_http')
	);
</script>

<section aria-labelledby="address-title" class="flex flex-col gap-4" data-slot="security-address">
	<div>
		<h2 id="address-title" class="text-lg font-semibold">{m.admin_address_title()}</h2>
		<p class="text-sm text-muted-foreground">{m.admin_address_intro()}</p>
	</div>

	{#if failed}
		<p role="alert" class="text-sm text-destructive">{m.err_generic()}</p>
	{:else if !settings}
		<Skeleton class="h-24 w-full" />
	{:else}
		<div class="flex flex-col gap-3 rounded-lg border p-4">
			<Field
				id="address-field"
				label={m.admin_address_label()}
				bind:value={text}
				readonly={fromEnv}
				placeholder="https://files.example.com"
				autocomplete="off"
				inputmode="url"
				error={error === 'invalid'
					? m.admin_address_err_invalid()
					: error === 'from_env'
						? m.admin_address_err_from_env()
						: null}
			/>
			{#if fromEnv}
				<p class="text-sm text-muted-foreground" data-address-env>
					{m.admin_address_env()}
				</p>
				{#if (settings.baseUrlSaved ?? '') !== ''}
					<p class="text-sm text-muted-foreground" data-address-env-saved>
						{m.admin_address_env_saved({ saved: settings.baseUrlSaved ?? '' })}
					</p>
				{/if}
			{:else}
				{#if text.trim() === ''}
					<div>
						<Button
							type="button"
							variant="secondary"
							size="sm"
							onclick={() => (text = location.origin)}
						>
							{m.admin_address_use_page()}
						</Button>
					</div>
				{/if}
				{#each fieldWarnings as warning (warning)}
					<p class="text-sm text-warning" role="status" data-address-warning={warning}>
						{WARNING_TEXT[warning](typed)}
					</p>
				{/each}
			{/if}
		</div>
	{/if}
</section>

<Dialog.Root bind:open={dialogOpen} {onOpenChange}>
	<Dialog.Content data-slot="address-confirm" onCloseAutoFocus={closeFocus}>
		<Dialog.Header>
			<Dialog.Title>{m.admin_address_confirm_title()}</Dialog.Title>
			<Dialog.Description>
				{dialogAddress === ''
					? m.admin_address_confirm_clear()
					: m.admin_address_confirm_set({ address: dialogAddress })}
			</Dialog.Description>
		</Dialog.Header>
		{#each dialogWarnings as warning (warning)}
			<p
				class={risky && (warning === 'other_page' || warning === 'https_from_http')
					? 'text-sm font-medium text-destructive'
					: 'text-sm font-medium'}
				data-address-warning={warning}
			>
				{WARNING_TEXT[warning](dialogAddress)}
			</p>
		{/each}
		<div class="flex min-w-0 flex-col gap-2" data-address-commands>
			<p class="text-sm text-muted-foreground">{m.admin_address_confirm_undo()}</p>
			{#each [{ command: RESET_COMMAND, label: m.admin_address_copy_command() }, { command: RESET_COMMAND_DOCKER, label: m.admin_address_copy_docker() }] as { command, label } (command)}
				<CommandBlock {command} {label} />
			{/each}
		</div>
		<Dialog.Footer>
			<Dialog.Close class={buttonVariants({ variant: 'ghost' })}>
				{m.action_cancel()}
			</Dialog.Close>
			<Button variant={risky ? 'destructive' : 'primary'} onclick={() => settle(true)}>
				{dialogWarnings.includes('other_page')
					? m.admin_address_confirm_anyway()
					: m.action_save()}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>

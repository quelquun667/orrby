<script lang="ts">
	import { onMount } from 'svelte';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { api, type EntraStatus } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The top of the Administration pages once the Entra ID client secret
	 * expires within 30 days, or has expired (1.11.0): administrators only,
	 * and only when the component is added (the page loads this file by
	 * `import()` then). Expired: the syncs are stopped, nobody is disabled,
	 * the accounts already linked still sign in. Never on the Home page nor in
	 * the app layout: it is the administrators' to read, not everyone's.
	 * 1.13.0: its link opens the page of Entra ID, at its settings.
	 */
	let status = $state.raw<EntraStatus | null>(null);
	const admin = $derived(session.user?.isAdmin === true);

	onMount(() => {
		if (!admin) return;
		void api.directory
			.entraStatus()
			.then((next) => (status = next))
			// A banner never gets in the way: no answer, no banner.
			.catch(() => (status = null));
	});

	const date = $derived(
		status?.secretExpiresOn
			? new Intl.DateTimeFormat(getLocale(), { dateStyle: 'long', timeZone: 'UTC' }).format(
					new Date(`${status.secretExpiresOn}T00:00:00Z`)
				)
			: ''
	);
	const kind = $derived(admin && status?.secretExpiry ? status.secretExpiry : null);
	// "Enter it here" is only true on the page of Entra ID (1.13.0: one page per component):
	// anywhere else, the Components catalogue included, a link goes there.
	const onEntra = $derived(page.url.pathname.replace(/\/$/, '') === '/admin/components/entra');
</script>

{#if kind}
	<div
		role={kind === 'expired' ? 'alert' : 'status'}
		data-entra-banner={kind}
		class="mx-4 mt-3 flex items-start gap-3 rounded-lg border border-warning/40 bg-warning-soft px-4 py-2.5 md:mx-6"
	>
		<TriangleAlertIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
		<div class="min-w-0 flex-1">
			<p class="font-medium">
				{kind === 'expired'
					? m.addon_entra_banner_expired({ date })
					: onEntra
						? m.addon_entra_banner_soon({ date })
						: m.addon_entra_banner_soon_elsewhere({ date })}
			</p>
			{#if kind === 'expired'}
				<p class="text-sm" data-entra-banner-todo>{m.addon_entra_banner_expired_todo()}</p>
			{/if}
			<p class="text-sm text-muted-foreground" data-entra-banner-sso>
				{m.addon_entra_banner_sso()}
			</p>
			{#if !onEntra}
				<p class="mt-1 text-sm">
					<a
						href="{resolve('/(app)/admin/components/[id]', { id: 'entra' })}#reglages"
						class="font-semibold text-primary-ink underline"
						data-entra-banner-link
					>
						{m.addon_entra_banner_link()}
					</a>
				</p>
			{/if}
		</div>
	</div>
{/if}

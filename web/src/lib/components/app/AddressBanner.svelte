<script lang="ts">
	import { addressMismatch } from '#lib/admin/address.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * A thin band at the top of every page when Orrby is set to an address
	 * (Administration > Security, or ORRBY_BASE_URL) and this page is open at
	 * another one: the server refuses the changes made from here (#95). It reads
	 * the same rule as the server (`addressMismatch`), from `/auth/me`; the
	 * session reads it again when a change is refused for that reason.
	 */
	const address = $derived(session.baseUrl);
	const shown = $derived(address !== '' && addressMismatch(address, location.origin));
</script>

<div role="status" aria-live="polite">
	{#if shown}
		<p
			data-slot="address-banner"
			class="ui-enter flex flex-wrap items-center justify-center gap-x-3 gap-y-1 border-b bg-warning-soft px-4 py-1.5 text-center text-sm font-medium"
		>
			<span>{m.admin_address_banner({ address })}</span>
			<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -- another address of Orrby, not a route of this app -->
			<a href={address} class="text-primary-ink underline">
				{m.admin_address_banner_open({ address })}
			</a>
		</p>
	{/if}
</div>

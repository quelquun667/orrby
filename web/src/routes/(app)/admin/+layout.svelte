<script lang="ts">
	import { onMount, type Component, type Snippet } from 'svelte';
	import { goto } from '$app/navigation';
	import { session } from '#lib/auth/session.svelte.ts';
	import UpdateBanner from '#lib/components/admin/UpdateBanner.svelte';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { componentPageId, shownAdminTabs, tabCurrent } from '#lib/admin/tabs.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The header of the administration: the title and the section tabs, in
	 * the style of the validated mockup. The tabs are real links, one per
	 * page, so each section has its own URL. The list, and which tabs are
	 * shown, is #lib/admin/tabs.ts. The page of a component
	 * (/admin/components/<id>) keeps its tab current; on a phone its page
	 * shows its own bar back to the components instead of the title and the
	 * tabs (1.13.0).
	 */
	let { children }: { children: Snippet } = $props();

	const TABS = shownAdminTabs();

	/** On a component's page, the title and the tabs are for wider screens only. */
	const onComponentPage = $derived(componentPageId(page.url.pathname) !== null);

	/** The tabs scroll on a phone: the current one is brought into view, on each change of page (this layout stays mounted from one tab to the next). */
	let tabs = $state<HTMLElement | null>(null);
	$effect(() => {
		void page.url.pathname;
		tabs?.querySelector<HTMLElement>('[aria-current="page"]')?.scrollIntoView?.({
			inline: 'nearest',
			block: 'nearest'
		});
	});

	// 1.2: GET /auth/me again on entering the administration, so the update
	// notice is the server's of now (a sign-in does not read it). A 401 means
	// the session is gone: the same way to the sign-in page as the page's calls.
	// 1.11.0: the Entra ID client secret that expires. The banner is its own chunk,
	// loaded only for an administrator while the component is added.
	let SecretBanner = $state.raw<Component | null>(null);
	$effect(() => {
		const wanted =
			session.user?.isAdmin === true && session.addons.some((a) => a.id === 'entra');
		if (!wanted) {
			SecretBanner = null;
			return;
		}
		void import('#lib/components/admin/EntraSecretBanner.svelte').then(
			(module) => (SecretBanner = module.default)
		);
	});

	onMount(() => {
		void session.refreshAddons().then(async (signedIn) => {
			if (!signedIn) await goto(resolve('/login'));
		});
	});
</script>

<svelte:head>
	<title>{m.admin_title()} · Orrby</title>
</svelte:head>

<div class="flex min-w-0 flex-1 flex-col overflow-hidden">
	<header class={['px-4 pt-5 md:px-6', onComponentPage && 'hidden md:block']}>
		<h1 class="text-2xl font-bold tracking-tight">{m.admin_title()}</h1>
	</header>
	<nav
		bind:this={tabs}
		aria-label={m.admin_tabs_label()}
		class={[
			'mt-3 flex gap-1 overflow-x-auto border-b border-border px-2 md:px-5',
			onComponentPage && 'hidden md:flex'
		]}
	>
		{#each TABS as tab (tab.href)}
			<a
				href={resolve(tab.route)}
				aria-current={tabCurrent(page.url.pathname, tab.href) ? 'page' : undefined}
				class="relative inline-flex h-11 shrink-0 items-center rounded-t-md px-3 text-base font-semibold whitespace-nowrap text-muted-foreground after:absolute after:inset-x-2 after:-bottom-px after:h-0.5 after:scale-x-50 after:rounded-full after:bg-primary after:opacity-0 after:transition-[transform,opacity] after:duration-(--duration-base) after:ease-out hover:bg-accent hover:text-foreground aria-[current=page]:text-primary-ink aria-[current=page]:after:scale-x-100 aria-[current=page]:after:opacity-100 motion-reduce:after:scale-x-100"
			>
				{tab.label()}
			</a>
		{/each}
	</nav>
	<UpdateBanner />
	{#if SecretBanner}<SecretBanner />{/if}
	<div class="min-h-0 flex-1 overflow-y-auto p-4 md:p-6">
		{@render children()}
	</div>
</div>

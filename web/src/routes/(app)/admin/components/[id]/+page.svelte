<script lang="ts">
	import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { textOf } from '#lib/addons/text.ts';
	import AddonPage from '#lib/components/admin/AddonPage.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Components > <name> (1.13.0). SvelteKit keeps this
	 * page mounted from one id to the next (/admin/components/entra, then
	 * /sso): {#key} starts each component's page from an empty state, so the
	 * drafts of one never reach another. On a phone the layout hides its
	 * title and tabs here, and this bar leads back to the components (a link,
	 * not history.back(): an address opened directly goes back too).
	 */
	const id = $derived(page.params.id ?? '');
	// What the bar shows, and what its link is named after (WCAG 2.5.3: the name holds the visible text); an id this version does not have is shown as "Components", never as the raw identifier.
	const label = $derived(textOf(`addon_${id}_name`, m.addons_title()));
</script>

{#key id}
	<nav class="-mt-1 mb-3 md:hidden" data-phone-back>
		<a
			href={resolve('/(app)/admin/components')}
			aria-label={m.addon_page_back_named({ name: label })}
			class="inline-flex h-11 items-center gap-1 rounded-md pr-3 text-lg font-bold hover:bg-accent"
		>
			<ChevronLeftIcon class="size-5" aria-hidden="true" />
			{label}
		</a>
	</nav>
	<AddonPage {id} />
{/key}

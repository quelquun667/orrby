<script lang="ts">
	import { page } from '$app/state';
	import PublicLinkPage from '#lib/components/public/PublicLinkPage.svelte';

	/*
	 * The visitor's page of a share or drop link (v0.5, #245, #246): outside
	 * the (app) group, so no sidebar, no session and nothing of the app's
	 * screens; SvelteKit loads this route as its own chunk, never at the
	 * opening of the app. The token is `page.params.token`; the page talks to
	 * the public routes only (api.publicLink and the methods after it in
	 * types.ts) and shows one neutral text for `link_unavailable`.
	 */
</script>

<PublicLinkPage token={page.params.token ?? ''} />

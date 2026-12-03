<script lang="ts">
	import { page } from '$app/state';
	import ErrorCard from '#lib/components/auth/ErrorCard.svelte';

	/* Replaces SvelteKit's bare error page (404 and errors of the pages). */
</script>

<ErrorCard status={page.status} />

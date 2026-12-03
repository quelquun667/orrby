<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import StoragePage from '#lib/components/storage-page/StoragePage.svelte';
	import { storageHref } from '#lib/storage/page-labels.ts';
	import { storagePage } from '#lib/storage/page.svelte.ts';

	// The space is in the address (`?space=3`), so a reload or a link keeps it; none is the personal one.
	const asked = $derived(Number(page.url.searchParams.get('space')));
	const spaceId = $derived(Number.isSafeInteger(asked) && asked > 0 ? asked : undefined);
</script>

<!-- storageHref resolves the address. -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
<StoragePage store={storagePage} {spaceId} onselectspace={(id) => void goto(storageHref(id))} />
<!-- eslint-enable svelte/no-navigation-without-resolve -->

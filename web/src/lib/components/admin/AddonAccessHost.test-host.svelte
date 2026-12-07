<script lang="ts">
	import { noAccess, setAccess, type PendingAccess } from '#lib/addons/model.ts';
	import type { AdminAddon } from '#lib/api/types.ts';
	import AddonAccessBlock from './AddonAccessBlock.svelte';

	// What the page does for the block: it holds the draft, and drops it when it equals what is stored.
	let { addon, onpending }: { addon: AdminAddon; onpending?: (pending: PendingAccess) => void } =
		$props();
	let pending = $state.raw<PendingAccess>(noAccess);
</script>

<AddonAccessBlock
	{addon}
	draft={pending[addon.id] ?? null}
	onchange={(draft) => {
		pending = setAccess(pending, addon, draft);
		onpending?.(pending);
	}}
/>

<script lang="ts">
	import SecurityAddress from '#lib/components/admin/security/SecurityAddress.svelte';
	import SecurityPasswords from '#lib/components/admin/security/SecurityPasswords.svelte';
	import SecurityTokens from '#lib/components/admin/security/SecurityTokens.svelte';
	import { PendingGroup } from '#lib/forms/pending-group.svelte.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';

	// The save bar knows one source: the panels with pending changes share one group.
	const group = new PendingGroup();
	$effect(() => pending.register(group));
</script>

<!--
	Administration > Security: three panels, each in its own file and owned by
	one issue: Orrby's address (#95), the password rules (#275) and everyone's
	API tokens (#276). Hidden until #275 turns the tab on (#lib/admin/tabs.ts).
	The address and the password rules register their changes with the Save bar
	(through the group above), which this page must render (#298: without it a
	typed length was never saved).
-->
<div class="flex flex-col gap-6">
	<SecurityAddress {group} />

	<SecurityPasswords {group} />

	<SecurityTokens />

	<SaveBar />
</div>

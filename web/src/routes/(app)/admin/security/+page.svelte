<script lang="ts">
	import SecurityPasswords from '#lib/components/admin/security/SecurityPasswords.svelte';
	import SecurityTokens from '#lib/components/admin/security/SecurityTokens.svelte';
	import SaveBar from '#lib/forms/SaveBar.svelte';
</script>

<!--
	Administration > Security: two panels, each in its own file and owned by
	one issue: the password rules (#275) and everyone's API tokens (#276).
	Hidden until #275 turns the tab on (#lib/admin/tabs.ts). The password rules
	register their changes with the Save bar, which this page must render
	(#298: without it a typed length was never saved).
-->
<div class="flex flex-col gap-6">
	<SecurityPasswords />

	<SecurityTokens />

	<SaveBar />
</div>

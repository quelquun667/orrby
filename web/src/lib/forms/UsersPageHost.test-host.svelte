<script lang="ts">
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import UsersPage from '../../routes/(app)/admin/users/+page.svelte';

	// The page's rows need the tooltip provider the layout puts above it.
</script>

<Tooltip.Provider>
	<UsersPage />
</Tooltip.Provider>

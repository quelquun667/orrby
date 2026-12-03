<script lang="ts">
	import * as Dialog from './index.ts';

	let { showCloseButton }: { showCloseButton: boolean } = $props();
</script>

<Dialog.Root open>
	<Dialog.Content {showCloseButton}>
		<Dialog.Header>
			<Dialog.Title>
				A title long enough to wrap under the close button of the dialog
			</Dialog.Title>
		</Dialog.Header>
	</Dialog.Content>
</Dialog.Root>

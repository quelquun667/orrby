<script lang="ts">
	import type { ShareLink } from '#lib/api/types.ts';
	import ReceivedFilesDialog from '#lib/components/sharing/ReceivedFilesDialog.svelte';

	// The files-received dialog with its own opener button, for the dialog tests.
	let open = $state(false);
	const link = {
		id: 7,
		kind: 'drop',
		state: 'active',
		item: {
			id: 'f1',
			spaceId: 1,
			parentId: null,
			name: 'Homework',
			isDir: true,
			size: 0,
			mime: ''
		},
		createdBy: { id: 1, username: 'alex' },
		createdAt: '2026-11-22T10:00:00Z',
		expiresAt: null,
		disabledAt: null,
		hasPassword: false,
		maxDownloads: null,
		downloads: 0,
		maxFiles: null,
		maxFileBytes: null,
		filesReceived: 1,
		lastReceivedAt: '2026-11-22T12:30:00Z',
		optionsLocked: false
	} satisfies ShareLink;
</script>

<button id="opener" type="button" onclick={() => (open = true)}>Open</button>
<ReceivedFilesDialog {link} bind:open />

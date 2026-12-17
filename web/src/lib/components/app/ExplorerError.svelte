<script lang="ts">
	import FolderXIcon from '@lucide/svelte/icons/folder-x';
	import { resolve } from '$app/paths';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import { spaceHref } from '#lib/files/nav.ts';
	import {
		action_retry,
		action_to_my_files,
		err_files_key_locked,
		explorer_error_text,
		explorer_error_title,
		explorer_forbidden_text,
		explorer_forbidden_title,
		explorer_storage_admin_link,
		explorer_storage_text_admin,
		explorer_storage_text_member,
		explorer_space_offline_text,
		explorer_space_offline_title,
		explorer_storage_title,
		explorer_not_found_text,
		explorer_not_found_title
	} from '#lib/paraglide/messages.js';

	/*
	 * The folder could not be shown. A missing or forbidden one has a way
	 * back to My files; any other failure (the network) offers to try again.
	 */
	const isAdmin = $derived(session.user?.isAdmin === true);
	const texts = $derived(
		explorer.failure === 'space_offline'
			? { title: explorer_space_offline_title(), text: explorer_space_offline_text() }
			: explorer.failure === 'storage_unavailable'
				? {
						title: explorer_storage_title(),
						text: isAdmin
							? explorer_storage_text_admin()
							: explorer_storage_text_member()
					}
				: explorer.failure === 'key_locked'
					? { title: explorer_error_title(), text: err_files_key_locked() }
					: explorer.failure === 'not_found'
					? { title: explorer_not_found_title(), text: explorer_not_found_text() }
					: explorer.failure === 'forbidden'
						? { title: explorer_forbidden_title(), text: explorer_forbidden_text() }
						: { title: explorer_error_title(), text: explorer_error_text() }
	);
</script>

<div role="alert" class="flex flex-col items-center gap-2.5 px-6 pt-14 text-center md:pt-18">
	<span class="grid size-14 place-items-center rounded-full bg-secondary text-muted-foreground">
		<FolderXIcon class="size-6" aria-hidden="true" />
	</span>
	<h2 class="mt-1.5 text-lg font-bold">{texts.title}</h2>
	<p class="text-muted-foreground">{texts.text}</p>
	{#if explorer.failure === 'storage_unavailable' ||
		explorer.failure === 'space_offline' ||
		explorer.failure === 'key_locked'}
		{#if isAdmin}
			<Button class="mt-2 max-md:h-12" href={resolve('/(app)/admin/storage')}>
				{explorer_storage_admin_link()}
			</Button>
		{/if}
		<Button variant="secondary" class="max-md:h-12" onclick={() => void explorer.reload()}>
			{action_retry()}
		</Button>
	{:else if explorer.failure === 'other'}
		<Button class="mt-2 max-md:h-12" onclick={() => void explorer.reload()}>
			{action_retry()}
		</Button>
	{:else}
		<Button class="mt-2 max-md:h-12" href={spaceHref(explorer.spaces.personal)}>
			{action_to_my_files()}
		</Button>
	{/if}
</div>

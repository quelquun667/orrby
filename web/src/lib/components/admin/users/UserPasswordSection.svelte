<script lang="ts">
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import type { User } from '#lib/api/types.ts';
	import type { UserSection } from '#lib/admin/user-sections.ts';
	import { loadPasswordRules } from '#lib/auth/password-rules.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Users page, v0.6 (#275): the people asked to change a password that no
	 * longer follows the accounts' rule (`passwordChangeAsked`), and the rule
	 * read for the checks of the dialogs (UserDialogs: reset and creation).
	 * Nothing to send: `section` stays undefined.
	 */
	let { users, section = $bindable() }: { users: readonly User[]; section?: UserSection } =
		$props();
	$effect(() => {
		void section;
		void loadPasswordRules();
	});

	const asked = $derived(users.filter((user) => user.passwordChangeAsked));
</script>

{#if asked.length > 0}
	<div
		role="status"
		class="flex items-start gap-3 rounded-lg border border-warning/40 bg-warning-soft px-4 py-3 text-sm"
		data-asked
	>
		<TriangleAlertIcon class="mt-0.5 size-5 shrink-0 text-warning" aria-hidden="true" />
		<p>
			{m.passwords_users_asked({
				count: asked.length,
				names: asked.map((user) => user.username).join(', ')
			})}
		</p>
	</div>
{/if}
